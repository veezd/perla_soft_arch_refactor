// data-logger subskrybuje wszystkie ramki z can-bridge i zapisuje je do dwoch rodzajow
// plikow CSV: surowe ramki (raw) i zdekodowane sygnaly (signals). Opis w README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
)

// Bufor miedzy odbiorem z gRPC a zapisem. Przy ~800 ramkach/s to kilka sekund zapasu
// na chwilowo wolny dysk, potem odbior zwalnia i ramki gubi can-bridge (widac w jego logach).
const frameBuffer = 4096

type config struct {
	addr           string
	dir            string
	fsyncInterval  time.Duration
	rotateInterval time.Duration
	rotateSizeMB   int64
}

func main() {
	var cfg config
	flag.StringVar(&cfg.addr, "addr", "localhost:50051", "can-bridge gRPC address")
	flag.StringVar(&cfg.dir, "dir", "/var/lib/perla/logs", "directory for CSV logs (raw/ and signals/ inside)")
	flag.DurationVar(&cfg.fsyncInterval, "fsync-interval", 5*time.Second, "how often buffered rows are written and fsynced (max data lost on power loss)")
	flag.DurationVar(&cfg.rotateInterval, "rotate-interval", time.Hour, "start a new file at every multiple of this interval (UTC aligned)")
	flag.Int64Var(&cfg.rotateSizeMB, "rotate-size-mb", 512, "also start a new file when the current one reaches this size")
	logLevel := flag.String("log-level", "info", "debug|info|warn|error")
	flag.Parse()

	var level slog.Level
	if err := level.UnmarshalText([]byte(*logLevel)); err != nil {
		fmt.Fprintln(os.Stderr, "invalid -log-level:", err)
		os.Exit(2)
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	if err := cfg.validate(); err != nil {
		slog.Error("invalid configuration", "err", err)
		os.Exit(2)
	}

	// Przy bledzie (np. zapisu na dysk) konczymy z kodem != 0, systemd podniesie usluge ponownie.
	if err := run(cfg); err != nil {
		slog.Error("data-logger stopped", "err", err)
		os.Exit(1)
	}
}

func (c config) validate() error {
	switch {
	case c.fsyncInterval <= 0:
		return errors.New("-fsync-interval must be > 0")
	case c.rotateInterval < time.Minute:
		return errors.New("-rotate-interval must be at least 1m")
	case c.rotateSizeMB <= 0:
		return errors.New("-rotate-size-mb must be > 0")
	}
	return nil
}

func run(cfg config) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	for _, kind := range datafiles.Kinds {
		dir := kind.Dir(cfg.dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := recoverParts(dir); err != nil {
			return err
		}
	}

	maxSize := cfg.rotateSizeMB << 20
	raw := newRotatingCSV(cfg.dir, datafiles.Raw, cfg.rotateInterval, maxSize)
	signals := newRotatingCSV(cfg.dir, datafiles.Signals, cfg.rotateInterval, maxSize)
	logs := []*rotatingCSV{raw, signals}
	// przy kazdym wyjsciu (takze bledzie) domykamy pliki, zeby nie zostawiac .part
	defer func() {
		for _, w := range logs {
			if err := w.close(); err != nil {
				slog.Error("closing log file failed", "err", err)
			}
		}
	}()

	frames := make(chan *canGrpc.Frame, frameBuffer)
	clientErr := make(chan error, 1)
	go func() { clientErr <- subscribeForever(ctx, cfg.addr, frames) }()

	slog.Info("data-logger started", "addr", cfg.addr, "dir", cfg.dir,
		"fsync_interval", cfg.fsyncInterval, "rotate_interval", cfg.rotateInterval, "rotate_size_mb", cfg.rotateSizeMB)

	fsync := time.NewTicker(cfg.fsyncInterval)
	defer fsync.Stop()
	rotate := time.NewTicker(time.Second)
	defer rotate.Stop()

	var rec []string
	for {
		select {
		case f := <-frames:
			now := time.Now()
			if err := writeFrame(raw, signals, f, now, &rec); err != nil {
				return err
			}
		case <-fsync.C:
			for _, w := range logs {
				if err := w.sync(); err != nil {
					return err
				}
			}
		case now := <-rotate.C:
			for _, w := range logs {
				if err := w.rotateIfDue(now); err != nil {
					return err
				}
			}
		case err := <-clientErr:
			if err != nil {
				return err
			}
			clientErr = nil
		case <-ctx.Done():
			slog.Info("shutting down")
			// zapisujemy ramki juz odebrane, pliki domyka defer
			for {
				select {
				case f := <-frames:
					if err := writeFrame(raw, signals, f, time.Now(), &rec); err != nil {
						return err
					}
				default:
					return nil
				}
			}
		}
	}
}

// writeFrame dopisuje ramke do logu raw i kazdy jej sygnal do logu signals.
// rec jest wielokrotnie uzywanym buforem rekordu (csv.Writer go nie zatrzymuje).
func writeFrame(raw, signals *rotatingCSV, f *canGrpc.Frame, now time.Time, rec *[]string) error {
	ts := now
	if f.GetTimestamp() != nil {
		ts = f.GetTimestamp().AsTime()
	}
	tsText := datafiles.FormatTime(ts)
	id := datafiles.FormatID(f.GetId())

	*rec = append((*rec)[:0], tsText, id, fmt.Sprintf("%X", f.GetRawData()))
	if err := raw.write(now, *rec); err != nil {
		return err
	}
	for _, s := range f.GetSignals() {
		*rec = append((*rec)[:0], tsText, id, f.GetName(), s.GetName(),
			strconv.FormatFloat(s.GetValue(), 'g', -1, 64), s.GetUnit(), s.GetLabel())
		if err := signals.write(now, *rec); err != nil {
			return err
		}
	}
	return nil
}

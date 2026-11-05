// data-logger subskrybuje wszystkie ramki z can-bridge i zapisuje je do dwoch rodzajow
// plikow CSV: surowe ramki (raw) i zdekodowane sygnaly (signals). Opis w README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/bridgeclient"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/sdnotify"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

const (
	// Ile czasu przy zatrzymaniu dajemy reporterowi na wyslanie STOPPING.
	reporterStopTimeout = 2 * time.Second
	// Po FAILED dajemy reporterowi chwile na wyslanie stanu, zanim proces sie zakonczy.
	failedFlushDelay = 300 * time.Millisecond
)

type config struct {
	addr           string
	healthAddr     string
	dir            string
	fsyncInterval  time.Duration
	rotateInterval time.Duration
	rotateSizeMB   int64
}

func main() {
	var cfg config
	flag.StringVar(&cfg.addr, "addr", "localhost:50051", "can-bridge gRPC address")
	flag.StringVar(&cfg.healthAddr, "health-addr", status.DefaultAddr, "health-monitor gRPC address")
	flag.StringVar(&cfg.dir, "dir", "/var/lib/perla/logs", "directory for CSV logs (raw/ and signals/ inside)")
	flag.DurationVar(&cfg.fsyncInterval, "fsync-interval", 5*time.Second, "how often buffered rows are written and fsynced (max data lost on power loss)")
	flag.DurationVar(&cfg.rotateInterval, "rotate-interval", time.Hour, "start a new file at every multiple of this interval (UTC aligned)")
	flag.Int64Var(&cfg.rotateSizeMB, "rotate-size-mb", 512, "also start a new file when the current one reaches this size")
	logLevel := flag.String("log-level", "info", "debug|info|warn|error")
	flag.Parse()

	if err := logging.Setup(*logLevel); err != nil {
		slog.Error("invalid -log-level", "err", err)
		os.Exit(2)
	}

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

	rep := status.New("data-logger", "", status.Options{Addr: cfg.healthAddr})
	repCtx, repCancel := context.WithCancel(context.Background())
	defer repCancel()
	go rep.Run(repCtx)

	if err := serve(ctx, cfg, rep); err != nil {
		// Stop nadpisalby FAILED stanem STOPPING, wiec zamiast niego dajemy FAILED chwile na wyslanie.
		rep.SetState(healthGrpc.HealthState_HEALTH_STATE_FAILED, err.Error())
		time.Sleep(failedFlushDelay)
		return err
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), reporterStopTimeout)
	defer cancel()
	rep.Stop(stopCtx) // przed repCancel, zeby STOPPING doszlo do health-monitor
	return nil
}

func serve(ctx context.Context, cfg config, rep *status.Reporter) error {
	recovered := rep.Counter("recovered_files")
	for _, kind := range datafiles.Kinds {
		dir := kind.Dir(cfg.dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		n, err := recoverParts(dir)
		recovered.Add(uint64(n))
		if err != nil {
			return err
		}
	}

	l := newLogger(cfg, rep, rep.SetState, frameBuffer)
	// do polaczenia z can-bridge usluga jest DEGRADED, onConnect zmieni to na OK
	l.onDisconnect()

	// po odzyskaniu plikow usluga jest gotowa, takze gdy can-bridge jeszcze nie stoi
	sdnotify.Ready()
	go sdnotify.Watchdog(ctx, l.hb.Alive)

	// Add z pusta lista ID oznacza subskrypcje wszystkich ramek z obu zrodel.
	all := &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Add{Add: &canGrpc.Subscription{}}}
	loopCtx, cancelLoop := context.WithCancel(ctx)
	defer cancelLoop()
	clientCtx, stopClient := context.WithCancel(ctx)
	defer stopClient()
	clientErr := make(chan error, 1)
	go func() {
		err := bridgeclient.Run(clientCtx, cfg.addr, all, l.onResponse,
			bridgeclient.Options{OnConnect: l.onConnect, OnDisconnect: l.onDisconnect})
		if err != nil {
			cancelLoop() // bridgeclient wraca z bledem tylko przy blednej konfiguracji (adres)
		}
		clientErr <- err
	}()

	slog.Info("data-logger started", "addr", cfg.addr, "dir", cfg.dir,
		"fsync_interval", cfg.fsyncInterval, "rotate_interval", cfg.rotateInterval, "rotate_size_mb", cfg.rotateSizeMB)

	loopErr := l.loop(loopCtx)
	sdnotify.Stopping()
	// Klient konczy sie przed Stop reportera, zeby jego OnDisconnect nie nadpisal STOPPING.
	stopClient()
	return errors.Join(loopErr, <-clientErr)
}

// data-archiver scala zamkniete pliki CSV z data-logger w posortowane po czasie pliki Parquet
// (jeden na rodzaj logu na uruchomienie) i usuwa zarchiwizowane CSV. Uruchamiany jako usluga
// oneshot przez timer systemd, mozna go tez wywolac recznie. Opis w README.md.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
)

func main() {
	logsDir := flag.String("logs-dir", "/var/lib/perla/logs", "data-logger CSV directory (raw/ and signals/ inside)")
	archiveDir := flag.String("archive-dir", "/var/lib/perla/archive", "Parquet output directory (raw/ and signals/ inside)")
	logLevel := flag.String("log-level", "info", "debug|info|warn|error")
	flag.Parse()

	var level slog.Level
	if err := level.UnmarshalText([]byte(*logLevel)); err != nil {
		fmt.Fprintln(os.Stderr, "invalid -log-level:", err)
		os.Exit(2)
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	if err := run(*logsDir, *archiveDir); err != nil {
		slog.Error("archiving failed", "err", err)
		os.Exit(1)
	}
}

func run(logsDir, archiveDir string) error {
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		return err
	}
	unlock, err := lock(archiveDir)
	if err != nil {
		return err
	}
	if unlock == nil {
		slog.Warn("another data-archiver is running, exiting")
		return nil
	}
	defer unlock()

	// Bledy jednego rodzaju nie blokuja drugiego. CSV, ktorych nie udalo sie zarchiwizowac,
	// zostaja na miejscu do nastepnego uruchomienia.
	return errors.Join(
		archive(rawFormat, logsDir, archiveDir),
		archive(signalFormat, logsDir, archiveDir),
	)
}

// lock bierze wylaczna blokade katalogu archiwum (reczne uruchomienie rownolegle z timerem).
// Zwraca nil unlock, gdy blokade trzyma inny proces.
func lock(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

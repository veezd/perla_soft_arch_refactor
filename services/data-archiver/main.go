// data-archiver scala zamkniete pliki CSV z data-logger w posortowane po czasie pliki Parquet
// (jeden na rodzaj logu na uruchomienie) i usuwa zarchiwizowane CSV. Uruchamiany jako usluga
// oneshot przez timer systemd, mozna go tez wywolac recznie. Opis w README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

const (
	// Reporter nie ma potwierdzenia dostarczenia, wiec po raporcie OK/FAILED czekamy chwile,
	// zeby doszedl do health-monitor przed STOPPING (ktore go nadpisuje). Zadanie trwa
	// minuty co kilka godzin, wiec pol sekundy nie kosztuje nic.
	reportSettle        = 500 * time.Millisecond
	reporterStopTimeout = 2 * time.Second
)

func main() {
	logsDir := flag.String("logs-dir", "/var/lib/perla/logs", "data-logger CSV directory (raw/ and signals/ inside)")
	archiveDir := flag.String("archive-dir", "/var/lib/perla/archive", "Parquet output directory (raw/ and signals/ inside)")
	healthAddr := flag.String("health-addr", status.DefaultAddr, "health-monitor gRPC address")
	logLevel := flag.String("log-level", "info", "debug|info|warn|error")
	flag.Parse()

	if err := logging.Setup(*logLevel); err != nil {
		slog.Error("invalid -log-level", "err", err)
		os.Exit(2)
	}

	// Zadanie jednorazowe: raport do health-monitor raz, na koncu przebiegu.
	rep := status.New("data-archiver", "", status.Options{Addr: *healthAddr})
	repCtx, repCancel := context.WithCancel(context.Background())
	go rep.Run(repCtx)

	started := time.Now()
	res, err := run(*logsDir, *archiveDir)
	reportRun(rep, rep.SetState, res, err, time.Since(started))
	time.Sleep(reportSettle)
	stopCtx, cancel := context.WithTimeout(context.Background(), reporterStopTimeout)
	rep.Stop(stopCtx) // przed repCancel, zeby STOPPING doszlo do health-monitor
	cancel()
	repCancel()

	if err != nil {
		slog.Error("archiving failed", "err", err)
		os.Exit(1)
	}
}

// reportRun ustawia liczniki i stan koncowy: OK, albo FAILED z powodem (liczniki pokazuja
// wtedy, co zdazono zrobic). Przebieg pominiety przez blokade nie jest raportowany.
func reportRun(rep *status.Reporter, setState func(healthGrpc.HealthState, string), res runResult, runErr error, took time.Duration) {
	if res.skipped {
		return // nic nie zrobiono, wiec to nie jest raport udanego przebiegu
	}
	rep.Counter("files_in").Add(uint64(res.files))
	rep.Counter("rows").Add(uint64(res.rows))
	rep.Counter("parquet_written").Add(uint64(res.parquetWritten))
	rep.Gauge("duration_s").Set(took.Seconds())
	if runErr != nil {
		setState(healthGrpc.HealthState_HEALTH_STATE_FAILED, runErr.Error())
		return
	}
	setState(healthGrpc.HealthState_HEALTH_STATE_OK, "")
}

func run(logsDir, archiveDir string) (runResult, error) {
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		return runResult{}, err
	}
	unlock, err := lock(archiveDir)
	if err != nil {
		return runResult{}, err
	}
	if unlock == nil {
		slog.Warn("another data-archiver is running, exiting")
		return runResult{skipped: true}, nil
	}
	defer unlock()

	// Bledy jednego rodzaju nie blokuja drugiego. CSV, ktorych nie udalo sie zarchiwizowac,
	// zostaja na miejscu do nastepnego uruchomienia.
	var total runResult
	rawRes, rawErr := archive(rawFormat, logsDir, archiveDir)
	total.add(rawRes)
	sigRes, sigErr := archive(signalFormat, logsDir, archiveDir)
	total.add(sigRes)
	return total, errors.Join(rawErr, sigErr)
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

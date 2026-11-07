// vehicle-state liczy wartosci dla kierowcy (predkosc, przebieg, bateria, energia, usterki, stan
// pojazdu, stan wyswietlacza) z ramek can-bridge i strumieniuje je przez gRPC
// (VehicleStateService.Subscribe). Jeden proces, jedna petla zdarzen, osobne czyste rdzenie
// (ADR 0003). Patrz README.md i docs/architecture.md par. 6.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

const (
	// Ile czasu przy zatrzymaniu dajemy reporterowi na wyslanie STOPPING.
	reporterStopTimeout = 2 * time.Second
	// Po FAILED dajemy reporterowi chwile na wyslanie stanu, zanim proces sie zakonczy.
	failedFlushDelay = 300 * time.Millisecond
)

func main() {
	os.Exit(realMain(os.Args[1:], os.Stderr, coreFactories))
}

// realMain zwraca kod wyjscia: 0, 2 przy niepoprawnej konfiguracji (G10), 1 przy bledzie
// dzialania (systemd z Restart=always podniesie usluge ponownie).
func realMain(args []string, stderr io.Writer, factories []shell.CoreFactory) int {
	return runMain(args, os.Stdout, stderr, factories)
}

// runMain to realMain z wyjsciem trybow administracyjnych odometru (stdout) do podmiany w testach.
func runMain(args []string, stdout, stderr io.Writer, factories []shell.CoreFactory) int {
	// Tryby administracyjne odometru (-odometer-import-legacy, -odometer-set-total-km,
	// -odometer-show) rejestruja flagi jak rdzen, ale nie dodaja rdzenia: ich pusty builder
	// jest ostatni na liscie, wiec po parsowaniu go odcinamy.
	adm := newOdometerAdmin(stdout, clock.Real())
	cfg, err := shell.ParseConfig(args, stderr, append(slices.Clone(factories), adm.register))
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "vehicle-state:", err)
		return 2
	}
	cfg.Builders = cfg.Builders[:len(cfg.Builders)-1]
	if len(adm.requested()) > 0 {
		return adm.run(cfg.StateDir, stderr) // uruchom i zakoncz, zanim usluga wstanie
	}
	if err := logging.Setup(cfg.LogLevel); err != nil {
		fmt.Fprintln(stderr, "vehicle-state:", err)
		return 2
	}

	clk := clock.Real()
	rep := status.New(shell.ServiceName, "", status.Options{Addr: cfg.HealthAddr, Clock: clk})
	env := shell.NewEnv(cfg)
	cores, err := cfg.BuildCores(env)
	if err == nil {
		var svc *shell.Service
		if svc, err = shell.New(cfg, cores, env, shell.Options{Clock: clk, Reporter: rep}); err == nil {
			return run(cfg, svc, rep)
		}
	}
	fmt.Fprintln(stderr, "vehicle-state:", err)
	return 2
}

func run(cfg *shell.Config, svc *shell.Service, rep *status.Reporter) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	lis, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		slog.Error("vehicle-state stopped", "err", err)
		return 1
	}
	defer lis.Close()

	repCtx, repCancel := context.WithCancel(context.Background())
	defer repCancel()
	go rep.Run(repCtx)

	if err := svc.Run(ctx, lis); err != nil {
		slog.Error("vehicle-state stopped", "err", err)
		// Stop nadpisalby FAILED stanem STOPPING, wiec zamiast niego dajemy FAILED chwile na wyslanie.
		rep.SetState(healthGrpc.HealthState_HEALTH_STATE_FAILED, err.Error())
		time.Sleep(failedFlushDelay)
		return 1
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), reporterStopTimeout)
	defer cancel()
	rep.Stop(stopCtx) // przed repCancel, zeby STOPPING doszlo do health-monitor
	return 0
}

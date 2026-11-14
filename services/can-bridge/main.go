package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/bridge"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/canbus"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/codec"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/server"
	dbcGen "github.com/Eko-Energia/Perla-main/services/internal/candb/gen"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/sdnotify"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
)

const (
	// Jak czesto przeliczany jest stan zdrowia i liczniki (wiek ostatniej ramki w gauge ma ta rozdzielczosc).
	healthInterval = 500 * time.Millisecond
	// Ile czasu przy zatrzymaniu dajemy reporterowi na wyslanie STOPPING.
	reporterStopTimeout = 2 * time.Second
	// Po FAILED dajemy reporterowi chwile na wyslanie stanu, zanim proces sie zakonczy.
	failedFlushDelay = 300 * time.Millisecond
)

// shutdownGrace to czas na zakonczenie trwajacych wywolan gRPC przy zatrzymaniu, potem
// polaczenia sa zamykane twardo (jak perlakit/grpcserve.Serve w innych uslugach).
var shutdownGrace = 2 * time.Second

func main() {

	logging.LogInit()

	// Wczytanie flag
	ifName := flag.String("i", "vcan0", "Interface name (can*,vcan*)")
	addr := flag.String("addr", "localhost:50051", "gRPC listen address")
	healthAddr := flag.String("health-addr", status.DefaultAddr, "health-monitor gRPC address")
	logLevel := flag.String("log-level", "info", "debug|info|warn|error")
	flag.Parse()

	// Sprawdzenie poprawności flag
	if err := logging.Setup(*logLevel); err != nil {
		slog.Error("INVALID FLAG: " + err.Error())
		os.Exit(2)
	}
	for _, check := range []struct {
		flag string
		err  error
	}{
		{"-i", validateInterface(*ifName)},
		{"-addr", validateAddr(*addr)},
		{"-health-addr", validateAddr(*healthAddr)},
	} {
		if check.err != nil {
			slog.Error("INVALID FLAG: ", "flag", check.flag, "err", check.err)
			os.Exit(2)
		}
	}

	// Bardziej cybersecurity rzecz, z racji ze wszystko działa lokalnie na maszynie nie wymagana jest żadna weryfikacja.
	// Jak IP spoza lokalnej sieci to jedyne co się dzieje to do logów wchodzi ostrzeżenie że ktoś się podłacza spoza rpi.
	if !isLoopback(*addr) {
		slog.Warn("gRPC listens on a non-loopback address", "addr", *addr)
	}

	if err := run(*ifName, *addr, *healthAddr); err != nil {
		slog.Error("can-bridge stopped", "err", err)
		os.Exit(1)
	}
}

func run(ifName, addr, healthAddr string) error {
	// Utworzenie głównego kontekstu programu odpowiedzialnego za gracefull-shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Blok odpowiedzialny za inicjalizacje zegara i reportera zdrowia usługi.
	clk := clock.Real()
	rep := status.New("can-bridge", "", status.Options{Addr: healthAddr, Clock: clk})
	repCtx, repCancel := context.WithCancel(context.Background())
	defer repCancel()
	go rep.Run(repCtx)

	err := serve(ctx, ifName, addr, clk, rep)
	if err != nil {
		// Stop nadpisalby FAILED stanem STOPPING, wiec zamiast niego dajemy FAILED chwile na wyslanie.
		rep.SetState(healthGrpc.HealthState_HEALTH_STATE_FAILED, err.Error())
		time.Sleep(failedFlushDelay)
		return err
	}

	// Sygnalizuje reporterowi że program się kończy i należy o tym poinformować health-monitor.
	// Timeout to czas kiedy reporter może to zrobić, inaczej program się kończy.
	stopCtx, cancel := context.WithTimeout(context.Background(), reporterStopTimeout)
	defer cancel()
	rep.Stop(stopCtx) // przed repCancel, zeby STOPPING doszlo do health-monitor.
	return nil
}

func serve(ctx context.Context, ifName, addr string, clk clock.Clock, rep *status.Reporter) error {
	bus, err := canbus.Open(ctx, ifName)
	if err != nil {
		return err
	}
	defer bus.Close()

	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	slog.Info("can-bridge started", "interface", ifName, "addr", lis.Addr().String())
	return serveOn(ctx, bus, lis, clk, rep)
}

// serveOn to cala praca uslugi na otwartej magistrali i listenerze, az do anulowania ctx
// albo bledu (magistrali, serwera gRPC). Wydzielone z serve, zeby testy uruchamialy je
// z bridgetest.Bus i bufconn.
func serveOn(ctx context.Context, bus bridge.Bus, lis net.Listener, clk clock.Clock, rep *status.Reporter) error {
	br := bridge.New(codec.New(dbcGen.Messages().Database()), bus, bridge.Options{Clock: clk})
	grpcServer := grpc.NewServer(grpc.MaxRecvMsgSize(maxRequestBytes))
	canGrpc.RegisterCanBridgeServiceServer(grpcServer, server.NewServer(br))

	health := newHealthSink(rep, rep.SetState)
	health.apply(br.Stats(), clk.Mono()) // OK od startu, DEGRADED dopiero po silentAfter bez ramek

	// Gniazdo CAN i listener sa otwarte (polaczenia czekaja w backlogu do startu Serve).
	sdnotify.Ready()

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		return br.Run(ctx)
	})
	g.Go(func() error {
		// ErrServerStopped: stop przyszedl, zanim Serve ruszyl (np. SIGTERM tuz po starcie).
		// Zwraca go tylko nasz stopGRPC, wiec to czyste zatrzymanie, a nie blad uslugi.
		if err := grpcServer.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			return err
		}
		return nil
	})
	g.Go(func() error {
		sdnotify.Watchdog(ctx, br.Alive)
		return nil
	})
	g.Go(func() error {
		t := time.NewTicker(healthInterval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				health.apply(br.Stats(), clk.Mono())
			case <-ctx.Done():
				return nil
			}
		}
	})
	g.Go(func() error {
		<-ctx.Done()
		slog.Info("shutting down")
		sdnotify.Stopping()
		br.Shutdown() // konczy strumienie Subscribe, inaczej GracefulStop czekalby na nie
		stopGRPC(grpcServer, shutdownGrace)
		return nil
	})
	err := g.Wait()
	// Liczniki trafiaja do reportera co healthInterval; ostatnia migawka, zeby raport
	// STOPPING/FAILED zawieral takze ramki z ostatnich ms przed zatrzymaniem.
	health.apply(br.Stats(), clk.Mono())
	return err
}

// stopGRPC robi graceful stop, a po grace zamyka polaczenia twardo. Strumien klienta, ktory
// przestal czytac, blokuje stream.Send na kontroli przeplywu HTTP/2 i nie widzi Shutdown,
// wiec sam GracefulStop czekalby na niego bez konca (do timeoutu systemd i SIGKILL).
func stopGRPC(srv *grpc.Server, grace time.Duration) {
	stopped := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(grace):
		slog.Warn("graceful gRPC stop timed out, closing connections", "grace", grace)
		srv.Stop()
		<-stopped
	}
}

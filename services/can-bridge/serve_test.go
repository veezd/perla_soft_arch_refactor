package main

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/bridge/bridgetest"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/canbus"
	dbcGen "github.com/Eko-Energia/Perla-main/services/internal/candb/gen"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

type serveFixture struct {
	bus    *bridgetest.Bus
	rep    *status.Reporter
	lis    *bufconn.Listener
	cancel context.CancelFunc
	done   chan error
}

// startServe uruchamia serveOn z magistrala w pamieci i bufconn, jak main z prawdziwymi adapterami.
func startServe(t *testing.T) serveFixture {
	t.Helper()
	rep := status.New("can-bridge", "test", status.Options{Clock: clock.Real()})
	fx := serveFixture{bus: bridgetest.New(), rep: rep, lis: bufconn.Listen(1 << 20), done: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	fx.cancel = cancel
	go func() { fx.done <- serveOn(ctx, fx.bus, fx.lis, clock.Real(), rep) }()
	t.Cleanup(cancel)
	return fx
}

// stop anuluje ctx i czeka na powrot serveOn, najwyzej within.
func (fx serveFixture) stop(t *testing.T, within time.Duration) {
	t.Helper()
	fx.cancel()
	select {
	case err := <-fx.done:
		if err != nil {
			t.Fatalf("serveOn() = %v, want nil after cancel", err)
		}
	case <-time.After(within):
		t.Fatalf("serveOn did not return within %v after cancel", within)
	}
}

func accVal() canbus.Received {
	return canbus.Received{Frame: dbcGen.NewSafeState_AccVal().SetAccVal_TrueVal(1).Frame(), Wall: time.Now(), MonoNs: 1}
}

// Klient, ktory przestal czytac (np. logger zawieszony na zapisie na karte SD), blokuje
// stream.Send na kontroli przeplywu HTTP/2. Zatrzymanie uslugi ma sie mimo to zakonczyc
// w ograniczonym czasie, a nie czekac na timeout systemd i SIGKILL.
func TestServeStopsWhenClientStopsReading(t *testing.T) {
	old := shutdownGrace
	shutdownGrace = 200 * time.Millisecond // ustawiane przed startem serveOn, wiec bez wyscigu
	t.Cleanup(func() { shutdownGrace = old })
	fx := startServe(t)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return fx.lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		// stale male okna (bez BDP), zeby Send po stronie serwera szybko sie zablokowal
		grpc.WithInitialWindowSize(1<<16), grpc.WithInitialConnWindowSize(1<<16))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	stream, err := canGrpc.NewCanBridgeServiceClient(conn).Subscribe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Add{Add: &canGrpc.Subscription{}}}); err != nil {
		t.Fatal(err)
	}

	// klient juz nic nie czyta; ramek jest wielokrotnie wiecej niz miesci okno 64 KiB
	for range 20000 {
		fx.bus.Inject(accVal())
	}
	fx.stop(t, shutdownGrace+3*time.Second)
}

// Ostatni raport (STOPPING/FAILED) ma zawierac ramki odebrane tuz przed zatrzymaniem,
// tak jak przed refaktorem, gdy frames_rx rosl od razu przy kazdej ramce.
func TestServeFinalHealthIncludesLastFrames(t *testing.T) {
	fx := startServe(t)
	const n = 5
	for range n {
		fx.bus.Inject(accVal())
	}
	fx.stop(t, shutdownGrace+3*time.Second)
	if got := fx.rep.Counter("frames_rx").Load(); got != n {
		t.Fatalf("frames_rx after stop = %d, want %d", got, n)
	}
}

// Stop tuz po starcie (zanim goroutyna z grpc.Server.Serve ruszy) to nadal czyste zatrzymanie:
// Serve zwraca wtedy grpc.ErrServerStopped, co nie jest bledem uslugi.
func TestServeStopRightAfterStartIsClean(t *testing.T) {
	for range 200 {
		fx := startServe(t)
		fx.stop(t, shutdownGrace+3*time.Second)
	}
}

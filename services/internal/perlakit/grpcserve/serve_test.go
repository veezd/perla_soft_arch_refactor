package grpcserve

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/test/bufconn"
)

func serveHealth(t *testing.T) (client healthpb.HealthClient, cancel context.CancelFunc, result <-chan error) {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan error, 1)
	go func() {
		res <- Serve(ctx, lis, func(s *grpc.Server) {
			healthpb.RegisterHealthServer(s, health.NewServer())
		})
	}()
	conn, err := grpc.NewClient("passthrough:///x",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); cancel() })
	return healthpb.NewHealthClient(conn), cancel, res
}

func TestServeServesRegisteredServicesAndStopsOnContextDone(t *testing.T) {
	client, cancel, result := serveHealth(t)

	ctx, c := context.WithTimeout(context.Background(), 2*time.Second)
	defer c()
	if _, err := client.Check(ctx, &healthpb.HealthCheckRequest{}); err != nil {
		t.Fatalf("Check: %v", err)
	}

	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Errorf("Serve returned %v, want nil after ctx done", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after ctx done")
	}
}

// Otwarty strumien nie moze zablokowac zamkniecia: po czasie na graceful stop serwer jest zatrzymywany.
func TestServeStopsDespiteOpenStream(t *testing.T) {
	old := shutdownGrace
	shutdownGrace = 200 * time.Millisecond
	t.Cleanup(func() { shutdownGrace = old })

	client, cancel, result := serveHealth(t)
	ctx, c := context.WithCancel(context.Background())
	defer c()
	stream, err := client.Watch(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil { // pierwszy status, strumien zostaje otwarty
		t.Fatal(err)
	}

	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Errorf("Serve returned %v, want nil", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve blocked on an open stream")
	}
}

func TestServeReturnsListenerError(t *testing.T) {
	lis := bufconn.Listen(1024)
	lis.Close()
	err := Serve(context.Background(), lis, func(*grpc.Server) {})
	if err == nil {
		t.Fatal("expected an error for a closed listener")
	}
}

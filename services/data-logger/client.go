package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

const (
	minBackoff = 500 * time.Millisecond
	maxBackoff = 10 * time.Second
	// Strumien dzialajacy dluzej niz to uznajemy za zdrowy i zerujemy backoff.
	healthyStream = 30 * time.Second
)

// subscribeForever utrzymuje subskrypcje wszystkich ramek can-bridge i wysyla je do out,
// az do anulowania ctx. Po kazdym zerwaniu (restart/crash can-bridge) laczy sie ponownie
// z wykladniczym backoffem. Keepalive nie jest potrzebny: bridge dziala na tej samej maszynie,
// wiec smierc procesu od razu zamyka polaczenie TCP.
func subscribeForever(ctx context.Context, addr string, out chan<- *canGrpc.Frame) error {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("grpc client for %s: %w", addr, err)
	}
	defer conn.Close()
	client := canGrpc.NewCanBridgeServiceClient(conn)

	backoff := minBackoff
	failures := 0
	for {
		started := time.Now()
		frames, err := stream(ctx, client, out)
		if ctx.Err() != nil {
			return nil
		}
		if frames > 0 || time.Since(started) > healthyStream {
			backoff, failures = minBackoff, 0
		}
		failures++
		// przy dlugiej niedostepnosci bridge'a nie zalewamy journala, co ~5 min jedno ostrzezenie
		if failures == 1 || failures%30 == 0 {
			slog.Warn("can-bridge stream ended, reconnecting", "addr", addr, "err", err, "frames", frames, "attempt", failures, "retry_in", backoff)
		} else {
			slog.Debug("can-bridge still unavailable", "err", err, "attempt", failures)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// stream otwiera jeden strumien Subscribe i przekazuje ramki do out, zwraca liczbe ramek.
// Add z pusta lista ID oznacza subskrypcje wszystkich ramek z obu zrodel.
func stream(ctx context.Context, client canGrpc.CanBridgeServiceClient, out chan<- *canGrpc.Frame) (int, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	s, err := client.Subscribe(ctx)
	if err != nil {
		return 0, err
	}
	all := &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Add{Add: &canGrpc.Subscription{}}}
	if err := s.Send(all); err != nil {
		return 0, err
	}
	slog.Info("subscribed to all frames")

	n := 0
	for {
		resp, err := s.Recv()
		if err != nil {
			return n, err
		}
		if resp.GetFrame() == nil {
			continue
		}
		select {
		case out <- resp.GetFrame():
			n++
		case <-ctx.Done():
			return n, ctx.Err()
		}
	}
}

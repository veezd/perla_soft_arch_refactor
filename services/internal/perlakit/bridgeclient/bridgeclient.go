// Package bridgeclient utrzymuje subskrypcje can-bridge: laczy sie, wysyla zadanie,
// przekazuje odpowiedzi do handlera i po zerwaniu laczy sie ponownie z backoffem.
// Wspolny klient dla data-logger, telemetry-uplink i vehicle-state.
package bridgeclient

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
	// Strumien dzialajacy co najmniej tak dlugo uznajemy za zdrowy i zerujemy backoff.
	healthyStream = 30 * time.Second
)

// Options to opcjonalne dodatki do Run.
type Options struct {
	// OnConnect jest wolane po nawiazaniu strumienia i wyslaniu zadania subskrypcji,
	// OnDisconnect po zakonczeniu takiego strumienia (tez przy anulowaniu ctx).
	// Wolane z goroutyny Run, wiec nie moga blokowac.
	OnConnect, OnDisconnect func()
	// DialOptions dopisywane do opcji polaczenia (np. WithContextDialer w testach).
	DialOptions []grpc.DialOption
}

// Run utrzymuje subskrypcje req u can-bridge pod addr i przekazuje kazda odpowiedz do handle
// (wolane sekwencyjnie, w kolejnosci odbioru) az do anulowania ctx, wtedy zwraca nil.
// Po kazdym zerwaniu laczy sie ponownie z backoffem 0,5 s -> 10 s (x2), zerowanym po
// strumieniu zdrowym przez 30 s, i wysyla req od nowa. Ostrzezenia sa rzadkie, zeby
// dluga niedostepnosc bridge'a nie zalala journala. Keepalive nie jest potrzebny: bridge
// dziala na tej samej maszynie, wiec smierc procesu od razu zamyka polaczenie TCP.
func Run(ctx context.Context, addr string, req *canGrpc.SubscribeRequest, handle func(*canGrpc.SubscribeResponse), opts ...Options) error {
	if req == nil {
		return fmt.Errorf("bridgeclient: nil SubscribeRequest")
	}
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}

	dial := append([]grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}, o.DialOptions...)
	conn, err := grpc.NewClient(addr, dial...)
	if err != nil {
		return fmt.Errorf("grpc client for %s: %w", addr, err)
	}
	defer conn.Close()
	client := canGrpc.NewCanBridgeServiceClient(conn)

	backoff := minBackoff
	failures := 0
	for {
		started := time.Now()
		n, err := stream(ctx, client, req, handle, o)
		if ctx.Err() != nil {
			return nil
		}
		streamDur := time.Since(started)
		backoff = retryDelay(backoff, streamDur)
		if streamDur >= healthyStream {
			failures = 0
		}
		failures++
		// przy dlugiej niedostepnosci bridge'a co ~5 min jedno ostrzezenie
		if failures == 1 || failures%30 == 0 {
			slog.Warn("can-bridge stream ended, reconnecting", "addr", addr, "err", err, "frames", n, "attempt", failures, "retry_in", backoff)
		} else {
			slog.Debug("can-bridge still unavailable", "err", err, "attempt", failures)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff = growBackoff(backoff)
	}
}

// retryDelay zwraca opoznienie przed kolejna proba: biezace cur albo minimalne,
// jesli ostatni strumien zyl dosc dlugo, by uznac go za zdrowy.
func retryDelay(cur, streamDur time.Duration) time.Duration {
	if streamDur >= healthyStream {
		return minBackoff
	}
	return cur
}

func growBackoff(d time.Duration) time.Duration { return min(d*2, maxBackoff) }

// stream otwiera jeden strumien Subscribe, wysyla req i przekazuje odpowiedzi do handle.
// Zwraca liczbe odebranych odpowiedzi i blad konczacy strumien.
func stream(ctx context.Context, client canGrpc.CanBridgeServiceClient, req *canGrpc.SubscribeRequest, handle func(*canGrpc.SubscribeResponse), o Options) (int, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	s, err := client.Subscribe(ctx)
	if err != nil {
		return 0, err
	}
	if err := s.Send(req); err != nil {
		return 0, err
	}
	slog.Info("subscribed to can-bridge")
	if o.OnConnect != nil {
		o.OnConnect()
	}
	if o.OnDisconnect != nil {
		defer o.OnDisconnect()
	}

	n := 0
	for {
		resp, err := s.Recv()
		if err != nil {
			return n, err
		}
		handle(resp)
		n++
	}
}

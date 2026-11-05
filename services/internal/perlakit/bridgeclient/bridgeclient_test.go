package bridgeclient

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
)

// fakeBridge to CanBridgeService na bufconn. Zachowanie kazdego polaczenia (kolejnego
// wywolania Subscribe) okresla serve; domyslnie wysyla ramki i trzyma strumien do konca ctx.
type fakeBridge struct {
	canGrpc.UnimplementedCanBridgeServiceServer

	lis *bufconn.Listener
	srv *grpc.Server

	mu       sync.Mutex
	requests []*canGrpc.SubscribeRequest // pierwsze zadanie z kazdego polaczenia
	conns    int

	// serve dostaje numer polaczenia (od 1); nil = nic nie wysylaj, czekaj na ctx.
	serve func(conn int, s grpc.BidiStreamingServer[canGrpc.SubscribeRequest, canGrpc.SubscribeResponse]) error
}

func newFakeBridge(t *testing.T) *fakeBridge {
	t.Helper()
	f := &fakeBridge{lis: bufconn.Listen(1 << 20), srv: grpc.NewServer()}
	canGrpc.RegisterCanBridgeServiceServer(f.srv, f)
	go f.srv.Serve(f.lis)
	t.Cleanup(f.srv.Stop)
	return f
}

func (f *fakeBridge) Subscribe(s grpc.BidiStreamingServer[canGrpc.SubscribeRequest, canGrpc.SubscribeResponse]) error {
	req, err := s.Recv()
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.conns++
	n := f.conns
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	if f.serve == nil {
		<-s.Context().Done()
		return nil
	}
	return f.serve(n, s)
}

func (f *fakeBridge) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func frame(id uint32) *canGrpc.SubscribeResponse {
	return &canGrpc.SubscribeResponse{Frame: &canGrpc.Frame{Id: id}, Source: canGrpc.FrameSource_FRAME_SOURCE_RECEIVED}
}

// dialVia kieruje polaczenia przez bufconn, ale dopiero od chwili upAt (wczesniej blad).
func (f *fakeBridge) dialVia(upAt time.Time) Options {
	return Options{DialOptions: []grpc.DialOption{
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			if time.Now().Before(upAt) {
				return nil, errors.New("bridge down")
			}
			return f.lis.DialContext(ctx)
		}),
	}}
}

func allReq() *canGrpc.SubscribeRequest {
	return &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Add{Add: &canGrpc.Subscription{}}}
}

func runAsync(ctx context.Context, f *fakeBridge, opts Options, handle func(*canGrpc.SubscribeResponse)) <-chan error {
	done := make(chan error, 1)
	go func() { done <- Run(ctx, "passthrough:///bridge", allReq(), handle, opts) }()
	return done
}

func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout: %s", what)
}

func TestStreamsFramesInOrderRequestSentOnce(t *testing.T) {
	f := newFakeBridge(t)
	f.serve = func(_ int, s grpc.BidiStreamingServer[canGrpc.SubscribeRequest, canGrpc.SubscribeResponse]) error {
		for _, id := range []uint32{1, 2, 3} {
			if err := s.Send(frame(id)); err != nil {
				return err
			}
		}
		<-s.Context().Done()
		return nil
	}
	var mu sync.Mutex
	var got []uint32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runAsync(ctx, f, f.dialVia(time.Time{}), func(r *canGrpc.SubscribeResponse) {
		mu.Lock()
		got = append(got, r.GetFrame().GetId())
		mu.Unlock()
	})
	waitFor(t, 2*time.Second, "3 ramki", func() bool { mu.Lock(); defer mu.Unlock(); return len(got) == 3 })
	mu.Lock()
	if got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("kolejnosc: %v", got)
	}
	mu.Unlock()
	if n := f.requestCount(); n != 1 {
		t.Fatalf("request wyslany %d razy, want 1", n)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestReconnectResendsRequest(t *testing.T) {
	f := newFakeBridge(t)
	f.serve = func(n int, s grpc.BidiStreamingServer[canGrpc.SubscribeRequest, canGrpc.SubscribeResponse]) error {
		if n == 1 {
			_ = s.Send(frame(10))
			return nil // zamknij strumien po jednej ramce
		}
		_ = s.Send(frame(20))
		_ = s.Send(frame(21))
		<-s.Context().Done()
		return nil
	}
	var mu sync.Mutex
	var got []uint32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runAsync(ctx, f, f.dialVia(time.Time{}), func(r *canGrpc.SubscribeResponse) {
		mu.Lock()
		got = append(got, r.GetFrame().GetId())
		mu.Unlock()
	})
	waitFor(t, 3*time.Second, "ramki po reconnect", func() bool { mu.Lock(); defer mu.Unlock(); return len(got) == 3 })
	mu.Lock()
	if got[0] != 10 || got[1] != 20 || got[2] != 21 {
		t.Fatalf("ramki: %v", got)
	}
	mu.Unlock()
	if n := f.requestCount(); n != 2 {
		t.Fatalf("request wyslany %d razy, want 2 (po jednym na polaczenie)", n)
	}
	cancel()
	<-done
}

func TestConnectsAfterBridgeComesUp(t *testing.T) {
	f := newFakeBridge(t)
	var connects, disconnects atomic.Int32
	opts := f.dialVia(time.Now().Add(time.Second))
	opts.OnConnect = func() { connects.Add(1) }
	opts.OnDisconnect = func() { disconnects.Add(1) }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := time.Now()
	done := runAsync(ctx, f, opts, func(*canGrpc.SubscribeResponse) {})
	waitFor(t, 4*time.Second, "OnConnect", func() bool { return connects.Load() == 1 })
	if el := time.Since(start); el < time.Second {
		t.Fatalf("polaczono po %v, przed startem bridge'a", el)
	}
	time.Sleep(100 * time.Millisecond)
	if connects.Load() != 1 {
		t.Fatalf("OnConnect x%d, want 1", connects.Load())
	}
	cancel()
	<-done
	if disconnects.Load() != 1 {
		t.Fatalf("OnDisconnect x%d, want 1", disconnects.Load())
	}
}

func TestCancelReturnsNilQuickly(t *testing.T) {
	t.Run("connected", func(t *testing.T) {
		f := newFakeBridge(t)
		var connected atomic.Bool
		opts := f.dialVia(time.Time{})
		opts.OnConnect = func() { connected.Store(true) }
		ctx, cancel := context.WithCancel(context.Background())
		done := runAsync(ctx, f, opts, func(*canGrpc.SubscribeResponse) {})
		waitFor(t, 2*time.Second, "connect", connected.Load)
		assertReturnsNil(t, cancel, done)
	})
	t.Run("backoff", func(t *testing.T) {
		f := newFakeBridge(t)
		ctx, cancel := context.WithCancel(context.Background())
		done := runAsync(ctx, f, f.dialVia(time.Now().Add(time.Hour)), func(*canGrpc.SubscribeResponse) {})
		time.Sleep(100 * time.Millisecond)
		assertReturnsNil(t, cancel, done)
	})
}

func assertReturnsNil(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Run nie wrocil w 100 ms po anulowaniu ctx")
	}
}

func TestRetryDelay(t *testing.T) {
	tests := []struct {
		name    string
		cur     time.Duration
		streamD time.Duration
		want    time.Duration
	}{
		{"keeps current delay", 4 * time.Second, time.Second, 4 * time.Second},
		{"not healthy at 29 s", 4 * time.Second, 29 * time.Second, 4 * time.Second},
		{"reset after 30 s healthy", 10 * time.Second, 30 * time.Second, 500 * time.Millisecond},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := retryDelay(tc.cur, tc.streamD); got != tc.want {
				t.Fatalf("retryDelay(%v,%v) = %v, want %v", tc.cur, tc.streamD, got, tc.want)
			}
		})
	}
}

func TestBackoffGrowsAndCaps(t *testing.T) {
	d := minBackoff
	var seq []time.Duration
	for range 7 {
		seq = append(seq, d)
		d = growBackoff(d)
	}
	want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 10 * time.Second}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("seq = %v, want %v", seq, want)
		}
	}
}

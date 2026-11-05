package status

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
)

const testInterval = 50 * time.Millisecond

// fakeHealth to HealthService na bufconn, ktory zapisuje wiadomosci z Report.
type fakeHealth struct {
	healthGrpc.UnimplementedHealthServiceServer

	lis *bufconn.Listener
	srv *grpc.Server

	mu      sync.Mutex
	msgs    []*healthGrpc.ServiceHealth
	streams int
	closed  int // strumienie zakonczone przez klienta (EOF)
	changed chan struct{}
}

func newFakeHealth(t *testing.T) *fakeHealth {
	t.Helper()
	f := &fakeHealth{
		lis:     bufconn.Listen(1 << 20),
		srv:     grpc.NewServer(),
		changed: make(chan struct{}, 1),
	}
	healthGrpc.RegisterHealthServiceServer(f.srv, f)
	go f.srv.Serve(f.lis)
	t.Cleanup(f.srv.Stop)
	return f
}

func (f *fakeHealth) Report(s grpc.ClientStreamingServer[healthGrpc.ServiceHealth, healthGrpc.ReportAck]) error {
	f.mu.Lock()
	f.streams++
	f.mu.Unlock()
	for {
		m, err := s.Recv()
		if errors.Is(err, io.EOF) {
			f.mu.Lock()
			f.closed++
			f.mu.Unlock()
			f.notify()
			return s.SendAndClose(&healthGrpc.ReportAck{})
		}
		if err != nil {
			return err
		}
		f.mu.Lock()
		f.msgs = append(f.msgs, m)
		f.mu.Unlock()
		f.notify()
	}
}

func (f *fakeHealth) notify() {
	select {
	case f.changed <- struct{}{}:
	default:
	}
}

func (f *fakeHealth) snapshot() []*healthGrpc.ServiceHealth {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*healthGrpc.ServiceHealth(nil), f.msgs...)
}

func (f *fakeHealth) closedStreams() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// waitFor czeka, az warunek na wiadomosciach bedzie prawdziwy, albo konczy test po timeout.
func (f *fakeHealth) waitFor(t *testing.T, timeout time.Duration, what string, cond func([]*healthGrpc.ServiceHealth) bool) []*healthGrpc.ServiceHealth {
	t.Helper()
	deadline := time.After(timeout)
	for {
		if msgs := f.snapshot(); cond(msgs) {
			return msgs
		}
		select {
		case <-f.changed:
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			t.Fatalf("timeout waiting for %s; got %d messages", what, len(f.snapshot()))
		}
	}
}

// opts kieruje polaczenia przez bufconn, ale dopiero od chwili upAt (wczesniej blad).
func (f *fakeHealth) opts(upAt time.Time) Options {
	return Options{
		Addr:     "passthrough:///health-monitor",
		Interval: testInterval,
		DialOptions: []grpc.DialOption{
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
				if time.Now().Before(upAt) {
					return nil, errors.New("health-monitor down")
				}
				return f.lis.DialContext(ctx)
			}),
		},
	}
}

// start uruchamia reporter i zwraca go razem z funkcja czekajaca na zakonczenie Run.
func start(t *testing.T, r *Reporter) (wait func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	var once sync.Once
	wait = func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("Run did not return after ctx cancel")
			}
		})
	}
	t.Cleanup(wait)
	return wait
}

func TestReporterSendsPeriodicStartingMessages(t *testing.T) {
	f := newFakeHealth(t)
	r := New("svc-a", "v1.2.3", f.opts(time.Time{}))
	start(t, r)

	msgs := f.waitFor(t, 3*time.Second, "2 messages", func(m []*healthGrpc.ServiceHealth) bool { return len(m) >= 2 })
	for i, m := range msgs[:2] {
		if m.GetState() != healthGrpc.HealthState_HEALTH_STATE_STARTING {
			t.Errorf("msg %d state = %v, want STARTING", i, m.GetState())
		}
		if m.GetService() != "svc-a" || m.GetVersion() != "v1.2.3" {
			t.Errorf("msg %d service/version = %q/%q", i, m.GetService(), m.GetVersion())
		}
		if m.GetHeader().GetService() != "svc-a" {
			t.Errorf("msg %d header.service = %q", i, m.GetHeader().GetService())
		}
		if m.GetHeader().GetPublishedUnixNs() == 0 || m.GetHeader().GetPublishedMonoNs() == 0 {
			t.Errorf("msg %d header time not set: %v", i, m.GetHeader())
		}
	}
	if msgs[1].GetHeader().GetSeq() <= msgs[0].GetHeader().GetSeq() {
		t.Errorf("seq not increasing: %d then %d", msgs[0].GetHeader().GetSeq(), msgs[1].GetHeader().GetSeq())
	}
}

func TestReporterDefaultsVersionToBuildVersion(t *testing.T) {
	f := newFakeHealth(t)
	old := BuildVersion
	BuildVersion = "abc1234-dirty"
	t.Cleanup(func() { BuildVersion = old })
	r := New("svc-a", "", f.opts(time.Time{}))
	start(t, r)

	msgs := f.waitFor(t, 3*time.Second, "1 message", func(m []*healthGrpc.ServiceHealth) bool { return len(m) >= 1 })
	if got := msgs[0].GetVersion(); got != "abc1234-dirty" {
		t.Errorf("version = %q, want BuildVersion", got)
	}
}

func TestSetStateIsSentImmediately(t *testing.T) {
	f := newFakeHealth(t)
	o := f.opts(time.Time{})
	o.Interval = time.Hour // tylko zmiana stanu moze wywolac wiadomosc po pierwszej
	r := New("svc-a", "v", o)
	start(t, r)
	f.waitFor(t, 3*time.Second, "first message", func(m []*healthGrpc.ServiceHealth) bool { return len(m) >= 1 })

	r.SetState(healthGrpc.HealthState_HEALTH_STATE_DEGRADED, "no frames")
	msgs := f.waitFor(t, time.Second, "DEGRADED message", func(m []*healthGrpc.ServiceHealth) bool {
		return len(m) >= 2 && m[len(m)-1].GetState() == healthGrpc.HealthState_HEALTH_STATE_DEGRADED
	})
	if got := msgs[len(msgs)-1].GetReason(); got != "no frames" {
		t.Errorf("reason = %q", got)
	}
}

func TestCountersAndGaugesAppearInNextMessage(t *testing.T) {
	f := newFakeHealth(t)
	r := New("svc-a", "v", f.opts(time.Time{}))
	r.Counter("frames_in").Add(2)
	r.Counter("frames_in").Add(3)
	r.Gauge("queue_fill").Set(0.25)
	start(t, r)

	msgs := f.waitFor(t, 3*time.Second, "message with counter", func(m []*healthGrpc.ServiceHealth) bool {
		return len(m) >= 1
	})
	last := msgs[len(msgs)-1]
	if got := last.GetCounters()["frames_in"]; got != 5 {
		t.Errorf("counters[frames_in] = %d, want 5", got)
	}
	if got := last.GetGauges()["queue_fill"]; got != 0.25 {
		t.Errorf("gauges[queue_fill] = %v, want 0.25", got)
	}
	if got := r.Counter("frames_in").Load(); got != 5 {
		t.Errorf("Load = %d, want 5", got)
	}
	if first, second := r.Counter("frames_in"), r.Counter("frames_in"); first != second {
		t.Error("Counter must return the same instance for one name")
	}
	if got := r.Gauge("queue_fill").Load(); got != 0.25 {
		t.Errorf("Gauge Load = %v", got)
	}
}

func TestUptimeComesFromReporterStart(t *testing.T) {
	f := newFakeHealth(t)
	clk := &clock.Manual{}
	clk.Set(time.Unix(1000, 0), 5_000_000_000)
	o := f.opts(time.Time{})
	o.Clock = clk
	r := New("svc-a", "v", o)
	clk.Advance(90 * time.Second)
	start(t, r)

	msgs := f.waitFor(t, 3*time.Second, "1 message", func(m []*healthGrpc.ServiceHealth) bool { return len(m) >= 1 })
	if got := msgs[0].GetUptimeS(); got != 90 {
		t.Errorf("uptime_s = %d, want 90", got)
	}
}

func TestReporterReconnectsAndSetStateNeverBlocks(t *testing.T) {
	f := newFakeHealth(t)
	r := New("svc-a", "v", f.opts(time.Now().Add(2*time.Second)))
	start(t, r)

	t0 := time.Now()
	r.SetState(healthGrpc.HealthState_HEALTH_STATE_OK, "")
	r.Counter("x").Add(1)
	r.Gauge("g").Set(1)
	if d := time.Since(t0); d > time.Millisecond {
		t.Errorf("SetState+Counter+Gauge during outage took %v, want < 1ms", d)
	}
	if n := len(f.snapshot()); n != 0 {
		t.Fatalf("got %d messages while server is down", n)
	}

	msgs := f.waitFor(t, 8*time.Second, "resumed messages", func(m []*healthGrpc.ServiceHealth) bool { return len(m) >= 3 })
	if got := msgs[0].GetState(); got != healthGrpc.HealthState_HEALTH_STATE_OK {
		t.Errorf("first message after outage state = %v, want OK (latest state)", got)
	}
}

func TestReporterReconnectsAfterStreamBreaks(t *testing.T) {
	f := newFakeHealth(t)
	r := New("svc-a", "v", f.opts(time.Time{}))
	start(t, r)
	f.waitFor(t, 3*time.Second, "first message", func(m []*healthGrpc.ServiceHealth) bool { return len(m) >= 1 })

	// zrywamy wszystkie strumienie po stronie serwera, ale zostawiamy go dzialajacego
	f.srv.Stop()
	f.srv = grpc.NewServer()
	healthGrpc.RegisterHealthServiceServer(f.srv, f)
	f.lis = bufconn.Listen(1 << 20)
	go f.srv.Serve(f.lis)
	t.Cleanup(f.srv.Stop)
	before := len(f.snapshot())

	f.waitFor(t, 8*time.Second, "messages after server restart", func(m []*healthGrpc.ServiceHealth) bool { return len(m) >= before+2 })
}

func TestStopSendsStoppingAndClosesStream(t *testing.T) {
	f := newFakeHealth(t)
	r := New("svc-a", "v", f.opts(time.Time{}))
	wait := start(t, r)
	r.SetState(healthGrpc.HealthState_HEALTH_STATE_OK, "")
	f.waitFor(t, 3*time.Second, "OK message", func(m []*healthGrpc.ServiceHealth) bool {
		return len(m) >= 1 && m[len(m)-1].GetState() == healthGrpc.HealthState_HEALTH_STATE_OK
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r.Stop(ctx)

	msgs := f.snapshot()
	if got := msgs[len(msgs)-1].GetState(); got != healthGrpc.HealthState_HEALTH_STATE_STOPPING {
		t.Errorf("last state = %v, want STOPPING", got)
	}
	if n := f.closedStreams(); n != 1 {
		t.Errorf("client-closed streams = %d, want 1", n)
	}
	n := len(msgs)
	time.Sleep(3 * testInterval)
	if got := len(f.snapshot()); got != n {
		t.Errorf("messages after Stop: %d -> %d, want none", n, got)
	}
	wait() // Run musi wrocic po Stop, nawet bez anulowania ctx
}

func TestStopWithoutRunReturnsImmediately(t *testing.T) {
	f := newFakeHealth(t)
	r := New("svc-a", "v", f.opts(time.Time{}))
	done := make(chan struct{})
	go func() { r.Stop(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Stop without Run blocked")
	}
}

func TestStopWhileServerDownReturns(t *testing.T) {
	f := newFakeHealth(t)
	r := New("svc-a", "v", f.opts(time.Now().Add(time.Hour)))
	start(t, r)
	time.Sleep(100 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	t0 := time.Now()
	r.Stop(ctx)
	if d := time.Since(t0); d > time.Second {
		t.Errorf("Stop took %v with server down", d)
	}
}

package main

import (
	"context"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/canbus"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/codec"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/server"
	dbcGen "github.com/Eko-Energia/Perla-main/services/internal/candb/gen"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"go.einride.tech/can"
)

const startMono = int64(100 * time.Second)

type stateLog struct {
	state  healthGrpc.HealthState
	reason string
	calls  int
}

func (s *stateLog) set(st healthGrpc.HealthState, reason string) {
	s.state, s.reason = st, reason
	s.calls++
}

func newTestMonitor(t *testing.T) (*monitor, *clock.Manual, *stateLog, *status.Reporter) {
	t.Helper()
	clk := &clock.Manual{}
	clk.Set(time.Unix(1000, 0), startMono)
	rep := status.New("can-bridge", "test", status.Options{Clock: clk})
	log := &stateLog{}
	return newMonitor(clk, rep, log.set), clk, log, rep
}

func TestSilentBusIsOKFirstThenDegradedAfter3s(t *testing.T) {
	m, clk, log, rep := newTestMonitor(t)

	clk.Advance(2900 * time.Millisecond)
	m.update(server.Stats{})
	if log.state != healthGrpc.HealthState_HEALTH_STATE_OK {
		t.Fatalf("state after 2.9 s of silence = %v, want OK", log.state)
	}

	clk.Advance(100 * time.Millisecond)
	m.update(server.Stats{})
	if log.state != healthGrpc.HealthState_HEALTH_STATE_DEGRADED {
		t.Fatalf("state after 3 s of silence = %v, want DEGRADED (never FAILED)", log.state)
	}
	if log.reason == "" {
		t.Fatal("DEGRADED without a reason")
	}
	if got := rep.Gauge("last_frame_age_ms").Load(); got != 3000 {
		t.Fatalf("last_frame_age_ms = %v, want 3000 (age since start before the first frame)", got)
	}
}

func TestDegradedReasonIsStableSoReporterDoesNotResendEveryTick(t *testing.T) {
	m, clk, log, _ := newTestMonitor(t)
	clk.Advance(4 * time.Second)
	m.update(server.Stats{})
	first := log.reason
	clk.Advance(5 * time.Second)
	m.update(server.Stats{})
	if log.reason != first {
		t.Fatalf("reason changed from %q to %q while the condition is the same", first, log.reason)
	}
}

func TestFrameRestoresOKAndResetsAge(t *testing.T) {
	m, clk, log, rep := newTestMonitor(t)
	clk.Advance(5 * time.Second)
	m.update(server.Stats{})
	if log.state != healthGrpc.HealthState_HEALTH_STATE_DEGRADED {
		t.Fatalf("precondition: state = %v, want DEGRADED", log.state)
	}

	m.onFrame()
	clk.Advance(250 * time.Millisecond)
	m.update(server.Stats{})
	if log.state != healthGrpc.HealthState_HEALTH_STATE_OK {
		t.Fatalf("state after a frame = %v, want OK", log.state)
	}
	if got := rep.Gauge("last_frame_age_ms").Load(); got != 250 {
		t.Fatalf("last_frame_age_ms = %v, want 250", got)
	}
	if got := rep.Counter("frames_rx").Load(); got != 1 {
		t.Fatalf("frames_rx = %d, want 1", got)
	}
}

func TestUpdateSyncsServerStatsIntoCountersAndGauges(t *testing.T) {
	m, _, _, rep := newTestMonitor(t)

	m.update(server.Stats{Subscribers: 2, Transmitted: 3, Dropped: 4})
	m.update(server.Stats{Subscribers: 1, Transmitted: 3, Dropped: 4}) // same totals: no double count
	if got := rep.Gauge("subscribers").Load(); got != 1 {
		t.Fatalf("subscribers = %v, want 1", got)
	}
	if got := rep.Counter("frames_tx").Load(); got != 3 {
		t.Fatalf("frames_tx = %d, want 3", got)
	}
	if got := rep.Counter("dropped_slow_subscriber").Load(); got != 4 {
		t.Fatalf("dropped_slow_subscriber = %d, want 4", got)
	}

	m.update(server.Stats{Transmitted: 5, Dropped: 4})
	if got := rep.Counter("frames_tx").Load(); got != 5 {
		t.Fatalf("frames_tx = %d, want 5", got)
	}
}

// Watchdog: petla odbioru ma byc "zywa" takze na cichej magistrali (tick bezczynnosci).
func TestWatchdogAliveOnFrameOrIdleTickOnly(t *testing.T) {
	m, _, _, _ := newTestMonitor(t)
	if m.alive() {
		t.Fatal("alive() before the rx loop did anything = true")
	}
	m.onIdle()
	if !m.alive() {
		t.Fatal("alive() after an idle tick = false")
	}
	if m.alive() {
		t.Fatal("alive() with no progress since the last check = true")
	}
	m.onFrame()
	if !m.alive() {
		t.Fatal("alive() after a frame = false")
	}
}

func newTestRx(t *testing.T) (*rx, *status.Reporter) {
	t.Helper()
	m, _, _, rep := newTestMonitor(t)
	c := codec.New(dbcGen.Messages().Database())
	return &rx{codec: c, bridge: server.NewServer(c, nopTx{}), mon: m, limiter: logging.NewLimiter(nil)}, rep
}

type nopTx struct{}

func (nopTx) Transmit(context.Context, can.Frame) error { return nil }

func TestRxCountsEveryFrameAndOnlyRealDecodeErrors(t *testing.T) {
	r, rep := newTestRx(t)
	now := time.Now()

	good := dbcGen.NewSafeState_AccVal().SetAccVal_TrueVal(1).Frame()
	r.handle(canbus.Received{Frame: good, Wall: now, MonoNs: 1})
	r.handle(canbus.Received{Frame: good, Wall: now, MonoNs: 2, Local: true}) // sent from this host, still seen on the socket
	r.handle(canbus.Received{Frame: can.Frame{ID: 0x7FF, Length: 1}, Wall: now, MonoNs: 3})
	r.handle(canbus.Received{Frame: can.Frame{ID: 0x40, IsRemote: true}, Wall: now, MonoNs: 4})

	badLen := good
	badLen.Length = 1
	r.handle(canbus.Received{Frame: badLen, Wall: now, MonoNs: 5})

	if got := rep.Counter("frames_rx").Load(); got != 5 {
		t.Fatalf("frames_rx = %d, want 5 (every frame on the socket)", got)
	}
	if got := rep.Counter("decode_errors").Load(); got != 1 {
		t.Fatalf("decode_errors = %d, want 1 (unknown id and RTR are not errors)", got)
	}
}

// Limiter ogranicza tylko logi: licznik decode_errors rosnie przy kazdej zlej ramce.
func TestRxDecodeErrorsCountedEvenWhenLogSuppressed(t *testing.T) {
	r, rep := newTestRx(t)
	bad := dbcGen.NewSafeState_AccVal().SetAccVal_TrueVal(1).Frame()
	bad.Length = 1
	for i := range 3 {
		r.handle(canbus.Received{Frame: bad, Wall: time.Now(), MonoNs: int64(i + 1)})
	}
	if got := rep.Counter("decode_errors").Load(); got != 3 {
		t.Fatalf("decode_errors = %d, want 3", got)
	}
}

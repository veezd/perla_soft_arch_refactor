package main

import (
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/bridge"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

const startMono = int64(100 * time.Second)

type stateLog struct {
	state  healthGrpc.HealthState
	reason string
}

func (s *stateLog) set(st healthGrpc.HealthState, reason string) { s.state, s.reason = st, reason }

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
	m.update(bridge.Stats{LastFrameMono: startMono})
	if log.state != healthGrpc.HealthState_HEALTH_STATE_OK {
		t.Fatalf("state after 2.9 s of silence = %v, want OK", log.state)
	}

	clk.Advance(100 * time.Millisecond)
	m.update(bridge.Stats{LastFrameMono: startMono})
	if log.state != healthGrpc.HealthState_HEALTH_STATE_DEGRADED || log.reason != silentReason {
		t.Fatalf("state after 3 s of silence = %v %q, want DEGRADED %q", log.state, log.reason, silentReason)
	}
	if got := rep.Gauge("last_frame_age_ms").Load(); got != 3000 {
		t.Fatalf("last_frame_age_ms = %v, want 3000", got)
	}
}

func TestUpdateSyncsStatsIntoCountersOnce(t *testing.T) {
	m, clk, _, rep := newTestMonitor(t)
	s := bridge.Stats{FramesRx: 7, DecodeErrors: 1, Transmitted: 3, Dropped: 4, Subscribers: 2, LastFrameMono: clk.Mono()}
	m.update(s)
	s.Subscribers = 1
	m.update(s) // te same sumy: bez podwojnego liczenia
	for name, want := range map[string]uint64{"frames_rx": 7, "decode_errors": 1, "frames_tx": 3, "dropped_slow_subscriber": 4} {
		if got := rep.Counter(name).Load(); got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}
	if got := rep.Gauge("subscribers").Load(); got != 1 {
		t.Fatalf("subscribers = %v, want 1", got)
	}
}

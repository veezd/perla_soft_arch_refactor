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

func TestEvaluate(t *testing.T) {
	const (
		ok       = healthGrpc.HealthState_HEALTH_STATE_OK
		degraded = healthGrpc.HealthState_HEALTH_STATE_DEGRADED
	)
	ms := func(d time.Duration) int64 { return int64(d) }
	tests := []struct {
		name      string
		lastFrame int64
		now       int64
		state     healthGrpc.HealthState
		reason    string
		ageMs     float64
	}{
		{"silent 2.9 s since start", startMono, startMono + ms(2900*time.Millisecond), ok, "", 2900},
		{"silent 3 s since start", startMono, startMono + ms(3*time.Second), degraded, silentReason, 3000},
		{"frame 250 ms ago", startMono + ms(10*time.Second), startMono + ms(10250*time.Millisecond), ok, "", 250},
		{"frame 1 min ago", startMono, startMono + ms(time.Minute), degraded, silentReason, 60000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := evaluate(bridge.Stats{LastFrameMono: tt.lastFrame}, tt.now)
			if v.state != tt.state || v.reason != tt.reason || v.lastFrameAgeMs != tt.ageMs {
				t.Fatalf("evaluate() = %+v, want state=%v reason=%q age=%v", v, tt.state, tt.reason, tt.ageMs)
			}
		})
	}
}

// Staly powod: reporter wysyla od razu tylko przy zmianie stanu albo powodu.
func TestDegradedReasonIsStable(t *testing.T) {
	s := bridge.Stats{LastFrameMono: startMono}
	first := evaluate(s, startMono+int64(4*time.Second))
	later := evaluate(s, startMono+int64(9*time.Second))
	if first.reason == "" || first.reason != later.reason {
		t.Fatalf("reasons %q then %q, want the same non-empty reason", first.reason, later.reason)
	}
}

type stateLog struct {
	state  healthGrpc.HealthState
	reason string
}

func (s *stateLog) set(st healthGrpc.HealthState, reason string) { s.state, s.reason = st, reason }

func TestSinkAppliesDeltasOnce(t *testing.T) {
	clk := &clock.Manual{}
	clk.Set(time.Unix(1000, 0), startMono)
	rep := status.New("can-bridge", "test", status.Options{Clock: clk})
	log := &stateLog{}
	sink := newHealthSink(rep, log.set)

	s := bridge.Stats{FramesRx: 7, DecodeErrors: 1, Transmitted: 3, Dropped: 4, KernelDropped: 2, Subscribers: 2, LastFrameMono: startMono}
	sink.apply(s, startMono+int64(250*time.Millisecond))
	s.Subscribers = 1
	sink.apply(s, startMono+int64(500*time.Millisecond)) // te same sumy: bez podwojnego liczenia
	want := map[string]uint64{"frames_rx": 7, "decode_errors": 1, "frames_tx": 3, "dropped_slow_subscriber": 4, "rx_kernel_dropped": 2}
	for name, w := range want {
		if got := rep.Counter(name).Load(); got != w {
			t.Errorf("%s = %d, want %d", name, got, w)
		}
	}

	s.KernelDropped = 5
	sink.apply(s, startMono+int64(3*time.Second))
	if got := rep.Counter("rx_kernel_dropped").Load(); got != 5 {
		t.Errorf("rx_kernel_dropped = %d, want 5", got)
	}
	if got := rep.Gauge("subscribers").Load(); got != 1 {
		t.Errorf("subscribers = %v, want 1", got)
	}
	if got := rep.Gauge("last_frame_age_ms").Load(); got != 3000 {
		t.Errorf("last_frame_age_ms = %v, want 3000", got)
	}
	if log.state != healthGrpc.HealthState_HEALTH_STATE_DEGRADED || log.reason != silentReason {
		t.Errorf("state = %v %q, want DEGRADED %q", log.state, log.reason, silentReason)
	}
}

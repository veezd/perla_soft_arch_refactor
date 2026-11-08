package main

import (
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/bridge"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

// Po tylu sekundach bez ramki zglaszamy DEGRADED. Cicha magistrala (np. auto stoi
// wylaczone) nie jest awaria can-bridge, wiec nigdy FAILED.
const silentAfter = 3 * time.Second

// Powod DEGRADED jest staly, inaczej kazda zmiana tekstu wymuszalaby natychmiastowa
// wysylke do health-monitor.
const silentReason = "no CAN frame for 3 s or more"

// monitor przepisuje migawke bridge.Stats na liczniki i stan w status reporterze.
type monitor struct {
	clk      clock.Clock
	setState func(healthGrpc.HealthState, string)

	framesRx, framesTx, decodeErrors, dropped *status.Counter
	subscribers, lastFrameAge                 *status.Gauge

	// poprzednia migawka: liczniki reportera rosna o roznice sum
	prev bridge.Stats
}

func newMonitor(clk clock.Clock, rep *status.Reporter, setState func(healthGrpc.HealthState, string)) *monitor {
	return &monitor{
		clk:          clk,
		setState:     setState,
		framesRx:     rep.Counter("frames_rx"),
		framesTx:     rep.Counter("frames_tx"),
		decodeErrors: rep.Counter("decode_errors"),
		dropped:      rep.Counter("dropped_slow_subscriber"),
		subscribers:  rep.Gauge("subscribers"),
		lastFrameAge: rep.Gauge("last_frame_age_ms"),
	}
}

// addDelta dodaje do licznika przyrost sumy od poprzedniej migawki (sumy nie maleja).
func addDelta(c *status.Counter, cur, prev uint64) {
	if cur > prev {
		c.Add(cur - prev)
	}
}

// update przepisuje migawke i ocenia stan. Wolac okresowo (kilka razy na sekunde).
func (m *monitor) update(s bridge.Stats) {
	addDelta(m.framesRx, s.FramesRx, m.prev.FramesRx)
	addDelta(m.framesTx, s.Transmitted, m.prev.Transmitted)
	addDelta(m.decodeErrors, s.DecodeErrors, m.prev.DecodeErrors)
	addDelta(m.dropped, s.Dropped, m.prev.Dropped)
	m.prev = s
	m.subscribers.Set(float64(s.Subscribers))

	age := time.Duration(m.clk.Mono() - s.LastFrameMono)
	m.lastFrameAge.Set(float64(age.Milliseconds()))
	if age >= silentAfter {
		m.setState(healthGrpc.HealthState_HEALTH_STATE_DEGRADED, silentReason)
		return
	}
	m.setState(healthGrpc.HealthState_HEALTH_STATE_OK, "")
}

package main

import (
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/bridge"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

// Po tylu sekundach bez ramki zglaszamy DEGRADED. Cicha magistrala (np. auto stoi
// wylaczone) nie jest awaria can-bridge, wiec nigdy FAILED.
const silentAfter = 3 * time.Second

// Powod DEGRADED jest staly, inaczej kazda zmiana tekstu wymuszalaby natychmiastowa
// wysylke do health-monitor.
const silentReason = "no CAN frame for 3 s or more"

// verdict to ocena zdrowia can-bridge z jednej migawki.
type verdict struct {
	state          healthGrpc.HealthState
	reason         string
	lastFrameAgeMs float64
}

// evaluate ocenia stan z migawki i biezacego CLOCK_MONOTONIC. Czysta funkcja.
// Przed pierwsza ramka Stats.LastFrameMono to czas startu, wiec wiek liczy sie od startu.
func evaluate(s bridge.Stats, nowMono int64) verdict {
	age := time.Duration(nowMono - s.LastFrameMono)
	v := verdict{state: healthGrpc.HealthState_HEALTH_STATE_OK, lastFrameAgeMs: float64(age.Milliseconds())}
	if age >= silentAfter {
		v.state, v.reason = healthGrpc.HealthState_HEALTH_STATE_DEGRADED, silentReason
	}
	return v
}

// healthSink przepisuje kolejne migawki bridge.Stats do status reportera: gauge ustawia,
// liczniki zwieksza o przyrost sum od poprzedniej migawki (status.Counter umie tylko Add).
type healthSink struct {
	setState func(healthGrpc.HealthState, string)

	framesRx, framesTx, decodeErrors, dropped, kernelDropped *status.Counter
	subscribers, lastFrameAge                                *status.Gauge

	prev bridge.Stats
}

func newHealthSink(rep *status.Reporter, setState func(healthGrpc.HealthState, string)) *healthSink {
	return &healthSink{
		setState:      setState,
		framesRx:      rep.Counter("frames_rx"),
		framesTx:      rep.Counter("frames_tx"),
		decodeErrors:  rep.Counter("decode_errors"),
		dropped:       rep.Counter("dropped_slow_subscriber"),
		kernelDropped: rep.Counter("rx_kernel_dropped"),
		subscribers:   rep.Gauge("subscribers"),
		lastFrameAge:  rep.Gauge("last_frame_age_ms"),
	}
}

// addDelta dodaje do licznika przyrost sumy (sumy w Stats nie maleja).
func addDelta(c *status.Counter, cur, prev uint64) {
	if cur > prev {
		c.Add(cur - prev)
	}
}

// apply wolac przy starcie i okresowo (kilka razy na sekunde) z jednej goroutine.
func (h *healthSink) apply(s bridge.Stats, nowMono int64) {
	addDelta(h.framesRx, s.FramesRx, h.prev.FramesRx)
	addDelta(h.framesTx, s.Transmitted, h.prev.Transmitted)
	addDelta(h.decodeErrors, s.DecodeErrors, h.prev.DecodeErrors)
	addDelta(h.dropped, s.Dropped, h.prev.Dropped)
	addDelta(h.kernelDropped, s.KernelDropped, h.prev.KernelDropped)
	h.prev = s
	h.subscribers.Set(float64(s.Subscribers))

	v := evaluate(s, nowMono)
	h.lastFrameAge.Set(v.lastFrameAgeMs)
	h.setState(v.state, v.reason)
}

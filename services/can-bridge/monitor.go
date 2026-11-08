package main

import (
	"errors"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/canbus"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/codec"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/server"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/sdnotify"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

// Po tylu sekundach bez ramki zglaszamy DEGRADED. Cicha magistrala (np. auto stoi
// wylaczone) nie jest awaria can-bridge, wiec nigdy FAILED.
const silentAfter = 3 * time.Second

// Powod DEGRADED jest staly, inaczej kazda zmiana tekstu wymuszalaby natychmiastowa
// wysylke do health-monitor.
const silentReason = "no CAN frame for 3 s or more"

// monitor zamienia to, co widzi petla odbioru i serwer gRPC, na liczniki i stan w status
// reporterze oraz na sygnal zycia dla watchdoga systemd.
type monitor struct {
	clk      clock.Clock
	setState func(healthGrpc.HealthState, string)
	startNs  int64

	lastFrameNs atomic.Int64
	hb          sdnotify.Progress

	framesRx, framesTx, decodeErrors, dropped *status.Counter
	subscribers, lastFrameAge                 *status.Gauge

	// poprzednie sumy z server.Stats, licznik rosnie o roznice
	prevTx, prevDropped uint64
}

func newMonitor(clk clock.Clock, rep *status.Reporter, setState func(healthGrpc.HealthState, string)) *monitor {
	m := &monitor{
		clk:          clk,
		setState:     setState,
		startNs:      clk.Mono(),
		framesRx:     rep.Counter("frames_rx"),
		framesTx:     rep.Counter("frames_tx"),
		decodeErrors: rep.Counter("decode_errors"),
		dropped:      rep.Counter("dropped_slow_subscriber"),
		subscribers:  rep.Gauge("subscribers"),
		lastFrameAge: rep.Gauge("last_frame_age_ms"),
	}
	m.lastFrameNs.Store(m.startNs)
	return m
}

// onFrame wolac po kazdej ramce odczytanej z gniazda (takze nadanej z tego hosta i RTR).
func (m *monitor) onFrame() {
	m.lastFrameNs.Store(m.clk.Mono())
	m.framesRx.Add(1)
	m.hb.Beat()
}

// onIdle wolac, gdy odczyt z gniazda przekroczyl czas (cicha magistrala).
func (m *monitor) onIdle() { m.hb.Beat() }

func (m *monitor) onDecodeError() { m.decodeErrors.Add(1) }

// alive to funkcja dla sdnotify.Watchdog: petla odbioru zrobila postep od ostatniego pytania.
func (m *monitor) alive() bool { return m.hb.Alive() }

// update przepisuje statystyki serwera i ocenia stan. Wolac okresowo (kilka razy na sekunde).
// Przed pierwsza ramka wiek liczymy od startu uslugi.
func (m *monitor) update(s server.Stats) {
	m.subscribers.Set(float64(s.Subscribers))
	if s.Transmitted > m.prevTx {
		m.framesTx.Add(s.Transmitted - m.prevTx)
		m.prevTx = s.Transmitted
	}
	if s.Dropped > m.prevDropped {
		m.dropped.Add(s.Dropped - m.prevDropped)
		m.prevDropped = s.Dropped
	}

	age := time.Duration(m.clk.Mono() - m.lastFrameNs.Load())
	m.lastFrameAge.Set(float64(age.Milliseconds()))
	if age >= silentAfter {
		m.setState(healthGrpc.HealthState_HEALTH_STATE_DEGRADED, silentReason)
		return
	}
	m.setState(healthGrpc.HealthState_HEALTH_STATE_OK, "")
}

// rx to obsluga ramki z magistrali: dekodowanie i publikacja do subskrybentow.
type rx struct {
	codec   *codec.Codec
	bridge  *server.CanBridgeServer
	mon     *monitor
	limiter *logging.Limiter // ostrzezenia o bledach dekodowania: jedno na ID na okno limitera
}

func (r *rx) handle(rcv canbus.Received) {
	f := rcv.Frame
	r.mon.onFrame()
	if f.IsRemote {
		return // ramki RTR nie niosa sygnalow
	}
	decoded, err := r.codec.Decode(f, rcv.Wall, rcv.MonoNs)
	if err != nil {
		// ramki spoza DBC sa na magistrali normalne, nie zasmiecamy journala
		if !errors.Is(err, codec.ErrUnknownFrame) {
			r.mon.onDecodeError()
			// Zapis do journala jest synchroniczny w petli odbioru: wezel wysylajacy zla ramke
			// 100 razy/s nie moze zasypac journala ani spowalniac odbioru. Licznik rosnie zawsze.
			if ok, suppressed := r.limiter.Allow("decode:" + strconv.FormatUint(uint64(f.ID), 16)); ok {
				slog.Warn("failed to decode frame", "frame", f.String(), "err", err, "suppressed", suppressed)
			}
		}
		return
	}
	source := canGrpc.FrameSource_FRAME_SOURCE_RECEIVED
	if rcv.Local {
		source = canGrpc.FrameSource_FRAME_SOURCE_TRANSMITTED
	}
	r.bridge.Publish(decoded, source)
}

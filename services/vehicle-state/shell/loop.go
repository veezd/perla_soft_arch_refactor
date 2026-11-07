package shell

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/sdnotify"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

const (
	// ServiceName trafia do Header.service kazdego opublikowanego stanu.
	ServiceName = "vehicle-state"
	// tickInterval to okres ticka rdzeni (wyswietlacz potrzebuje ziarna ok. 33 ms, rdzenie
	// maja wlasne okresy publikacji i odmierzaja je z nowMono).
	tickInterval = 25 * time.Millisecond
)

// Env implementuje core.Env: tylko do odczytu widok powloki dla rdzeni. Pole lastFrameMono
// zapisuje petla, atomic wystarcza tez dla gauge i testow czytajacych z innej goroutyny.
type Env struct {
	lastFrameMono atomic.Int64
	faultSuffixes []string
	stateDir      string
}

// NewEnv tworzy Env z flag bazowych.
func NewEnv(cfg *Config) *Env {
	return &Env{faultSuffixes: cfg.FaultSuffixes, stateDir: cfg.StateDir}
}

func (e *Env) LastFrameMono() int64    { return e.lastFrameMono.Load() }
func (e *Env) FaultSuffixes() []string { return e.faultSuffixes }
func (e *Env) StateDir() string        { return e.stateDir }

// noteFrame zapamietuje czas odbioru ramki; nie cofa sie, bo migawka po ponownym polaczeniu
// z can-bridge odtwarza starsze ramki.
func (e *Env) noteFrame(mono int64) {
	if mono > e.lastFrameMono.Load() {
		e.lastFrameMono.Store(mono)
	}
}

// Publisher to odbiorca opublikowanych stanow (grpcserve.Broker).
type Publisher interface {
	Publish(kind stateGrpc.Kind, u *stateGrpc.StateUpdate)
}

// slot to rdzen razem z rolami, ktore pelni (sprawdzonymi raz, przy starcie).
type slot struct {
	core     core.Core
	frame    core.FrameCore
	tick     core.TickCore
	health   core.HealthConsumer
	shutdown core.Shutdowner
	ids      map[uint32]struct{} // ID z Frames()
	faults   bool                // dostaje tez ramki usterek
}

// Loop to jedyna goroutyna, ktora dotyka rdzeni. Zdarzenia: ramka CAN, SystemHealth, tick,
// anulowanie ctx. Kazde zdarzenie wola rdzenie w stalej kolejnosci, a ich wyjscia sa
// publikowane i przekazywane dalszym rdzeniom (patrz pakiet core). Naglowek (service, seq
// per rodzaj, published_*) ustawia tylko publish.
type Loop struct {
	slots    []slot
	faultIDs map[uint32]struct{}
	env      *Env
	clk      clock.Clock
	pub      Publisher

	frames *dropQueue[*canGrpc.Frame]
	health *dropQueue[*healthGrpc.SystemHealth]

	tickEvery time.Duration
	afterTick func() // opcjonalne: po kazdym ticku (ocena statusu), w goroutynie petli
	hb        sdnotify.Progress
	limiter   *logging.Limiter

	seq        map[stateGrpc.Kind]uint64
	outputs    *status.Counter
	badOutputs *status.Counter
	stats      *statsPublisher // liczniki rdzeni (core.StatsSource) -> perlakit/status
}

func newLoop(cores []core.Core, in *inputs, env *Env, clk clock.Clock, pub Publisher,
	frames *dropQueue[*canGrpc.Frame], rep Reporter) *Loop {
	l := &Loop{
		faultIDs:   in.faultIDs,
		env:        env,
		clk:        clk,
		pub:        pub,
		frames:     frames,
		health:     newDropQueue[*healthGrpc.SystemHealth](healthBuffer, nil),
		tickEvery:  tickInterval,
		limiter:    logging.NewLimiter(clk),
		seq:        make(map[stateGrpc.Kind]uint64),
		outputs:    rep.Counter("outputs"),
		badOutputs: rep.Counter("bad_outputs"),
	}
	for i, c := range cores {
		s := slot{core: c, ids: in.perCore[i]}
		s.frame, _ = c.(core.FrameCore)
		s.tick, _ = c.(core.TickCore)
		s.health, _ = c.(core.HealthConsumer)
		s.shutdown, _ = c.(core.Shutdowner)
		if f, ok := c.(core.FaultFrameCore); ok {
			s.frame, s.faults = f, true
		}
		l.slots = append(l.slots, s)
	}
	l.stats = newStatsPublisher(cores, rep, clk.Mono())
	return l
}

// Run obsluguje zdarzenia do anulowania ctx. Potem raz wola Shutdown rdzeni (w kolejnosci
// rejestracji) i wraca, wiec po powrocie Run rdzenie sa zamkniete (np. przebieg zapisany).
func (l *Loop) Run(ctx context.Context) {
	defer l.shutdown()
	t := time.NewTicker(l.tickEvery)
	defer t.Stop()
	for {
		l.hb.Beat() // zywa petla dla sdnotify.Watchdog
		select {
		case f := <-l.frames.ch:
			l.onFrame(f)
		case h := <-l.health.ch:
			l.onHealth(h)
		case <-t.C:
			l.onTick()
		case <-ctx.Done():
			return
		}
	}
}

func (l *Loop) shutdown() {
	for _, s := range l.slots {
		if s.shutdown != nil {
			slog.Info("shutting down core", "core", s.core.Name())
			s.shutdown.Shutdown()
		}
	}
}

func (l *Loop) onFrame(f *canGrpc.Frame) {
	now := l.clk.Mono()
	mono := f.GetReceivedMonoNs()
	if mono <= 0 {
		mono = now // can-bridge nie podal czasu: ramka przyszla "teraz"
	}
	l.env.noteFrame(mono) // przed rdzeniami, zeby wyswietlacz widzial ta ramke
	_, isFault := l.faultIDs[f.GetId()]
	for i := range l.slots {
		s := &l.slots[i]
		if s.frame == nil {
			continue
		}
		if _, ok := s.ids[f.GetId()]; ok || (s.faults && isFault) {
			l.emit(i, s.frame.OnFrame(f, now), now)
		}
	}
}

func (l *Loop) onHealth(h *healthGrpc.SystemHealth) {
	now := l.clk.Mono()
	for i := range l.slots {
		if s := &l.slots[i]; s.health != nil {
			l.emit(i, s.health.OnHealth(h, now), now)
		}
	}
}

func (l *Loop) onTick() {
	now := l.clk.Mono()
	for i := range l.slots {
		if s := &l.slots[i]; s.tick != nil {
			l.emit(i, s.tick.OnTick(now), now)
		}
	}
	l.stats.tick(now)
	if l.afterTick != nil {
		l.afterTick()
	}
}

// emit publikuje wyjscia rdzenia o indeksie from i przekazuje kazde z nich wszystkim
// pozniejszym rdzeniom, ktore je konsumuja; ich wyjscia ida dalej tak samo.
func (l *Loop) emit(from int, outs []core.Output, now int64) {
	for _, o := range outs {
		if !l.publish(from, o) {
			continue
		}
		for j := from + 1; j < len(l.slots); j++ {
			if next := deliver(l.slots[j].core, o, now); len(next) > 0 {
				l.emit(j, next, now)
			}
		}
	}
}

// publish ustawia naglowek (jedyne miejsce: service, seq per rodzaj od 1, published_*) i
// przekazuje wyjscie do serwera. false = wyjscie bylo puste albo bez wartosci (blad rdzenia).
func (l *Loop) publish(from int, o core.Output) bool {
	kind, h, ok := header(o)
	if !ok {
		l.badOutputs.Add(1)
		if allow, suppressed := l.limiter.Allow("bad_output"); allow {
			slog.Error("core returned an empty output, dropped", "core", l.slots[from].core.Name(), "suppressed", suppressed)
		}
		return false
	}
	l.seq[kind]++
	h.Service = ServiceName
	h.Seq = l.seq[kind]
	h.PublishedUnixNs = l.clk.Now().UnixNano()
	h.PublishedMonoNs = l.clk.Mono()
	l.pub.Publish(kind, o)
	l.outputs.Add(1)
	return true
}

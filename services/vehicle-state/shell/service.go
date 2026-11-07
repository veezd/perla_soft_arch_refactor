package shell

import (
	"context"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/bridgeclient"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/grpcserve"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/sdnotify"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
)

// noFramesAfter: bez nowej ramki z can-bridge tak dlugo usluga jest DEGRADED.
const noFramesAfter = 2 * time.Second

// Powody DEGRADED sa stale, inaczej kazda zmiana tekstu wymuszalaby natychmiastowa wysylke
// do health-monitor.
const (
	reasonBridgeDown = "can-bridge disconnected"
	reasonNoFrames   = "no CAN frames in the last 2 s"
)

// Reporter to czesc status.Reporter, z ktorej korzysta powloka (w testach mozna podstawic
// obserwowalny SetState).
type Reporter interface {
	SetState(state healthGrpc.HealthState, reason string)
	Counter(name string) *status.Counter
	Gauge(name string) *status.Gauge
}

// Options to zaleznosci Service.
type Options struct {
	Clock    clock.Clock // domyslnie clock.Real()
	Reporter Reporter    // wymagany
	// BridgeDial i HealthDial dopisywane do opcji polaczen (np. WithContextDialer w testach).
	BridgeDial, HealthDial []grpc.DialOption
	// TickInterval nadpisuje okres ticka rdzeni (testy), 0 = 25 ms.
	TickInterval time.Duration
}

// Service skleja wejscia, petle i serwer gRPC.
type Service struct {
	cfg    *Config
	inputs *inputs
	loop   *Loop
	server *Server
	broker interface{ Dropped() uint64 }
	clk    clock.Clock
	rep    Reporter
	opts   Options

	req *canGrpc.SubscribeRequest

	// rdzenie z rola core.StatusSource: ich stan jest brany pod uwage w evaluate
	statusSources []core.StatusSource

	bridgeUp         atomic.Bool
	lastFrameArrival atomic.Int64 // Mono() odbioru ostatniej ramki z can-bridge, 0 = brak
	framesIn         *status.Counter
	healthIn         *status.Counter
	droppedEvents    *status.Counter
	lastDroppedSeen  uint64
}

// New rozwiazuje nazwy ramek rdzeni na ID i sklada usluge. Nieznana nazwa to blad
// konfiguracji (ErrConfig, kod wyjscia 2).
func New(cfg *Config, cores []core.Core, env *Env, opts Options) (*Service, error) {
	if opts.Clock == nil {
		opts.Clock = clock.Real()
	}
	in, err := resolveInputs(cores, cfg.FaultSuffixes)
	if err != nil {
		return nil, err
	}
	rep := opts.Reporter
	broker := NewBroker()
	frames := newDropQueue[*canGrpc.Frame](frameBuffer, rep.Counter("dropped_frames"))

	s := &Service{
		cfg:           cfg,
		inputs:        in,
		loop:          newLoop(cores, in, env, opts.Clock, broker, frames, rep),
		server:        NewServer(broker, rep.Gauge("subscribers")),
		broker:        broker,
		clk:           opts.Clock,
		rep:           rep,
		opts:          opts,
		framesIn:      rep.Counter("frames_in"),
		healthIn:      rep.Counter("health_in"),
		droppedEvents: rep.Counter("dropped_events"),
	}
	for _, c := range cores {
		if ss, ok := c.(core.StatusSource); ok {
			s.statusSources = append(s.statusSources, ss)
		}
	}
	if opts.TickInterval > 0 {
		s.loop.tickEvery = opts.TickInterval
	}
	s.loop.afterTick = func() {
		s.evaluate()
		s.countDropped()
	}

	// Pusta lista ID w add oznacza WSZYSTKIE ramki, wiec bez zadnego ID (zero rdzeni i pusta
	// flaga sufiksow) wysylamy remove: subskrypcja niczego nie dostarcza.
	if len(in.ids) == 0 {
		s.req = &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Remove{Remove: &canGrpc.FrameIds{}}}
	} else {
		s.req = &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Add{Add: &canGrpc.Subscription{Ids: in.ids}}}
	}
	return s, nil
}

// SubscribedIDs zwraca ID subskrybowane u can-bridge (posortowane), glownie do testow i logow.
func (s *Service) SubscribedIDs() []uint32 { return s.inputs.ids }

// handleFrame to handler bridgeclient: odpowiedz bez ramki jest pomijana, reszta trafia do
// kolejki petli (gubi najstarsza, gdy petla nie nadaza).
func (s *Service) handleFrame(resp *canGrpc.SubscribeResponse) {
	f := resp.GetFrame()
	if f == nil {
		return
	}
	s.framesIn.Add(1)
	s.lastFrameArrival.Store(s.clk.Mono())
	s.loop.frames.push(f)
}

// evaluate ustawia stan uslugi: OK, gdy can-bridge jest polaczony, ramki plyna i zaden rdzen
// z rola core.StatusSource nie zglasza uwag. Inaczej stan to NAJGORSZY z: DEGRADED (bridge,
// brak ramek, rdzen) i FAILED (rdzen), a powod laczy powody wszystkich niezdrowych zrodel.
// Wolane z ticka petli i z hookow bridgeclient (SetState nie blokuje, wiec jest bezpieczne
// z wielu goroutyn; Status rdzeni musi byc takie samo, patrz core.StatusSource).
func (s *Service) evaluate() {
	worst := healthGrpc.HealthState_HEALTH_STATE_OK
	var reasons []string
	if !s.bridgeUp.Load() {
		worst = healthGrpc.HealthState_HEALTH_STATE_DEGRADED
		reasons = append(reasons, reasonBridgeDown)
	} else if len(s.inputs.ids) > 0 {
		last := s.lastFrameArrival.Load()
		if last == 0 || time.Duration(s.clk.Mono()-last) > noFramesAfter {
			worst = healthGrpc.HealthState_HEALTH_STATE_DEGRADED
			reasons = append(reasons, reasonNoFrames)
		}
	}
	for _, ss := range s.statusSources {
		state, reason := ss.Status()
		if state == healthGrpc.HealthState_HEALTH_STATE_OK {
			continue
		}
		if severity(state) > severity(worst) {
			worst = state
		}
		if reason != "" {
			reasons = append(reasons, reason)
		}
	}
	if worst == healthGrpc.HealthState_HEALTH_STATE_OK {
		s.rep.SetState(worst, "")
	} else {
		s.rep.SetState(worst, strings.Join(reasons, "; "))
	}
}

// severity porzadkuje stany zdrowia dla evaluate: OK < DEGRADED < FAILED. Stan spoza tej
// trojki (rdzen nie powinien go zwracac) liczy sie jak DEGRADED.
func severity(s healthGrpc.HealthState) int {
	switch s {
	case healthGrpc.HealthState_HEALTH_STATE_OK:
		return 0
	case healthGrpc.HealthState_HEALTH_STATE_FAILED:
		return 2
	default:
		return 1
	}
}

// countDropped dolicza zdarzenia zgubione przez bufory subskrybentow do licznika dropped_events.
// Wolane tylko z ticka petli (lastDroppedSeen nie jest chronione).
func (s *Service) countDropped() {
	if d := s.broker.Dropped(); d != s.lastDroppedSeen {
		s.droppedEvents.Add(d - s.lastDroppedSeen)
		s.lastDroppedSeen = d
	}
}

// Run uruchamia usluge na lis i blokuje do anulowania ctx (albo bledu wejscia/serwera).
// Po anulowaniu petla wola Shutdown rdzeni przed powrotem. Zwraca nil przy czystym zamknieciu.
func (s *Service) Run(ctx context.Context, lis net.Listener) error {
	// Usluga nie czeka na zadne inne: bridge i health-monitor dolaczaja, kiedy wstana.
	s.evaluate() // DEGRADED do czasu polaczenia z can-bridge i pierwszych ramek
	sdnotify.Ready()

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		return grpcserve.Serve(ctx, lis, func(srv *grpc.Server) { stateGrpc.RegisterVehicleStateServiceServer(srv, s.server) })
	})
	g.Go(func() error {
		return bridgeclient.Run(ctx, s.cfg.BridgeAddr, s.req, s.handleFrame, bridgeclient.Options{
			OnConnect:    func() { s.bridgeUp.Store(true); s.evaluate() },
			OnDisconnect: func() { s.bridgeUp.Store(false); s.evaluate() },
			DialOptions:  s.opts.BridgeDial,
		})
	})
	g.Go(func() error {
		return watchHealth(ctx, s.cfg.HealthAddr, func(h *healthGrpc.SystemHealth) {
			s.healthIn.Add(1)
			s.loop.health.push(h)
		}, s.opts.HealthDial...)
	})
	g.Go(func() error {
		s.loop.Run(ctx)
		return nil
	})
	g.Go(func() error {
		sdnotify.Watchdog(ctx, s.loop.hb.Alive)
		return nil
	})
	g.Go(func() error {
		<-ctx.Done()
		sdnotify.Stopping()
		slog.Info("shutting down")
		return nil
	})

	slog.Info("vehicle-state started", "addr", lis.Addr().String(), "bridge_addr", s.cfg.BridgeAddr,
		"health_addr", s.cfg.HealthAddr, "subscribed_ids", len(s.inputs.ids), "cores", len(s.loop.slots))
	return g.Wait()
}

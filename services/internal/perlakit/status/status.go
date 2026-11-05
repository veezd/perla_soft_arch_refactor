// Package status to reporter zdrowia uslugi: strumieniuje health.v1.ServiceHealth do
// health-monitor (HealthService.Report) co Interval oraz przy zmianie stanu i laczy sie
// ponownie bez konca. SetState, Counter i Gauge nigdy nie blokuja i nigdy nie zawodza,
// wiec niedostepny health-monitor nie wplywa na usluge (ADR 0007).
package status

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"

	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// BuildVersion wstrzykuje scripts/build.sh (git describe --always --dirty) przez
// -ldflags -X .../perlakit/status.BuildVersion=...; New uzywa go, gdy version jest pusta.
var BuildVersion = "dev"

const (
	// DefaultAddr to adres health-monitor z docs/architecture.md.
	DefaultAddr = "localhost:50053"

	defaultInterval = time.Second
	minBackoff      = 500 * time.Millisecond
	maxBackoff      = 10 * time.Second
	// Strumien dzialajacy co najmniej tak dlugo uznajemy za zdrowy i zerujemy backoff.
	healthyStream = 30 * time.Second
)

// Options to ustawienia reportera, zera oznaczaja wartosci domyslne.
type Options struct {
	Addr     string        // health-monitor, domyslnie DefaultAddr
	Interval time.Duration // odstep miedzy wiadomosciami, domyslnie 1 s
	Clock    clock.Clock   // domyslnie clock.Real()
	// DialOptions dopisywane do opcji polaczenia (np. WithContextDialer w testach).
	DialOptions []grpc.DialOption
}

// Counter to licznik uint64 bezpieczny dla wielu goroutyn.
type Counter struct{ v atomic.Uint64 }

func (c *Counter) Add(n uint64) { c.v.Add(n) }
func (c *Counter) Load() uint64 { return c.v.Load() }

// Gauge to wartosc float64 bezpieczna dla wielu goroutyn.
type Gauge struct{ bits atomic.Uint64 }

func (g *Gauge) Set(v float64) { g.bits.Store(math.Float64bits(v)) }
func (g *Gauge) Load() float64 { return math.Float64frombits(g.bits.Load()) }

// Reporter wysyla stan uslugi do health-monitor.
type Reporter struct {
	service, version string
	addr             string
	interval         time.Duration
	clk              clock.Clock
	dial             []grpc.DialOption
	startMono        int64

	mu       sync.Mutex // chroni pola ponizej, trzymany tylko na krotko
	state    healthGrpc.HealthState
	reason   string
	counters map[string]*Counter
	gauges   map[string]*Gauge
	stopCtx  context.Context

	seq  atomic.Uint64
	kick chan struct{} // zmiana stanu, pojemnosc 1: wystarczy jedno wybudzenie

	started  atomic.Bool
	runDone  chan struct{}
	stopOnce sync.Once
	stopCh   chan struct{}
}

// New tworzy reporter w stanie STARTING. Pusta version oznacza BuildVersion.
func New(service, version string, opts Options) *Reporter {
	if version == "" {
		version = BuildVersion
	}
	if opts.Addr == "" {
		opts.Addr = DefaultAddr
	}
	if opts.Interval <= 0 {
		opts.Interval = defaultInterval
	}
	if opts.Clock == nil {
		opts.Clock = clock.Real()
	}
	return &Reporter{
		service:   service,
		version:   version,
		addr:      opts.Addr,
		interval:  opts.Interval,
		clk:       opts.Clock,
		dial:      opts.DialOptions,
		startMono: opts.Clock.Mono(),
		state:     healthGrpc.HealthState_HEALTH_STATE_STARTING,
		counters:  make(map[string]*Counter),
		gauges:    make(map[string]*Gauge),
		kick:      make(chan struct{}, 1),
		runDone:   make(chan struct{}),
		stopCh:    make(chan struct{}),
	}
}

// SetState ustawia stan i powod; zmiana jest wysylana od razu, bez czekania na tick.
func (r *Reporter) SetState(s healthGrpc.HealthState, reason string) {
	r.mu.Lock()
	changed := r.state != s || r.reason != reason
	r.state, r.reason = s, reason
	r.mu.Unlock()
	if changed {
		select {
		case r.kick <- struct{}{}:
		default: // wybudzenie juz czeka, a wiadomosc zawsze niesie najnowszy stan
		}
	}
}

// Counter zwraca licznik o danej nazwie (tworzy go przy pierwszym uzyciu).
func (r *Reporter) Counter(name string) *Counter {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.counters[name]
	if !ok {
		c = new(Counter)
		r.counters[name] = c
	}
	return c
}

// Gauge zwraca wskaznik o danej nazwie (tworzy go przy pierwszym uzyciu).
func (r *Reporter) Gauge(name string) *Gauge {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.gauges[name]
	if !ok {
		g = new(Gauge)
		r.gauges[name] = g
	}
	return g
}

// message sklada kolejna wiadomosc z biezacego stanu, licznikow i wskaznikow.
func (r *Reporter) message() *healthGrpc.ServiceHealth {
	r.mu.Lock()
	state, reason := r.state, r.reason
	counters := make(map[string]uint64, len(r.counters))
	for k, c := range r.counters {
		counters[k] = c.Load()
	}
	gauges := make(map[string]float64, len(r.gauges))
	for k, g := range r.gauges {
		gauges[k] = g.Load()
	}
	r.mu.Unlock()

	mono := r.clk.Mono()
	return &healthGrpc.ServiceHealth{
		Header: &commonGrpc.Header{
			Service:         r.service,
			Seq:             r.seq.Add(1),
			PublishedUnixNs: r.clk.Now().UnixNano(),
			PublishedMonoNs: mono,
		},
		Service:  r.service,
		Version:  r.version,
		State:    state,
		Reason:   reason,
		UptimeS:  uint32(max(mono-r.startMono, 0) / int64(time.Second)),
		Counters: counters,
		Gauges:   gauges,
	}
}

// Run utrzymuje strumien Report az do anulowania ctx albo Stop. Po zerwaniu laczy sie
// ponownie z backoffem 0,5 s -> 10 s (x2), zerowanym po strumieniu zdrowym przez 30 s.
// Ostrzezenia sa rzadkie, zeby dluga niedostepnosc health-monitor nie zalala journala.
func (r *Reporter) Run(ctx context.Context) {
	if !r.started.CompareAndSwap(false, true) {
		return
	}
	defer close(r.runDone)

	conn, err := grpc.NewClient(r.addr, append([]grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}, r.dial...)...)
	if err != nil {
		// Zly adres to blad konfiguracji, ale usluga nie ma przez to przestac dzialac.
		slog.Error("health reporter disabled", "addr", r.addr, "err", err)
		return
	}
	defer conn.Close()
	client := healthGrpc.NewHealthServiceClient(conn)

	backoff := minBackoff
	failures := 0
	for {
		started := time.Now()
		stopped, err := r.stream(ctx, client)
		if stopped || ctx.Err() != nil {
			return
		}
		streamDur := time.Since(started)
		if streamDur >= healthyStream {
			backoff, failures = minBackoff, 0
		}
		failures++
		if failures == 1 || failures%30 == 0 {
			slog.Warn("health-monitor stream ended, reconnecting", "addr", r.addr, "err", err, "attempt", failures, "retry_in", backoff)
		} else {
			slog.Debug("health-monitor still unavailable", "err", err, "attempt", failures)
		}

		select {
		case <-ctx.Done():
			return
		case <-r.stopCh:
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// stream prowadzi jeden strumien Report. stopped=true, gdy zakonczyl go Stop.
func (r *Reporter) stream(ctx context.Context, client healthGrpc.HealthServiceClient) (stopped bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	s, err := client.Report(ctx)
	if err != nil {
		return false, err
	}
	// closeErr zamienia blad Send (zawsze io.EOF po zakonczeniu strumienia) w prawdziwy status.
	failed := func(sendErr error) error {
		if _, err := s.CloseAndRecv(); err != nil {
			return err
		}
		return fmt.Errorf("send: %w", sendErr)
	}

	if err := s.Send(r.message()); err != nil {
		return false, failed(err)
	}
	slog.Info("reporting to health-monitor", "addr", r.addr)

	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-r.stopCh:
			r.finish(ctx, s)
			return true, nil
		case <-ticker.C:
		case <-r.kick:
		}
		if err := s.Send(r.message()); err != nil {
			return false, failed(err)
		}
	}
}

// finish wysyla ostatnia wiadomosc (stan STOPPING ustawil Stop) i zamyka strumien,
// czekajac na potwierdzenie serwera nie dluzej niz pozwala ctx z Stop.
func (r *Reporter) finish(ctx context.Context, s grpc.ClientStreamingClient[healthGrpc.ServiceHealth, healthGrpc.ReportAck]) {
	r.mu.Lock()
	stopCtx := r.stopCtx
	r.mu.Unlock()

	if err := s.Send(r.message()); err != nil {
		return
	}
	done := make(chan struct{})
	go func() { s.CloseAndRecv(); close(done) }()
	select {
	case <-done:
	case <-stopCtx.Done():
	case <-ctx.Done():
	}
}

// Stop wysyla stan STOPPING, zamyka strumien i czeka na zakonczenie Run (lub ctx).
// Bez uruchomionego Run wraca od razu. Wolno wolac wielokrotnie.
func (r *Reporter) Stop(ctx context.Context) {
	r.mu.Lock()
	r.state, r.reason = healthGrpc.HealthState_HEALTH_STATE_STOPPING, ""
	if r.stopCtx == nil {
		r.stopCtx = ctx
	}
	r.mu.Unlock()
	r.stopOnce.Do(func() { close(r.stopCh) })

	if !r.started.Load() {
		return
	}
	select {
	case <-r.runDone:
	case <-ctx.Done():
	}
}

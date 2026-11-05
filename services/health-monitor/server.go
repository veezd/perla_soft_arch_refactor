package main

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/grpcserve"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"google.golang.org/grpc"
	grpcStatus "google.golang.org/grpc/status"

	"google.golang.org/grpc/codes"
)

// selfName to nazwa health-monitor w SystemHealth.services i w naglowku.
const selfName = "health-monitor"

// Monitor to powloka wokol czystego rdzenia (rules.go): przyjmuje raporty uslug przez
// HealthService.Report, trzyma ostatni raport i stan strumienia kazdej uslugi oraz ostatnia
// probke systemu, a wynik Evaluate rozsyla przez Watch (Broker z jednym kluczem w cache).
type Monitor struct {
	healthGrpc.UnimplementedHealthServiceServer

	cfg       Config
	clk       clock.Clock
	startMono int64
	broker    *grpcserve.Broker[struct{}, *healthGrpc.SystemHealth]

	// Evaluations to licznik ocen, raportowany jako licznik health-monitor.
	Evaluations status.Counter

	mu         sync.Mutex // chroni pola ponizej, trzymany tez podczas Publish (nie blokuje)
	svcs       map[string]*svcRec
	sample     *Sample
	nextStream uint64
	seq        uint64
}

// svcRec to obserwacja uslugi plus numer strumienia, ktory ja ostatnio zasilil. Nowy strumien
// tej samej uslugi (reconnect) przejmuje wlasnosc, wiec zamkniecie starego nie ruszy stanu.
type svcRec struct {
	obs   ServiceObs
	owner uint64
}

// NewMonitor tworzy Monitor. Jeszcze nic nie publikuje: pierwszy Evaluate robi petla w main.
func NewMonitor(cfg Config, clk clock.Clock) *Monitor {
	return &Monitor{
		cfg:       cfg,
		clk:       clk,
		startMono: clk.Mono(),
		broker:    grpcserve.NewBroker[struct{}, *healthGrpc.SystemHealth](grpcserve.BrokerOptions[struct{}]{}),
		svcs:      make(map[string]*svcRec),
	}
}

// SetSample zapamietuje najnowsza probke metryk systemowych dla kolejnych Evaluate.
func (m *Monitor) SetSample(s *Sample) {
	m.mu.Lock()
	m.sample = s
	m.mu.Unlock()
}

// Evaluate ocenia system na teraz, publikuje wynik do Watch i go zwraca.
func (m *Monitor) Evaluate() *healthGrpc.SystemHealth {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.evaluateLocked()
}

func (m *Monitor) evaluateLocked() *healthGrpc.SystemHealth {
	services := make(map[string]ServiceObs, len(m.svcs))
	for name, rec := range m.svcs {
		services[name] = rec.obs
	}
	now := m.clk.Mono()
	sh := Evaluate(m.cfg, Input{Services: services, Sample: m.sample, NowMono: now, StartMono: m.startMono})
	m.seq++
	sh.Header = &commonGrpc.Header{
		Service:         selfName,
		Seq:             m.seq,
		PublishedUnixNs: m.clk.Now().UnixNano(),
		PublishedMonoNs: now,
	}
	m.Evaluations.Add(1)
	m.broker.Publish(struct{}{}, sh)
	return sh
}

// ReportSelf wprowadza raport health-monitor o samym sobie wprost do rdzenia, bez RPC.
func (m *Monitor) ReportSelf(h *healthGrpc.ServiceHealth) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ingestLocked(0, h)
}

// Report obsluguje strumien raportow jednej uslugi (ADR 0007). Koniec strumienia, z EOF albo
// bledem, oznacza usluge jako OFFLINE od razu; cisza dluzsza niz HeartbeatTimeout wykrywa Evaluate.
func (m *Monitor) Report(stream grpc.ClientStreamingServer[healthGrpc.ServiceHealth, healthGrpc.ReportAck]) error {
	m.mu.Lock()
	m.nextStream++
	id := m.nextStream
	m.mu.Unlock()
	defer m.streamEnded(id)

	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return stream.SendAndClose(&healthGrpc.ReportAck{})
		}
		if err != nil {
			return err
		}
		if msg.GetService() == "" {
			return grpcStatus.Error(codes.InvalidArgument, "ServiceHealth.service is empty")
		}
		m.mu.Lock()
		m.ingestLocked(id, msg)
		m.mu.Unlock()
	}
}

// ingestLocked zapisuje raport. Zmiana stanu, powodu albo (ponowne) pojawienie sie uslugi
// wywoluje natychmiastowa ocene, zwykle raporty czekaja na tick petli glownej.
func (m *Monitor) ingestLocked(stream uint64, msg *healthGrpc.ServiceHealth) {
	rec := m.svcs[msg.GetService()]
	if rec == nil {
		rec = &svcRec{}
		m.svcs[msg.GetService()] = rec
	}
	prev := rec.obs.Report
	changed := prev == nil || !rec.obs.StreamOpen ||
		prev.GetState() != msg.GetState() || prev.GetReason() != msg.GetReason()

	now := m.clk.Mono()
	rec.obs.Report = msg
	rec.obs.LastSeenMono = now
	if msg.GetState() == healthGrpc.HealthState_HEALTH_STATE_OK {
		rec.obs.LastOKMono = now
	}
	rec.obs.StreamOpen = true
	rec.owner = stream

	if changed {
		m.evaluateLocked()
	}
}

// streamEnded oznacza uslugi, ktorych wlascicielem byl strumien id, jako bez strumienia.
func (m *Monitor) streamEnded(id uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var changed bool
	for _, rec := range m.svcs {
		if rec.owner == id && rec.obs.StreamOpen {
			rec.obs.StreamOpen = false
			rec.owner = 0
			changed = true
		}
	}
	if changed {
		m.evaluateLocked()
	}
}

// Watch wysyla najnowszy SystemHealth zaraz po polaczeniu (z cache brokera), potem kazda
// kolejna ocene (zmiany od razu, poza tym co tick). Wolny klient dostaje tylko najnowsza.
func (m *Monitor) Watch(_ *healthGrpc.WatchRequest, stream grpc.ServerStreamingServer[healthGrpc.SystemHealth]) error {
	ch, cancel := m.broker.Subscribe(nil)
	defer cancel()
	return watchLoop(stream.Context(), ch, stream.Send)
}

func watchLoop(ctx context.Context, ch <-chan *healthGrpc.SystemHealth, send func(*healthGrpc.SystemHealth) error) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case sh, ok := <-ch:
			if !ok {
				return nil
			}
			if err := send(sh); err != nil {
				return err
			}
		}
	}
}

package shell

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	batteryGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/battery/v1"
	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	faultsGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/faults/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// --- rdzenie-atrapy: kazdy implementuje tylko swoja role, bo powloka wykrywa role asercja typu ---

// frameCore: FrameCore + Shutdown. onFrame nil = brak wyjsc.
type frameCore struct {
	name     string
	frames   []string
	onFrame  func(f *canGrpc.Frame, now int64) []core.Output
	shutdown func()
}

func (c *frameCore) Name() string     { return c.name }
func (c *frameCore) Frames() []string { return c.frames }
func (c *frameCore) OnFrame(f *canGrpc.Frame, now int64) []core.Output {
	if c.onFrame == nil {
		return nil
	}
	return c.onFrame(f, now)
}
func (c *frameCore) Shutdown() {
	if c.shutdown != nil {
		c.shutdown()
	}
}

// faultFrameCore dostaje dodatkowo ramki usterek.
type faultFrameCore struct{ frameCore }

func (c *faultFrameCore) WantsFaultFrames() {}

type tickCore struct {
	name   string
	onTick func(now int64) []core.Output
}

func (c *tickCore) Name() string                   { return c.name }
func (c *tickCore) OnTick(now int64) []core.Output { return c.onTick(now) }

type healthCore struct {
	name     string
	onHealth func(h *healthGrpc.SystemHealth, now int64) []core.Output
}

func (c *healthCore) Name() string { return c.name }
func (c *healthCore) OnHealth(h *healthGrpc.SystemHealth, now int64) []core.Output {
	return c.onHealth(h, now)
}

// speedConsumer konsumuje Speed.
type speedConsumer struct {
	name    string
	onSpeed func(s *vehicleGrpc.Speed, now int64) []core.Output
}

func (c *speedConsumer) Name() string { return c.name }
func (c *speedConsumer) OnSpeed(s *vehicleGrpc.Speed, now int64) []core.Output {
	return c.onSpeed(s, now)
}

// odometerConsumer konsumuje Odometer.
type odometerConsumer struct {
	name       string
	onOdometer func(o *vehicleGrpc.Odometer, now int64) []core.Output
}

func (c *odometerConsumer) Name() string { return c.name }
func (c *odometerConsumer) OnOdometer(o *vehicleGrpc.Odometer, now int64) []core.Output {
	return c.onOdometer(o, now)
}

// --- budowniczowie wyjsc ---

func speedOut(kmh float64, srcMono int64) core.Output {
	return &stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_Speed{Speed: &vehicleGrpc.Speed{
		Header: &commonGrpc.Header{SourceMonoNs: srcMono}, SpeedKmh: kmh, Valid: true}}}
}

func odometerOut(km float64) core.Output {
	return &stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_Odometer{Odometer: &vehicleGrpc.Odometer{TotalKm: km, Valid: true}}}
}

func batteryOut(v float64) core.Output {
	return &stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_Battery{Battery: &batteryGrpc.BatteryPack{VoltageV: v}}}
}

func energyOut(kw float64) core.Output {
	return &stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_Energy{Energy: &batteryGrpc.EnergyWindow{AvgPowerKw: kw}}}
}

func faultEventOut() core.Output {
	return &stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_FaultEvent{FaultEvent: &faultsGrpc.FaultEvent{
		Type: faultsGrpc.FaultEventType_FAULT_EVENT_TYPE_RAISED}}}
}

// canFrame buduje ramke z jednym sygnalem "x" o wartosci v.
func canFrame(id uint32, mono int64, v float64) *canGrpc.Frame {
	return &canGrpc.Frame{Id: id, ReceivedMonoNs: mono, Signals: []*canGrpc.Signal{{Name: "x", Value: v}}}
}

// --- reporter z podgladem stanu ---

// recReporter to status.Reporter (nieuruchomiony: liczniki dzialaja bez Run) z zapisem SetState.
type recReporter struct {
	*status.Reporter

	mu      sync.Mutex
	state   healthGrpc.HealthState
	reason  string
	history []healthGrpc.HealthState
}

func newRecReporter() *recReporter {
	return &recReporter{Reporter: status.New("vehicle-state", "test", status.Options{})}
}

func (r *recReporter) SetState(s healthGrpc.HealthState, reason string) {
	r.mu.Lock()
	if len(r.history) == 0 || r.history[len(r.history)-1] != s || r.reason != reason {
		r.history = append(r.history, s)
	}
	r.state, r.reason = s, reason
	r.mu.Unlock()
	r.Reporter.SetState(s, reason)
}

func (r *recReporter) current() (healthGrpc.HealthState, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state, r.reason
}

// --- fake can-bridge na bufconn ---

type fakeBridge struct {
	canGrpc.UnimplementedCanBridgeServiceServer

	lis *bufconn.Listener
	srv *grpc.Server

	mu   sync.Mutex
	reqs []*canGrpc.SubscribeRequest // pierwsze zadanie z kazdego polaczenia

	out   chan *canGrpc.SubscribeResponse
	dropc chan struct{}
}

func newFakeBridge(t *testing.T) *fakeBridge {
	t.Helper()
	f := &fakeBridge{
		lis:   bufconn.Listen(1 << 20),
		srv:   grpc.NewServer(),
		out:   make(chan *canGrpc.SubscribeResponse, 64),
		dropc: make(chan struct{}, 1),
	}
	canGrpc.RegisterCanBridgeServiceServer(f.srv, f)
	go f.srv.Serve(f.lis)
	t.Cleanup(f.srv.Stop)
	return f
}

func (f *fakeBridge) Subscribe(s grpc.BidiStreamingServer[canGrpc.SubscribeRequest, canGrpc.SubscribeResponse]) error {
	req, err := s.Recv()
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	for {
		select {
		case <-s.Context().Done():
			return nil
		case r := <-f.out:
			if err := s.Send(r); err != nil {
				return err
			}
		case <-f.dropc:
			return grpcstatus.Error(codes.Unavailable, "bridge dropped the stream")
		}
	}
}

func (f *fakeBridge) requests() []*canGrpc.SubscribeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*canGrpc.SubscribeRequest(nil), f.reqs...)
}

func (f *fakeBridge) send(frames ...*canGrpc.Frame) {
	for _, fr := range frames {
		f.out <- &canGrpc.SubscribeResponse{Frame: fr, Source: canGrpc.FrameSource_FRAME_SOURCE_RECEIVED}
	}
}

// drop konczy biezacy strumien Subscribe bledem (jak padniety bridge).
func (f *fakeBridge) drop() { f.dropc <- struct{}{} }

func dialer(lis *bufconn.Listener) grpc.DialOption {
	return grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) })
}

// --- fake health-monitor ---

type fakeHealth struct {
	healthGrpc.UnimplementedHealthServiceServer

	lis *bufconn.Listener
	srv *grpc.Server

	mu      sync.Mutex
	watches int
}

func newFakeHealth(t *testing.T) *fakeHealth {
	t.Helper()
	f := &fakeHealth{lis: bufconn.Listen(1 << 20), srv: grpc.NewServer()}
	healthGrpc.RegisterHealthServiceServer(f.srv, f)
	go f.srv.Serve(f.lis)
	t.Cleanup(f.srv.Stop)
	return f
}

// Watch wysyla jeden SystemHealth i konczy strumien bledem, zeby test sprawdzil tez ponowne laczenie.
func (f *fakeHealth) Watch(_ *healthGrpc.WatchRequest, s grpc.ServerStreamingServer[healthGrpc.SystemHealth]) error {
	f.mu.Lock()
	f.watches++
	n := f.watches
	f.mu.Unlock()
	if err := s.Send(&healthGrpc.SystemHealth{Overall: healthGrpc.HealthState_HEALTH_STATE_OK, CpuTempC: float64(n)}); err != nil {
		return err
	}
	return grpcstatus.Error(codes.Unavailable, "health-monitor restarting")
}

// --- uprzezh testowa: usluga + fake bridge + klient gRPC ---

type harness struct {
	t      *testing.T
	bridge *fakeBridge
	health *fakeHealth
	clk    *clock.Manual
	rep    *recReporter
	svc    *Service
	client stateGrpc.VehicleStateServiceClient

	cancel context.CancelFunc
	done   chan error
}

var testWall = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

const testMono = int64(50_000_000_000_000)

// startService uruchamia Service z podanymi rdzeniami na bufconn z recznym zegarem.
// cfg.FaultSuffixes pusty = tylko ramki rdzeni.
func startService(t *testing.T, cfg Config, cores ...core.Core) *harness {
	t.Helper()
	h := &harness{t: t, bridge: newFakeBridge(t), health: newFakeHealth(t), clk: &clock.Manual{}, rep: newRecReporter()}
	h.clk.Set(testWall, testMono)
	cfg.BridgeAddr, cfg.HealthAddr = "passthrough:///bridge", "passthrough:///health"

	svc, err := New(&cfg, cores, NewEnv(&cfg), Options{
		Clock:      h.clk,
		Reporter:   h.rep,
		BridgeDial: []grpc.DialOption{dialer(h.bridge.lis)},
		HealthDial: []grpc.DialOption{dialer(h.health.lis)},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.svc = svc

	lis := bufconn.Listen(1 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan error, 1)
	go func() { h.done <- svc.Run(ctx, lis) }()

	conn, err := grpc.NewClient("passthrough:///state",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	h.client = stateGrpc.NewVehicleStateServiceClient(conn)
	t.Cleanup(func() {
		conn.Close()
		h.stop()
	})
	return h
}

// stop anuluje usluge i czeka na jej zakonczenie (wolno wolac wielokrotnie).
func (h *harness) stop() {
	h.cancel()
	select {
	case err := <-h.done:
		h.done <- err // kolejne wywolania tez dostana wynik
		if err != nil {
			h.t.Errorf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		h.t.Fatal("service did not stop within 10 s")
	}
}

// subscription czyta strumien Subscribe w tle, wiadomosci trafiaja do ch.
type subscription struct {
	t      *testing.T
	ch     chan *stateGrpc.StateUpdate
	err    chan error
	cancel context.CancelFunc
}

func (h *harness) subscribe(kinds ...stateGrpc.Kind) *subscription {
	h.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := &subscription{t: h.t, ch: make(chan *stateGrpc.StateUpdate, 1024), err: make(chan error, 1), cancel: cancel}
	h.t.Cleanup(cancel)
	stream, err := h.client.Subscribe(ctx, &stateGrpc.SubscribeRequest{Kinds: kinds})
	if err != nil {
		h.t.Fatalf("Subscribe: %v", err)
	}
	go func() {
		for {
			u, err := stream.Recv()
			if err != nil {
				s.err <- err
				return
			}
			s.ch <- u
		}
	}()
	return s
}

func (s *subscription) next() *stateGrpc.StateUpdate {
	s.t.Helper()
	select {
	case u := <-s.ch:
		return u
	case err := <-s.err:
		s.t.Fatalf("stream ended while waiting for a message: %v", err)
	case <-time.After(5 * time.Second):
		s.t.Fatal("timed out waiting for a message")
	}
	return nil
}

func (s *subscription) expectNone(d time.Duration) {
	s.t.Helper()
	select {
	case u := <-s.ch:
		s.t.Fatalf("unexpected message: %v", u)
	case <-time.After(d):
	}
}

// waitFor odpytuje cond co 5 ms az do d.
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitSubscribers czeka, az serwer zarejestruje n strumieni (gauge subscribers).
func (h *harness) waitSubscribers(n int) {
	h.t.Helper()
	waitFor(h.t, 5*time.Second, "subscribers gauge", func() bool { return h.rep.Gauge("subscribers").Load() == float64(n) })
}

func (h *harness) waitOutputs(n uint64) {
	h.t.Helper()
	waitFor(h.t, 5*time.Second, "outputs counter", func() bool { return h.rep.Counter("outputs").Load() >= n })
}

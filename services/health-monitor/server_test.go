package main

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/grpcserve"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type testEnv struct {
	m      *Monitor
	clk    *clock.Manual
	client healthGrpc.HealthServiceClient
}

// newEnv uruchamia Monitor na bufconn z recznym zegarem.
func newEnv(t *testing.T) *testEnv {
	t.Helper()
	clk := &clock.Manual{}
	clk.Set(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), 50_000*sec)
	m := NewMonitor(testConfig(), clk)
	m.SetSample(healthySample())

	lis := bufconn.Listen(1 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		grpcserve.Serve(ctx, lis, func(s *grpc.Server) { healthGrpc.RegisterHealthServiceServer(s, m) })
	}()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	// LIFO: najpierw polaczenie, potem serwer (bez czekania na 3 s twardego Stop)
	t.Cleanup(func() { cancel(); <-done })
	t.Cleanup(func() { conn.Close() })
	return &testEnv{m: m, clk: clk, client: healthGrpc.NewHealthServiceClient(conn)}
}

// report otwiera strumien Report dla uslugi i wysyla pierwsza wiadomosc.
type reportStream struct {
	grpc.ClientStreamingClient[healthGrpc.ServiceHealth, healthGrpc.ReportAck]
	cancel context.CancelFunc
}

func (e *testEnv) open(t *testing.T, service string, state healthGrpc.HealthState) *reportStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s, err := e.client.Report(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rs := &reportStream{ClientStreamingClient: s, cancel: cancel}
	rs.send(t, service, state)
	return rs
}

func (rs *reportStream) send(t *testing.T, service string, state healthGrpc.HealthState) {
	t.Helper()
	if err := rs.Send(&healthGrpc.ServiceHealth{Service: service, State: state}); err != nil {
		t.Fatalf("send: %v", err)
	}
}

// stateOf ocenia system "teraz" i zwraca stan uslugi (zegar sie nie rusza).
func (e *testEnv) stateOf(service string) healthGrpc.HealthState {
	return summary(e.m.Evaluate(), service).GetState()
}

// waitState czeka, az serwer przetworzy asynchroniczne zdarzenie strumienia.
func (e *testEnv) waitState(t *testing.T, service string, want healthGrpc.HealthState) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := e.stateOf(service)
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: state = %v, want %v", service, got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// #1 usluga raportuje OK co 1 s
func TestReportStreamingOKKeepsServiceOK(t *testing.T) {
	e := newEnv(t)
	rs := e.open(t, "data-logger", stOK)
	e.waitState(t, "data-logger", stOK)
	for range 5 {
		e.clk.Advance(time.Second)
		rs.send(t, "data-logger", stOK)
		time.Sleep(20 * time.Millisecond)
		e.waitState(t, "data-logger", stOK)
	}
}

// #2 strumien zamkniety => OFFLINE od razu (bez czekania na timeout)
func TestReportStreamClosedMeansOfflineImmediately(t *testing.T) {
	e := newEnv(t)
	rs := e.open(t, "data-logger", stOK)
	e.waitState(t, "data-logger", stOK)

	ack, err := rs.CloseAndRecv()
	if err != nil || ack == nil {
		t.Fatalf("CloseAndRecv = (%v, %v), want an ack", ack, err)
	}
	e.waitState(t, "data-logger", stOffline)
}

func TestReportStreamBrokenMeansOffline(t *testing.T) {
	e := newEnv(t)
	rs := e.open(t, "data-logger", stOK)
	e.waitState(t, "data-logger", stOK)
	rs.cancel() // klient znika bez zamkniecia strumienia (kill -9, zerwane polaczenie)
	e.waitState(t, "data-logger", stOffline)
}

// #3 strumien otwarty, ale cisza 3,1 s => OFFLINE
func TestReportSilentStreamMeansOfflineAfterTimeout(t *testing.T) {
	e := newEnv(t)
	e.open(t, "data-logger", stOK)
	e.waitState(t, "data-logger", stOK)

	e.clk.Advance(2900 * time.Millisecond)
	if got := e.stateOf("data-logger"); got != stOK {
		t.Fatalf("after 2.9 s of silence: %v, want OK", got)
	}
	e.clk.Advance(200 * time.Millisecond) // razem 3,1 s
	if got := e.stateOf("data-logger"); got != stOffline {
		t.Fatalf("after 3.1 s of silence: %v, want OFFLINE", got)
	}
}

func TestReportAfterSilenceBringsServiceBack(t *testing.T) {
	e := newEnv(t)
	rs := e.open(t, "data-logger", stOK)
	e.waitState(t, "data-logger", stOK)
	e.clk.Advance(5 * time.Second)
	if got := e.stateOf("data-logger"); got != stOffline {
		t.Fatalf("silent: %v, want OFFLINE", got)
	}
	rs.send(t, "data-logger", stOK)
	e.waitState(t, "data-logger", stOK)
}

// #4 STOPPING, potem zamkniecie => STOPPING, potem OFFLINE
func TestReportStoppingThenClosed(t *testing.T) {
	e := newEnv(t)
	rs := e.open(t, "data-logger", stOK)
	e.waitState(t, "data-logger", stOK)
	rs.send(t, "data-logger", stStopping)
	e.waitState(t, "data-logger", stStopping)
	if _, err := rs.CloseAndRecv(); err != nil {
		t.Fatal(err)
	}
	e.waitState(t, "data-logger", stOffline)
}

// #5 data-archiver: ostatni OK 13 h temu, okres 4 h => DEGRADED, regula 11
func TestPeriodicJobOverdueThroughTheServer(t *testing.T) {
	e := newEnv(t)
	rs := e.open(t, "data-archiver", stOK)
	e.waitState(t, "data-archiver", stOK)
	if _, err := rs.CloseAndRecv(); err != nil { // zadanie skonczylo przebieg
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)

	e.clk.Advance(11 * time.Hour)
	if got := e.stateOf("data-archiver"); got != stOK {
		t.Fatalf("11 h after the run: %v, want OK (idle)", got)
	}
	e.clk.Advance(2 * time.Hour) // 13 h
	sh := e.m.Evaluate()
	if got := summary(sh, "data-archiver"); got.GetState() != stDegraded || got.GetLastRunAgeS() != 13*3600 {
		t.Fatalf("13 h after the run: %v, want DEGRADED with last_run_age_s 46800", got)
	}
	var found bool
	for _, w := range sh.GetWarnings() {
		found = found || w.GetCode() == CodeJobOverdue
	}
	if !found {
		t.Fatalf("warnings %v, want rule 11 among them", warnings(sh))
	}
}

// Nowy strumien tej samej uslugi (reconnect) otwiera sie, zanim stary zostanie zauwazony jako
// zerwany: zamkniecie starego nie moze oznaczyc uslugi jako OFFLINE.
func TestOldStreamClosingDoesNotKillANewerOne(t *testing.T) {
	e := newEnv(t)
	old := e.open(t, "data-logger", stOK)
	e.waitState(t, "data-logger", stOK)
	fresh := e.open(t, "data-logger", stOK)
	time.Sleep(50 * time.Millisecond)

	if _, err := old.CloseAndRecv(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	e.waitState(t, "data-logger", stOK)

	if _, err := fresh.CloseAndRecv(); err != nil {
		t.Fatal(err)
	}
	e.waitState(t, "data-logger", stOffline)
}

func TestReportWithoutServiceNameIsRejected(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s, err := e.client.Report(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.Send(&healthGrpc.ServiceHealth{State: stOK})
	if _, err := s.CloseAndRecv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("err = %v, want InvalidArgument", err)
	}
}

func TestReportSelfAppearsInTheSummary(t *testing.T) {
	e := newEnv(t)
	e.m.ReportSelf(&healthGrpc.ServiceHealth{Service: selfName, State: stOK, Gauges: map[string]float64{"cpu_temp_c": 50}})
	if got := e.stateOf(selfName); got != stOK {
		t.Fatalf("health-monitor state = %v, want OK", got)
	}
	e.clk.Advance(5 * time.Second) // petla pomiarowa stanela
	if got := e.stateOf(selfName); got != stOffline {
		t.Fatalf("stalled health-monitor state = %v, want OFFLINE", got)
	}
}

// Watch od razu po polaczeniu dostaje ostatni SystemHealth z cache.
func TestWatchGetsCachedStateOnConnect(t *testing.T) {
	e := newEnv(t)
	published := e.m.Evaluate()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	w, err := e.client.Watch(ctx, &healthGrpc.WatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := w.Recv()
	if err != nil {
		t.Fatalf("first Recv: %v", err)
	}
	if first.GetHeader().GetService() != selfName || first.GetHeader().GetSeq() != published.GetHeader().GetSeq() {
		t.Errorf("header = %v, want service %s and seq %d", first.GetHeader(), selfName, published.GetHeader().GetSeq())
	}
	if first.GetOverall() != healthGrpc.HealthState_HEALTH_STATE_FAILED { // nikt sie jeszcze nie zameldowal
		t.Errorf("overall = %v, want FAILED (critical services never reported)", first.GetOverall())
	}
}

func TestWatchStreamsChangesAndTicks(t *testing.T) {
	e := newEnv(t)
	e.m.Evaluate()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w, err := e.client.Watch(ctx, &healthGrpc.WatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	first, _ := w.Recv()

	// zdarzenie strumienia (nowa usluga) jest publikowane od razu, bez ticka
	rs := e.open(t, "data-logger", stOK)
	var second *healthGrpc.SystemHealth
	for range 10 {
		msg, err := w.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if summary(msg, "data-logger").GetState() == stOK {
			second = msg
			break
		}
	}
	if second == nil || second.GetHeader().GetSeq() <= first.GetHeader().GetSeq() {
		t.Fatalf("no newer message with data-logger OK after the report (first seq %d)", first.GetHeader().GetSeq())
	}

	// zamkniecie strumienia tez
	rs.CloseSend()
	for range 10 {
		msg, err := w.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if summary(msg, "data-logger").GetState() == stOffline {
			return
		}
	}
	t.Fatal("Watch never showed data-logger OFFLINE after its stream closed")
}

func TestEvaluatePublishesIncreasingSequence(t *testing.T) {
	e := newEnv(t)
	a, b := e.m.Evaluate(), e.m.Evaluate()
	if b.GetHeader().GetSeq() != a.GetHeader().GetSeq()+1 {
		t.Errorf("seq %d then %d, want consecutive", a.GetHeader().GetSeq(), b.GetHeader().GetSeq())
	}
	if h := a.GetHeader(); h.GetPublishedMonoNs() != e.clk.Mono() || h.GetPublishedUnixNs() != e.clk.Now().UnixNano() {
		t.Errorf("header timestamps = %v, want the clock's", h)
	}
}

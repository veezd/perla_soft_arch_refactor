package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type stateLog struct {
	state  healthGrpc.HealthState
	reason string
}

func (s *stateLog) set(st healthGrpc.HealthState, reason string) { s.state, s.reason = st, reason }

type testUplink struct {
	*uplink
	clk     *clock.Manual
	rep     *status.Reporter
	log     *stateLog
	mqttUp  *bool
	flushed int
}

func newTestUplink(t *testing.T, maxBatches, frameQueue int) *testUplink {
	t.Helper()
	clk := &clock.Manual{}
	clk.Set(time.Unix(1000, 0), int64(1000*time.Second))
	rep := status.New("telemetry-uplink", "test", status.Options{Clock: clk})
	log := &stateLog{}
	up := true
	u := newUplink(newBatchQueue(maxBatches), clk, rep, log.set, func() bool { return up }, frameQueue)
	return &testUplink{uplink: u, clk: clk, rep: rep, log: log, mqttUp: &up}
}

func resp(name string) *canGrpc.SubscribeResponse {
	return &canGrpc.SubscribeResponse{Frame: &canGrpc.Frame{Id: 1, Name: name, Signals: []*canGrpc.Signal{{Name: "S", Value: 1}}}}
}

// addFrame przepuszcza ramke przez handler i petle jak w pracy uslugi i robi flush.
func (u *testUplink) addFrame(t *testing.T) {
	t.Helper()
	u.handler(context.Background())(resp("F"))
	u.collect()
	u.flush()
}

func TestStateRulesTable(t *testing.T) {
	const (
		ok       = healthGrpc.HealthState_HEALTH_STATE_OK
		degraded = healthGrpc.HealthState_HEALTH_STATE_DEGRADED
	)
	tests := []struct {
		name       string
		bridgeUp   bool
		mqttUp     bool
		dropAgo    time.Duration // 0 = brak wyrzuconych paczek
		wantState  healthGrpc.HealthState
		wantReason string
	}{
		{"all fine", true, true, 0, ok, ""},
		{"bridge down", false, true, 0, degraded, "can-bridge disconnected"},
		{"mqtt down", true, false, 0, degraded, "MQTT broker disconnected"},
		{"batches dropped 59 s ago", true, true, 59 * time.Second, degraded, "batches dropped in the last 60 s"},
		{"batches dropped 61 s ago", true, true, 61 * time.Second, ok, ""},
		{"everything wrong", false, false, time.Second, degraded,
			"can-bridge disconnected; MQTT broker disconnected; batches dropped in the last 60 s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := newTestUplink(t, 1, 8)
			u.bridgeUp.Store(tt.bridgeUp)
			*u.mqttUp = tt.mqttUp
			if tt.dropAgo > 0 {
				u.lastDrop.Store(u.clk.Mono() - int64(tt.dropAgo))
			}
			u.tick()
			if u.log.state != tt.wantState || u.log.reason != tt.wantReason {
				t.Fatalf("state = %v %q, want %v %q", u.log.state, u.log.reason, tt.wantState, tt.wantReason)
			}
		})
	}
}

func TestDroppedBatchIsCountedAndDegradesFor60s(t *testing.T) {
	u := newTestUplink(t, 1, 8)
	u.bridgeUp.Store(true)

	u.addFrame(t) // kolejka na 1 paczke
	u.tick()
	if u.log.state != healthGrpc.HealthState_HEALTH_STATE_OK {
		t.Fatalf("state before any drop = %v, want OK", u.log.state)
	}
	u.addFrame(t) // wypycha pierwsza
	if got := u.rep.Counter("batches_dropped").Load(); got != 1 {
		t.Fatalf("batches_dropped = %d, want 1", got)
	}
	u.tick()
	if u.log.state != healthGrpc.HealthState_HEALTH_STATE_DEGRADED {
		t.Fatalf("state right after a drop = %v, want DEGRADED", u.log.state)
	}
	u.clk.Advance(61 * time.Second)
	u.tick()
	if u.log.state != healthGrpc.HealthState_HEALTH_STATE_OK {
		t.Fatalf("state 61 s after the drop = %v, want OK", u.log.state)
	}
	if got := u.rep.Gauge("queue_batches").Load(); got != 1 {
		t.Fatalf("queue_batches = %v, want 1", got)
	}
}

func TestHandlerCountsFramesAndIgnoresResponsesWithoutFrame(t *testing.T) {
	u := newTestUplink(t, 4, 8)
	h := u.handler(context.Background())
	h(resp("A"))
	h(&canGrpc.SubscribeResponse{})
	h(resp("B"))
	if got := u.rep.Counter("frames_in").Load(); got != 2 {
		t.Fatalf("frames_in = %d, want 2", got)
	}
	u.collect()
	if len(u.pending) != 2 {
		t.Fatalf("pending = %d, want 2 (response without a frame is skipped)", len(u.pending))
	}
}

func TestHandlerBlocksOnFullQueueButReleasesOnCancel(t *testing.T) {
	u := newTestUplink(t, 4, 1)
	ctx, cancel := context.WithCancel(context.Background())
	h := u.handler(ctx)
	h(resp("A")) // zajmuje jedyne miejsce

	done := make(chan struct{})
	go func() { h(resp("B")); close(done) }()
	select {
	case <-done:
		t.Fatal("handler returned although the queue is full (backpressure expected)")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler stayed blocked after cancel")
	}
}

func TestBridgeConnectionHooksFlipState(t *testing.T) {
	u := newTestUplink(t, 4, 8)
	u.onConnect()
	u.tick()
	if u.log.state != healthGrpc.HealthState_HEALTH_STATE_OK {
		t.Fatalf("connected: %v, want OK", u.log.state)
	}
	u.onDisconnect()
	if u.log.state != healthGrpc.HealthState_HEALTH_STATE_DEGRADED {
		t.Fatalf("disconnected: %v, want DEGRADED", u.log.state)
	}
}

func TestLoopBeatsWatchdogAndFlushesOnTick(t *testing.T) {
	u := newTestUplink(t, 4, 8)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { u.loop(ctx, 10*time.Millisecond); close(done) }()

	u.handler(ctx)(resp("A"))
	deadline := time.Now().Add(2 * time.Second)
	for u.queue.len() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("frame not batched within 2 s")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !u.hb.Alive() {
		t.Fatal("main loop did not beat the watchdog")
	}
	cancel()
	<-done
}

// --- publisher: licznik published/acked ---

type fakeToken struct{ err error }

func (f fakeToken) Wait() bool                     { return true }
func (f fakeToken) WaitTimeout(time.Duration) bool { return true }
func (f fakeToken) Error() error                   { return f.err }
func (f fakeToken) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

type fakeClient struct {
	mu    sync.Mutex
	errs  []error // wynik kolejnych Publish
	calls int
}

func (c *fakeClient) IsConnectionOpen() bool { return true }
func (c *fakeClient) Publish(string, byte, bool, any) mqtt.Token {
	c.mu.Lock()
	defer c.mu.Unlock()
	var err error
	if c.calls < len(c.errs) {
		err = c.errs[c.calls]
	}
	c.calls++
	return fakeToken{err}
}

func TestPublisherCountsPublishedAndAcked(t *testing.T) {
	rep := status.New("telemetry-uplink", "test", status.Options{})
	q := newBatchQueue(4)
	q.push([]byte("a"), 1)
	client := &fakeClient{errs: []error{errors.New("no puback"), nil}}
	p := newPublisher(client, "t", q)
	p.published = rep.Counter("batches_published")
	p.acked = rep.Counter("batches_acked")
	p.retryDelay = time.Millisecond

	p.drain()
	p.run(context.Background())

	if got := rep.Counter("batches_published").Load(); got != 2 {
		t.Fatalf("batches_published = %d, want 2 (first attempt failed, retry succeeded)", got)
	}
	if got := rep.Counter("batches_acked").Load(); got != 1 {
		t.Fatalf("batches_acked = %d, want 1", got)
	}
	if q.len() != 0 {
		t.Fatalf("queue = %d after ack, want 0", q.len())
	}
}

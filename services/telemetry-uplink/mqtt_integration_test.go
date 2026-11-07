//go:build integration

// Testy integracyjne: prawdziwy serve() (bridgeclient, kolejka, publisher, paho) przeciw
// prawdziwemu mosquitto (-p <wolny port>) i sztucznemu can-bridge na loopbacku.
// Uruchomienie: go test -tags integration ./telemetry-uplink/...
// Bez binarki mosquitto testy sa pomijane (scripts/check.sh ostrzega o tym).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ---- mosquitto ---------------------------------------------------------------

type broker struct {
	t    *testing.T
	port int
	dir  string
	cmd  *exec.Cmd
	done chan struct{}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// newBroker uruchamia mosquitto w katalogu tymczasowym i czeka, az port zacznie przyjmowac polaczenia.
func newBroker(t *testing.T) *broker {
	t.Helper()
	bin, err := exec.LookPath("mosquitto")
	if err != nil {
		t.Skip("mosquitto binary not installed")
	}
	_ = bin
	b := &broker{t: t, port: freePort(t), dir: t.TempDir()}
	b.start()
	t.Cleanup(b.stop)
	return b
}

func (b *broker) start() {
	b.t.Helper()
	// -p bez pliku konfiguracyjnego: anonimowy dostep tylko z localhost, bez persistence
	cmd := exec.Command("mosquitto", "-p", strconv.Itoa(b.port))
	cmd.Dir = b.dir
	logf, err := os.Create(filepath.Join(b.dir, "mosquitto.log"))
	if err != nil {
		b.t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		b.t.Fatalf("starting mosquitto: %v", err)
	}
	b.cmd = cmd
	b.done = make(chan struct{})
	go func() {
		_ = cmd.Wait()
		logf.Close()
		close(b.done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", b.addr(), 100*time.Millisecond)
		if err == nil {
			c.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	log, _ := os.ReadFile(filepath.Join(b.dir, "mosquitto.log"))
	b.t.Fatalf("mosquitto did not start listening on %s:\n%s", b.addr(), log)
}

func (b *broker) stop() {
	if b.cmd == nil || b.cmd.Process == nil {
		return
	}
	_ = b.cmd.Process.Kill()
	<-b.done
	b.cmd = nil
}

func (b *broker) addr() string { return fmt.Sprintf("127.0.0.1:%d", b.port) }

// ---- sztuczny can-bridge -----------------------------------------------------

type fakeBridge struct {
	canGrpc.UnimplementedCanBridgeServiceServer
	addr      string
	frames    chan *canGrpc.Frame
	subscribe atomic.Int32 // liczba przyjetych subskrypcji
}

func newFakeBridge(t *testing.T) *fakeBridge {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fb := &fakeBridge{addr: l.Addr().String(), frames: make(chan *canGrpc.Frame, 1024)}
	srv := grpc.NewServer()
	canGrpc.RegisterCanBridgeServiceServer(srv, fb)
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(srv.Stop)
	return fb
}

func (fb *fakeBridge) Subscribe(stream grpc.BidiStreamingServer[canGrpc.SubscribeRequest, canGrpc.SubscribeResponse]) error {
	if _, err := stream.Recv(); err != nil { // zadanie subskrypcji
		return err
	}
	fb.subscribe.Add(1)
	for {
		select {
		case f := <-fb.frames:
			if err := stream.Send(&canGrpc.SubscribeResponse{Frame: f}); err != nil {
				return err
			}
		case <-stream.Context().Done():
			return nil
		}
	}
}

// emit wysyla ramke "F<n>" z jednym sygnalem o wartosci n i stalym znacznikiem czasu.
func (fb *fakeBridge) emit(n int) { fb.frames <- testFrame(n) }

func testFrame(n int) *canGrpc.Frame {
	return &canGrpc.Frame{
		Id:        uint32(0x100 + n),
		Name:      fmt.Sprintf("F%d", n),
		Signals:   []*canGrpc.Signal{{Name: "S", Value: float64(n), Unit: "V"}},
		Timestamp: timestamppb.New(time.Date(2026, 1, 12, 13, 23, 45, 123456789, time.UTC)),
	}
}

func (fb *fakeBridge) waitSubscribed(t *testing.T, n int32) {
	t.Helper()
	waitFor(t, 10*time.Second, "uplink subscribes to the bridge", func() bool { return fb.subscribe.Load() >= n })
}

// ---- subskrybent (pitstop) ---------------------------------------------------

type received struct {
	qos     byte
	payload []byte
}

type pitstop struct {
	mu   sync.Mutex
	msgs []received
}

func newPitstop(t *testing.T, b *broker, topic string) *pitstop {
	t.Helper()
	p := &pitstop{}
	opts := mqtt.NewClientOptions().AddBroker("tcp://" + b.addr()).
		SetClientID("test-pitstop").
		SetAutoReconnect(true).SetConnectRetry(true).
		SetConnectRetryInterval(100 * time.Millisecond).
		SetMaxReconnectInterval(200 * time.Millisecond).
		SetOnConnectHandler(func(c mqtt.Client) {
			c.Subscribe(topic, 1, func(_ mqtt.Client, m mqtt.Message) {
				p.mu.Lock()
				p.msgs = append(p.msgs, received{m.Qos(), append([]byte(nil), m.Payload()...)})
				p.mu.Unlock()
			})
		})
	c := mqtt.NewClient(opts)
	c.Connect()
	t.Cleanup(func() { c.Disconnect(100) })
	// subskrypcja jest zalozona, gdy broker odpowie na pierwszy PUBLISH testowym klientem
	waitFor(t, 5*time.Second, "pitstop subscriber connected", c.IsConnectionOpen)
	time.Sleep(200 * time.Millisecond) // SUBACK
	return p
}

func (p *pitstop) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.msgs)
}

func (p *pitstop) snapshot() []received {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]received(nil), p.msgs...)
}

// frameNames zwraca nazwy ramek ze wszystkich odebranych paczek, w kolejnosci odbioru.
func (p *pitstop) frameNames(t *testing.T) []string {
	t.Helper()
	var names []string
	for _, m := range p.snapshot() {
		var batch []update
		if err := json.Unmarshal(m.payload, &batch); err != nil {
			t.Fatalf("payload is not a JSON array of updates: %v\n%s", err, m.payload)
		}
		for _, u := range batch {
			names = append(names, u.MessageName)
		}
	}
	return names
}

// ---- uslugi ------------------------------------------------------------------

type runningUplink struct {
	rep    *status.Reporter
	cancel context.CancelFunc
	done   chan error
}

func startUplink(t *testing.T, b *broker, fb *fakeBridge, sendInterval time.Duration, bufferBatches int) *runningUplink {
	t.Helper()
	cfg := config{
		addr:          fb.addr,
		healthAddr:    "127.0.0.1:1", // nic tam nie nasluchuje, reporter nie moze blokowac uslugi
		mqttHost:      "127.0.0.1",
		mqttPort:      b.port,
		clientID:      "test-uplink",
		topic:         defaultTopic,
		sendInterval:  sendInterval,
		bufferBatches: bufferBatches,
	}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	rep := status.New("telemetry-uplink", "test", status.Options{Addr: cfg.healthAddr, Clock: clock.Real()})
	ctx, cancel := context.WithCancel(context.Background())
	u := &runningUplink{rep: rep, cancel: cancel, done: make(chan error, 1)}
	go func() { u.done <- serve(ctx, cfg, clock.Real(), rep) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-u.done:
		case <-time.After(15 * time.Second):
			t.Error("serve did not return after cancel")
		}
	})
	return u
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout after %v waiting for: %s", timeout, what)
}

// expectedUpdate to pelny JSON jednej ramki testFrame(n), znacznik czasu w strefie lokalnej jak w serve().
func expectedUpdate(n int) string {
	ts := testFrame(n).Timestamp.AsTime().In(time.Local).Format(timestampLayout)
	return fmt.Sprintf(`{"type":"update","message_name":"F%d","entry":{"signals":[{"name":"S","value":%d,"unit":"V"}],`+
		`"timestamp":%q}}`, n, n, ts)
}

// ---- testy -------------------------------------------------------------------

// #2: 10 ramek w jednym interwale = dokladnie jedna paczka QoS 1 na "messages".
func TestIntegrationTenFramesOneBatchOnMessages(t *testing.T) {
	b := newBroker(t)
	fb := newFakeBridge(t)
	ps := newPitstop(t, b, "messages")
	// dlugi interwal, zeby 10 ramek wyslanych zaraz po subskrypcji zmiescilo sie w jednym
	startUplink(t, b, fb, 2*time.Second, 60)
	fb.waitSubscribed(t, 1)
	for i := 0; i < 10; i++ {
		fb.emit(i)
	}

	waitFor(t, 10*time.Second, "first batch on messages", func() bool { return ps.count() >= 1 })
	time.Sleep(3 * time.Second) // dluzej niz interwal: druga paczka nie moze przyjsc
	msgs := ps.snapshot()
	if len(msgs) != 1 {
		t.Fatalf("got %d PUBLISH on messages, want exactly 1", len(msgs))
	}
	if msgs[0].qos != 1 {
		t.Errorf("QoS = %d, want 1", msgs[0].qos)
	}
	var want []string
	for i := 0; i < 10; i++ {
		want = append(want, expectedUpdate(i))
	}
	if got, wantJSON := string(msgs[0].payload), "["+strings.Join(want, ",")+"]"; got != wantJSON {
		t.Errorf("payload\n got: %s\nwant: %s", got, wantJSON)
	}
}

// emitDuringOutage wysyla po jednej ramce na interwal przez outage i zwraca numery wyslanych ramek.
func emitDuringOutage(fb *fakeBridge, from int, outage, interval time.Duration) (next int) {
	n := from
	end := time.Now().Add(outage)
	for time.Now().Before(end) {
		fb.emit(n)
		n++
		time.Sleep(interval)
	}
	return n
}

// #3: broker stoi 3 s, ramki plyna dalej, po restarcie dochodza wszystkie paczki w kolejnosci.
func TestIntegrationBrokerOutageDeliversAllInOrder(t *testing.T) {
	const interval = 200 * time.Millisecond
	b := newBroker(t)
	fb := newFakeBridge(t)
	ps := newPitstop(t, b, "messages")
	startUplink(t, b, fb, interval, 60) // 60 paczek >> 3 s / 200 ms
	fb.waitSubscribed(t, 1)

	fb.emit(0)
	waitFor(t, 10*time.Second, "batch before the outage", func() bool { return ps.count() >= 1 })

	b.stop()
	next := emitDuringOutage(fb, 1, 3*time.Second, interval)
	time.Sleep(2 * interval) // ostatnia ramka trafia do paczki w kolejce
	b.start()

	last := fmt.Sprintf("F%d", next-1)
	waitFor(t, 40*time.Second, "all batches after the restart", func() bool {
		names := ps.frameNames(t)
		return len(names) > 0 && names[len(names)-1] == last
	})

	// at-least-once: paczka w locie w chwili awarii moze dojsc dwa razy, kolejnosc musi byc zachowana
	var got []string
	for _, n := range ps.frameNames(t) {
		if len(got) == 0 || got[len(got)-1] != n {
			got = append(got, n)
		}
	}
	var want []string
	for i := 0; i < next; i++ {
		want = append(want, fmt.Sprintf("F%d", i))
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("frames delivered\n got: %v\nwant: %v", got, want)
	}
}

// #4: przerwa dluzsza niz buffer_batches x send_interval: najstarsze wyrzucone, najnowsze dochodza.
func TestIntegrationLongOutageDropsOldestKeepsNewest(t *testing.T) {
	const (
		interval = 200 * time.Millisecond
		buffer   = 5 // 5 x 200 ms = 1 s zapasu, przerwa trwa 3 s
	)
	b := newBroker(t)
	fb := newFakeBridge(t)
	ps := newPitstop(t, b, "messages")
	up := startUplink(t, b, fb, interval, buffer)
	fb.waitSubscribed(t, 1)

	fb.emit(0)
	waitFor(t, 10*time.Second, "batch before the outage", func() bool { return ps.count() >= 1 })
	before := ps.count()

	b.stop()
	next := emitDuringOutage(fb, 1, 3*time.Second, interval)
	time.Sleep(2 * interval)
	if dropped := up.rep.Counter("batches_dropped").Load(); dropped == 0 {
		t.Fatalf("batches_dropped = 0 after %d frames into a %d-batch buffer", next-1, buffer)
	}
	b.start()

	last := fmt.Sprintf("F%d", next-1)
	waitFor(t, 40*time.Second, "newest batch after the restart", func() bool {
		names := ps.frameNames(t)
		return len(names) > 0 && names[len(names)-1] == last
	})

	names := ps.frameNames(t)[before:] // paczki dostarczone po przerwie
	for _, n := range names {
		if n == "F1" {
			t.Errorf("oldest outage frame F1 was delivered, it should have been dropped: %v", names)
		}
	}
	// kolejka trzyma `buffer` paczek, wiec czesc ramek z przerwy musiala przepasc
	if len(names) >= next-1 {
		t.Errorf("delivered %d of %d outage frames, buffer should have dropped some: %v", len(names), next-1, names)
	}
	if up.rep.Counter("batches_dropped").Load() == 0 {
		t.Error("batches_dropped counter is 0 after the outage")
	}
}

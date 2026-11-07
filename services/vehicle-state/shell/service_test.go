package shell

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/candb"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"

	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

const leftMotorFrame = "EngineLeft_STATIC_TPDO1"

// speedPerFrame to rdzen z tabeli: jedno wyjscie Speed na ramke; predkosc z sygnalu "x".
func speedPerFrame(frames ...string) *frameCore {
	return &frameCore{name: "fake", frames: frames, onFrame: func(f *canGrpc.Frame, _ int64) []core.Output {
		return []core.Output{speedOut(f.Signals[0].Value, f.ReceivedMonoNs)}
	}}
}

func speedOf(t *testing.T, u *stateGrpc.StateUpdate) (kmh float64, seq uint64) {
	t.Helper()
	s := u.GetSpeed()
	if s == nil {
		t.Fatalf("expected Speed, got %v", u)
	}
	return s.GetSpeedKmh(), s.GetHeader().GetSeq()
}

// Wiersz 1: rdzen deklaruje ramke EngineLeft_STATIC_TPDO1 -> bridge dostaje add{ids:[422]} (+ ID usterek).
func TestSubscribesToCoreFramesPlusFaultIDs(t *testing.T) {
	leftID, ok := candb.IDByName(leftMotorFrame)
	if !ok || leftID != 422 {
		t.Fatalf("DBC: %s has ID %d (found=%v), the plan expects 422", leftMotorFrame, leftID, ok)
	}
	faultIDs := candb.IDsWithSuffix("_NODE", "_EMCY")
	if len(faultIDs) == 0 {
		t.Fatal("DBC has no *_NODE/*_EMCY frames, the test would prove nothing")
	}

	h := startService(t, Config{FaultSuffixes: []string{"_NODE", "_EMCY"}}, speedPerFrame(leftMotorFrame))
	waitFor(t, 5*time.Second, "bridge subscription", func() bool { return len(h.bridge.requests()) == 1 })

	add := h.bridge.requests()[0].GetAdd()
	if add == nil {
		t.Fatalf("expected add, got %v", h.bridge.requests()[0])
	}
	want := slices.Clone(faultIDs)
	want = append(want, 422)
	slices.Sort(want)
	want = slices.Compact(want)
	if !slices.Equal(add.GetIds(), want) {
		t.Errorf("subscribed IDs = %v, want %v", add.GetIds(), want)
	}
	if !slices.Contains(add.GetIds(), 422) {
		t.Errorf("IDs %v do not contain 422", add.GetIds())
	}
}

func TestSubscribesOnlyToCoreFramesWithoutFaultSuffixes(t *testing.T) {
	h := startService(t, Config{}, speedPerFrame(leftMotorFrame))
	waitFor(t, 5*time.Second, "bridge subscription", func() bool { return len(h.bridge.requests()) == 1 })
	if got := h.bridge.requests()[0].GetAdd().GetIds(); !slices.Equal(got, []uint32{422}) {
		t.Errorf("subscribed IDs = %v, want [422]", got)
	}
}

// Bez zadnego ID pusta lista w add oznaczalaby wszystkie ramki, wiec nie wolno jej wysylac.
func TestNothingToSubscribeNeverSendsEmptyAdd(t *testing.T) {
	h := startService(t, Config{})
	waitFor(t, 5*time.Second, "bridge subscription", func() bool { return len(h.bridge.requests()) == 1 })
	req := h.bridge.requests()[0]
	if req.GetAdd() != nil {
		t.Errorf("zero cores and no fault suffixes must not send add (empty ids = all frames), got %v", req)
	}
	// bez zadnej oczekiwanej ramki brak ruchu nie jest awaria: po polaczeniu usluga jest OK
	waitFor(t, 5*time.Second, "OK state", func() bool {
		s, _ := h.rep.current()
		return s == healthGrpc.HealthState_HEALTH_STATE_OK
	})
}

// Wiersz 2: nieznana nazwa ramki w fladze rdzenia -> blad konfiguracji (main konczy kodem 2).
func TestUnknownFrameNameIsConfigError(t *testing.T) {
	cfg := &Config{}
	cores := []core.Core{
		speedPerFrame(leftMotorFrame),
		&frameCore{name: "odometer", frames: []string{"No_Such_Frame", leftMotorFrame, "Also_Missing"}},
	}
	_, err := New(cfg, cores, NewEnv(cfg), Options{Reporter: newRecReporter()})
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("err = %v, want ErrConfig", err)
	}
	for _, name := range []string{"No_Such_Frame", "Also_Missing", "odometer"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not mention %q", err, name)
		}
	}
	if strings.Contains(err.Error(), leftMotorFrame) {
		t.Errorf("error %q lists a known frame", err)
	}
}

// Wiersz 3: rdzen zwraca jedno Speed na ramke -> Subscribe([SPEED]) dostaje je z header.seq 1, 2, ...
func TestSubscribeReceivesOutputsWithPerKindSeq(t *testing.T) {
	h := startService(t, Config{}, speedPerFrame(leftMotorFrame))
	sub := h.subscribe(stateGrpc.Kind_KIND_SPEED)
	h.waitSubscribers(1)

	h.bridge.send(canFrame(422, 111, 10), canFrame(422, 222, 20), canFrame(422, 333, 30))
	for i, wantKmh := range []float64{10, 20, 30} {
		u := sub.next()
		kmh, seq := speedOf(t, u)
		if kmh != wantKmh || seq != uint64(i+1) {
			t.Errorf("message %d: speed_kmh=%v seq=%d, want %v / %d", i, kmh, seq, wantKmh, i+1)
		}
		hd := u.GetSpeed().GetHeader()
		if hd.GetService() != "vehicle-state" {
			t.Errorf("header.service = %q", hd.GetService())
		}
		if hd.GetPublishedUnixNs() != testWall.UnixNano() || hd.GetPublishedMonoNs() != testMono {
			t.Errorf("published = %d / %d, want %d / %d", hd.GetPublishedUnixNs(), hd.GetPublishedMonoNs(), testWall.UnixNano(), testMono)
		}
		if want := []int64{111, 222, 333}[i]; hd.GetSourceMonoNs() != want {
			t.Errorf("header.source_mono_ns = %d, core set %d: the loop must keep it", hd.GetSourceMonoNs(), want)
		}
	}
	if got := h.rep.Counter("frames_in").Load(); got != 3 {
		t.Errorf("frames_in = %d, want 3", got)
	}
	if got := h.rep.Counter("outputs").Load(); got != 3 {
		t.Errorf("outputs = %d, want 3", got)
	}
}

// Wiersz 4: klient subskrybuje po wyprodukowaniu wyjsc -> pierwsza wiadomosc to ostatnia z cache.
func TestLateSubscriberGetsCachedLatestFirst(t *testing.T) {
	h := startService(t, Config{}, speedPerFrame(leftMotorFrame))
	waitFor(t, 5*time.Second, "bridge subscription", func() bool { return len(h.bridge.requests()) == 1 })
	h.bridge.send(canFrame(422, 1, 10), canFrame(422, 2, 20), canFrame(422, 3, 30))
	h.waitOutputs(3)

	sub := h.subscribe(stateGrpc.Kind_KIND_SPEED)
	kmh, seq := speedOf(t, sub.next())
	if kmh != 30 || seq != 3 {
		t.Errorf("first message: speed_kmh=%v seq=%d, want the cached latest 30 / 3", kmh, seq)
	}
	h.waitSubscribers(1)
	h.bridge.send(canFrame(422, 4, 40))
	kmh, seq = speedOf(t, sub.next())
	if kmh != 40 || seq != 4 {
		t.Errorf("live message: speed_kmh=%v seq=%d, want 40 / 4", kmh, seq)
	}
}

// Wiersz 5: Subscribe([]) -> kazdy rodzaj z cache. FAULT_EVENT nie ma cache, ale plynie na zywo.
func TestEmptyKindsReceivesEveryCachedKind(t *testing.T) {
	c := &frameCore{name: "fake", frames: []string{leftMotorFrame}, onFrame: func(f *canGrpc.Frame, _ int64) []core.Output {
		return []core.Output{speedOut(1, 0), batteryOut(2), faultEventOut()}
	}}
	h := startService(t, Config{}, c)
	waitFor(t, 5*time.Second, "bridge subscription", func() bool { return len(h.bridge.requests()) == 1 })
	h.bridge.send(canFrame(422, 1, 0))
	h.waitOutputs(3)

	all := h.subscribe()
	h.waitSubscribers(1)
	got := map[string]bool{}
	for range 2 {
		u := all.next()
		switch {
		case u.GetSpeed() != nil:
			got["speed"] = true
		case u.GetBattery() != nil:
			got["battery"] = true
		default:
			t.Fatalf("unexpected cached message %v", u)
		}
	}
	if !got["speed"] || !got["battery"] {
		t.Errorf("cached kinds = %v, want speed and battery", got)
	}
	all.expectNone(200 * time.Millisecond) // zdarzenie usterki nie jest powtarzane z cache

	h.bridge.send(canFrame(422, 2, 0))
	var live bool
	for range 3 {
		if all.next().GetFaultEvent() != nil {
			live = true
		}
	}
	if !live {
		t.Error("fault event was not delivered live")
	}
}

func TestSubscribeRejectsUnknownKind(t *testing.T) {
	h := startService(t, Config{})
	for _, k := range []stateGrpc.Kind{stateGrpc.Kind_KIND_UNSPECIFIED, stateGrpc.Kind(99)} {
		sub := h.subscribe(k)
		select {
		case err := <-sub.err:
			if grpcstatus.Code(err) != codes.InvalidArgument {
				t.Errorf("kind %d: code = %v, want InvalidArgument", k, grpcstatus.Code(err))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("kind %d: no error", k)
		}
	}
}

func TestSubscribersGauge(t *testing.T) {
	h := startService(t, Config{})
	a, b := h.subscribe(), h.subscribe(stateGrpc.Kind_KIND_SPEED)
	h.waitSubscribers(2)
	a.cancel()
	h.waitSubscribers(1)
	b.cancel()
	h.waitSubscribers(0)
}

// Wiersz 6: strumien z bridge'a pada -> DEGRADED, ponowne polaczenie, ramki wznawiaja sie.
func TestBridgeDropGoesDegradedThenResumes(t *testing.T) {
	h := startService(t, Config{}, speedPerFrame(leftMotorFrame))
	sub := h.subscribe(stateGrpc.Kind_KIND_SPEED)
	h.waitSubscribers(1)

	h.bridge.send(canFrame(422, 1, 10))
	sub.next()
	waitFor(t, 5*time.Second, "OK state", func() bool {
		s, _ := h.rep.current()
		return s == healthGrpc.HealthState_HEALTH_STATE_OK
	})

	h.clk.Advance(10 * time.Second) // ramki sprzed upadku sa juz "stare" dla oceny statusu
	h.bridge.drop()
	waitFor(t, 5*time.Second, "DEGRADED after the drop", func() bool {
		s, reason := h.rep.current()
		return s == healthGrpc.HealthState_HEALTH_STATE_DEGRADED && strings.Contains(reason, "can-bridge disconnected")
	})

	// bridgeclient laczy sie ponownie (backoff 0,5 s) i wysyla subskrypcje od nowa
	waitFor(t, 10*time.Second, "reconnect", func() bool { return len(h.bridge.requests()) == 2 })
	if !slices.Equal(h.bridge.requests()[1].GetAdd().GetIds(), []uint32{422}) {
		t.Errorf("re-sent request = %v", h.bridge.requests()[1])
	}
	waitFor(t, 5*time.Second, "DEGRADED: connected but no frames", func() bool {
		s, reason := h.rep.current()
		return s == healthGrpc.HealthState_HEALTH_STATE_DEGRADED && strings.Contains(reason, "no CAN frames")
	})

	h.bridge.send(canFrame(422, 2, 20))
	kmh, seq := speedOf(t, sub.next())
	if kmh != 20 || seq != 2 {
		t.Errorf("after reconnect: speed_kmh=%v seq=%d, want 20 / 2 (seq continues in the same process)", kmh, seq)
	}
	waitFor(t, 5*time.Second, "OK again", func() bool {
		s, _ := h.rep.current()
		return s == healthGrpc.HealthState_HEALTH_STATE_OK
	})
}

// Wiersz 7: SIGTERM (anulowanie ctx) -> Shutdown rdzeni wolane przed wyjsciem, w kolejnosci rejestracji.
func TestShutdownHooksCalledBeforeExit(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	hook := func(name string) func() {
		return func() { mu.Lock(); calls = append(calls, name); mu.Unlock() }
	}
	a := &frameCore{name: "a", frames: []string{leftMotorFrame}, shutdown: hook("a")}
	b := &frameCore{name: "b", shutdown: hook("b")}
	h := startService(t, Config{}, a, b)
	waitFor(t, 5*time.Second, "bridge subscription", func() bool { return len(h.bridge.requests()) == 1 })

	mu.Lock()
	if len(calls) != 0 {
		t.Fatalf("Shutdown called before cancel: %v", calls)
	}
	mu.Unlock()

	h.cancel()
	select {
	case err := <-h.done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
		h.done <- err
	case <-time.After(10 * time.Second):
		t.Fatal("service did not stop")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, []string{"a", "b"}) {
		t.Errorf("Shutdown calls = %v, want [a b] once each, before Run returned", calls)
	}
}

// SystemHealth z HealthService.Watch trafia do rdzeni (OnHealth); strumien laczy sie ponownie.
func TestHealthWatchDeliversToCoresAndReconnects(t *testing.T) {
	var mu sync.Mutex
	var temps []float64
	c := &healthCore{name: "health", onHealth: func(h *healthGrpc.SystemHealth, _ int64) []core.Output {
		mu.Lock()
		temps = append(temps, h.GetCpuTempC())
		mu.Unlock()
		return nil
	}}
	startService(t, Config{}, c)
	waitFor(t, 10*time.Second, "two health updates (one per connection)", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(temps) >= 2
	})
	mu.Lock()
	defer mu.Unlock()
	if temps[0] != 1 || temps[1] != 2 {
		t.Errorf("updates = %v, want from watch #1 and #2 (the client reconnected)", temps)
	}
}

// Tick co 25 ms: rdzen tickowy dostaje nowMono z zegara uslugi.
func TestTicksReachCores(t *testing.T) {
	var mu sync.Mutex
	var nows []int64
	c := &tickCore{name: "tick", onTick: func(now int64) []core.Output {
		mu.Lock()
		nows = append(nows, now)
		mu.Unlock()
		return nil
	}}
	startService(t, Config{}, c)
	waitFor(t, 5*time.Second, "ticks", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(nows) >= 3
	})
	mu.Lock()
	defer mu.Unlock()
	if nows[0] != testMono {
		t.Errorf("OnTick nowMono = %d, want the service clock %d", nows[0], testMono)
	}
}

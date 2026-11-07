package shell

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/candb"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// capture zapisuje to, co petla opublikowala (zamiast brokera).
type capture struct {
	mu      sync.Mutex
	kinds   []stateGrpc.Kind
	updates []*stateGrpc.StateUpdate
}

func (c *capture) Publish(k stateGrpc.Kind, u *stateGrpc.StateUpdate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.kinds = append(c.kinds, k)
	c.updates = append(c.updates, u)
}

// testLoop sklada Loop bez sieci; zdarzenia podaje sie wprost (onFrame, onTick, onHealth).
type testLoop struct {
	*Loop
	pub *capture
	clk *clock.Manual
	env *Env
	rep *recReporter
}

func newTestLoop(t *testing.T, cores ...core.Core) *testLoop {
	t.Helper()
	cfg := &Config{FaultSuffixes: []string{"_NODE", "_EMCY"}}
	env := NewEnv(cfg)
	in, err := resolveInputs(cores, cfg.FaultSuffixes)
	if err != nil {
		t.Fatal(err)
	}
	clk := &clock.Manual{}
	clk.Set(testWall, testMono)
	pub, rep := &capture{}, newRecReporter()
	l := newLoop(cores, in, env, clk, pub, newDropQueue[*canGrpc.Frame](frameBuffer, rep.Counter("dropped_frames")), rep)
	return &testLoop{Loop: l, pub: pub, clk: clk, env: env, rep: rep}
}

// Wyjscie rdzenia trafia do pozniejszych rdzeni, ktore je konsumuja, a ich wyjscia dalej w dol
// kolejnosci. Wczesniejszy rdzen niczego nie dostaje.
func TestDerivedOutputsFlowDownTheFixedOrder(t *testing.T) {
	var early, speedSeen, odoSeen int
	earlyOdo := &odometerConsumer{name: "early", onOdometer: func(*vehicleGrpc.Odometer, int64) []core.Output {
		early++
		return nil
	}}
	src := &frameCore{name: "speed", frames: []string{leftMotorFrame}, onFrame: func(f *canGrpc.Frame, _ int64) []core.Output {
		return []core.Output{speedOut(7, f.ReceivedMonoNs)}
	}}
	odo := &speedConsumer{name: "odometer", onSpeed: func(s *vehicleGrpc.Speed, now int64) []core.Output {
		speedSeen++
		if s.GetSpeedKmh() != 7 || now != testMono {
			t.Errorf("OnSpeed(%v, %d)", s, now)
		}
		return []core.Output{odometerOut(1.5)}
	}}
	energy := &odometerConsumer{name: "energy", onOdometer: func(o *vehicleGrpc.Odometer, now int64) []core.Output {
		odoSeen++
		if o.GetTotalKm() != 1.5 {
			t.Errorf("OnOdometer got %v", o)
		}
		return []core.Output{energyOut(3)}
	}}
	l := newTestLoop(t, earlyOdo, src, odo, energy)

	l.onFrame(canFrame(422, 10, 0))

	want := []stateGrpc.Kind{stateGrpc.Kind_KIND_SPEED, stateGrpc.Kind_KIND_ODOMETER, stateGrpc.Kind_KIND_ENERGY}
	if !slices.Equal(l.pub.kinds, want) {
		t.Errorf("published kinds = %v, want %v", l.pub.kinds, want)
	}
	if early != 0 {
		t.Errorf("a core earlier in the order received %d derived outputs", early)
	}
	if speedSeen != 1 || odoSeen != 1 {
		t.Errorf("consumers called speed=%d odometer=%d times, want 1 each", speedSeen, odoSeen)
	}
	if got := l.rep.Counter("outputs").Load(); got != 3 {
		t.Errorf("outputs = %d, want 3", got)
	}
}

// Naglowek ustawia tylko petla: service, seq per rodzaj od 1, published_*; source_* rdzenia zostaje.
func TestHeaderIsSetOnlyByTheLoop(t *testing.T) {
	c := &frameCore{name: "fake", frames: []string{leftMotorFrame}, onFrame: func(f *canGrpc.Frame, _ int64) []core.Output {
		sp := speedOut(1, 0)
		sp.GetSpeed().Header = &commonGrpc.Header{Service: "other", Seq: 99, PublishedUnixNs: 1, PublishedMonoNs: 2, SourceUnixNs: 7, SourceMonoNs: 8}
		return []core.Output{sp, odometerOut(0)} // odometr bez naglowka
	}}
	l := newTestLoop(t, c)

	l.onFrame(canFrame(422, 1, 0))
	l.clk.Advance(time.Second)
	l.onFrame(canFrame(422, 2, 0))

	sp1, od1, sp2, od2 := l.pub.updates[0].GetSpeed().GetHeader(), l.pub.updates[1].GetOdometer().GetHeader(),
		l.pub.updates[2].GetSpeed().GetHeader(), l.pub.updates[3].GetOdometer().GetHeader()
	if sp1.GetService() != "vehicle-state" || sp1.GetSeq() != 1 || sp2.GetSeq() != 2 {
		t.Errorf("speed headers: %v, %v", sp1, sp2)
	}
	if od1.GetSeq() != 1 || od2.GetSeq() != 2 || od1.GetService() != "vehicle-state" {
		t.Errorf("odometer headers (seq is per kind): %v, %v", od1, od2)
	}
	if sp1.GetPublishedUnixNs() != testWall.UnixNano() || sp1.GetPublishedMonoNs() != testMono {
		t.Errorf("first published = %d / %d", sp1.GetPublishedUnixNs(), sp1.GetPublishedMonoNs())
	}
	if sp2.GetPublishedMonoNs() != testMono+int64(time.Second) {
		t.Errorf("second published_mono_ns = %d", sp2.GetPublishedMonoNs())
	}
	if sp1.GetSourceUnixNs() != 7 || sp1.GetSourceMonoNs() != 8 {
		t.Errorf("source_* set by the core must be kept, got %v", sp1)
	}
}

// Ramka trafia tylko do rdzeni, ktore zadeklarowaly jej nazwe.
func TestFramesRoutedByDeclaredNames(t *testing.T) {
	var gotA, gotB []uint32
	rightID, _ := candb.IDByName("EngineRight_STATIC_TPDO1")
	a := &frameCore{name: "a", frames: []string{leftMotorFrame}, onFrame: func(f *canGrpc.Frame, _ int64) []core.Output {
		gotA = append(gotA, f.Id)
		return nil
	}}
	b := &frameCore{name: "b", frames: []string{leftMotorFrame, "EngineRight_STATIC_TPDO1"}, onFrame: func(f *canGrpc.Frame, _ int64) []core.Output {
		gotB = append(gotB, f.Id)
		return nil
	}}
	l := newTestLoop(t, a, b)

	l.onFrame(canFrame(422, 1, 0))
	l.onFrame(canFrame(rightID, 2, 0))
	l.onFrame(canFrame(0x7FF, 3, 0)) // nikt nie zadeklarowal

	if !slices.Equal(gotA, []uint32{422}) || !slices.Equal(gotB, []uint32{422, rightID}) {
		t.Errorf("a got %v, b got %v", gotA, gotB)
	}
}

// Ramki usterek (sufiksy z flagi) dostaja tylko rdzenie oznaczone FaultFrameCore.
func TestFaultFramesGoOnlyToFaultFrameCores(t *testing.T) {
	faultIDs := candb.IDsWithSuffix("_NODE", "_EMCY")
	if len(faultIDs) == 0 {
		t.Fatal("DBC has no fault frames")
	}
	var faultGot, plainGot []uint32
	fc := &faultFrameCore{frameCore{name: "faults", onFrame: func(f *canGrpc.Frame, _ int64) []core.Output {
		faultGot = append(faultGot, f.Id)
		return nil
	}}}
	plain := &frameCore{name: "plain", frames: []string{leftMotorFrame}, onFrame: func(f *canGrpc.Frame, _ int64) []core.Output {
		plainGot = append(plainGot, f.Id)
		return nil
	}}
	l := newTestLoop(t, fc, plain)

	l.onFrame(canFrame(faultIDs[0], 1, 0))
	l.onFrame(canFrame(422, 2, 0)) // nie jest ramka usterki, FaultFrameCore jej nie zadeklarowal

	if !slices.Equal(faultGot, []uint32{faultIDs[0]}) {
		t.Errorf("fault core got %v, want [%d]", faultGot, faultIDs[0])
	}
	if !slices.Equal(plainGot, []uint32{422}) {
		t.Errorf("plain core got %v, want [422]", plainGot)
	}
}

// Env.LastFrameMono: received_mono_ns najnowszej ramki, nie cofa sie, widoczny juz w OnFrame.
func TestEnvLastFrameMono(t *testing.T) {
	var l *testLoop
	var seen []int64
	c := &frameCore{name: "fake", frames: []string{leftMotorFrame}, onFrame: func(*canGrpc.Frame, int64) []core.Output {
		seen = append(seen, l.env.LastFrameMono())
		return nil
	}}
	l = newTestLoop(t, c)
	if got := l.env.LastFrameMono(); got != 0 {
		t.Fatalf("before any frame = %d, want 0", got)
	}

	l.onFrame(canFrame(422, 100, 0))
	l.onFrame(canFrame(422, 300, 0))
	l.onFrame(canFrame(422, 200, 0)) // starsza (migawka po ponownym polaczeniu): nie cofa
	l.onFrame(canFrame(422, 0, 0))   // bez czasu z can-bridge: liczy sie "teraz"

	if want := []int64{100, 300, 300, testMono}; !slices.Equal(seen, want) {
		t.Errorf("LastFrameMono seen by the core = %v, want %v", seen, want)
	}
}

// SystemHealth i tick tez publikuja i zasilaja pozniejsze rdzenie.
func TestHealthAndTickOutputsAreDispatched(t *testing.T) {
	var speeds []float64
	h := &healthCore{name: "health", onHealth: func(sh *healthGrpc.SystemHealth, now int64) []core.Output {
		return []core.Output{speedOut(sh.GetCpuTempC(), now)}
	}}
	tk := &tickCore{name: "tick", onTick: func(now int64) []core.Output { return []core.Output{batteryOut(1)} }}
	sc := &speedConsumer{name: "consumer", onSpeed: func(s *vehicleGrpc.Speed, _ int64) []core.Output {
		speeds = append(speeds, s.GetSpeedKmh())
		return nil
	}}
	l := newTestLoop(t, h, tk, sc)

	l.onHealth(&healthGrpc.SystemHealth{CpuTempC: 42})
	l.onTick()

	if want := []stateGrpc.Kind{stateGrpc.Kind_KIND_SPEED, stateGrpc.Kind_KIND_BATTERY}; !slices.Equal(l.pub.kinds, want) {
		t.Errorf("kinds = %v, want %v", l.pub.kinds, want)
	}
	if !slices.Equal(speeds, []float64{42}) {
		t.Errorf("consumer got %v, want [42]", speeds)
	}
}

// Puste wyjscie (blad rdzenia) jest odrzucane i liczone, nie psuje reszty.
func TestEmptyOutputIsDroppedAndCounted(t *testing.T) {
	c := &frameCore{name: "buggy", frames: []string{leftMotorFrame}, onFrame: func(*canGrpc.Frame, int64) []core.Output {
		return []core.Output{
			{},                                      // brak wartosci
			{Value: &stateGrpc.StateUpdate_Speed{}}, // wartosc bez wiadomosci
			speedOut(1, 0),
		}
	}}
	l := newTestLoop(t, c)

	l.onFrame(canFrame(422, 1, 0))

	if len(l.pub.updates) != 1 || l.pub.kinds[0] != stateGrpc.Kind_KIND_SPEED {
		t.Errorf("published %v, want only the valid Speed", l.pub.kinds)
	}
	if got := l.rep.Counter("bad_outputs").Load(); got != 2 {
		t.Errorf("bad_outputs = %d, want 2", got)
	}
}

// Rdzen bez roli (np. tylko Name) jest dozwolony i nic nie dostaje.
func TestCoreWithoutRolesIsIgnored(t *testing.T) {
	l := newTestLoop(t, &healthCore{name: "x", onHealth: func(*healthGrpc.SystemHealth, int64) []core.Output { return nil }})
	l.onFrame(canFrame(422, 1, 0))
	l.onTick()
	if len(l.pub.updates) != 0 {
		t.Errorf("published %v", l.pub.kinds)
	}
}

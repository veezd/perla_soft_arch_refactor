package vehiclestatus

import (
	"math"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

const (
	ms   = int64(time.Millisecond)
	sec  = int64(time.Second)
	base = 100 * sec // dowolny niezerowy czas monotoniczny (received_mono_ns = 0 znaczy "nieznany")
)

const (
	fresh   = commonGrpc.Freshness_FRESHNESS_FRESH
	stale   = commonGrpc.Freshness_FRESHNESS_STALE
	missing = commonGrpc.Freshness_FRESHNESS_MISSING
)

func testConfig() Config {
	return Config{
		ControlFrame:   "Dashboard_Control",
		GearSignal:     "PRND",
		LightsFrame:    "Dashboard_Lights",
		GearStaleAfter: 500 * time.Millisecond,
	}
}

func frame(name string, id uint32, mono int64, sigs map[string]float64) *canGrpc.Frame {
	f := &canGrpc.Frame{
		Id: id, Name: name, ReceivedMonoNs: mono,
		Timestamp: timestamppb.New(time.Unix(1_700_000_000, 0).Add(time.Duration(mono))),
	}
	for n, v := range sigs {
		f.Signals = append(f.Signals, &canGrpc.Signal{Name: n, Value: v})
	}
	return f
}

// control to ramka Dashboard_Control z PRND = prnd.
func control(mono int64, prnd float64) *canGrpc.Frame {
	return frame("Dashboard_Control", 993, mono, map[string]float64{"PRND": prnd})
}

// lights to ramka Dashboard_Lights: headlights, turn left, turn right, emergency.
func lights(mono int64, hl, tl, tr, em float64) *canGrpc.Frame {
	return frame("Dashboard_Lights", 994, mono, map[string]float64{
		"Headlights": hl, "TurnSignal_Left": tl, "TurnSignal_Right": tr, "Emergency": em,
	})
}

// one wyciaga jedyne VehicleStatus z wyjsc.
func one(t *testing.T, outs []core.Output) *vehicleGrpc.VehicleStatus {
	t.Helper()
	if len(outs) != 1 {
		t.Fatalf("outputs = %d, want 1", len(outs))
	}
	v := outs[0].GetVehicleStatus()
	if v == nil {
		t.Fatalf("output is not a VehicleStatus: %v", outs[0])
	}
	return v
}

func none(t *testing.T, outs []core.Output) {
	t.Helper()
	if len(outs) != 0 {
		t.Fatalf("outputs = %d, want none: %v", len(outs), outs)
	}
}

func wantStat(t *testing.T, c *Core, key string, want uint64) {
	t.Helper()
	if got := c.Stats()[key]; got != want {
		t.Errorf("Stats()[%q] = %d, want %d", key, got, want)
	}
}

// Wiersz 1: PRND 0..3 -> P, R, N, D; FRESH.
func TestGearMapping(t *testing.T) {
	tests := []struct {
		prnd float64
		want vehicleGrpc.Gear
	}{
		{0, vehicleGrpc.Gear_GEAR_P},
		{1, vehicleGrpc.Gear_GEAR_R},
		{2, vehicleGrpc.Gear_GEAR_N},
		{3, vehicleGrpc.Gear_GEAR_D},
	}
	for _, tc := range tests {
		t.Run(tc.want.String(), func(t *testing.T) {
			c := New(testConfig())
			v := one(t, c.OnFrame(control(base, tc.prnd), base))
			if v.Gear != tc.want || v.GearFreshness != fresh {
				t.Errorf("gear = %v %v, want %v FRESH", v.Gear, v.GearFreshness, tc.want)
			}
			if v.LightsKnown {
				t.Error("lights_known = true without a lights frame")
			}
			wantStat(t, c, "unknown_value", 0)
			wantStat(t, c, "frames_control", 1)
		})
	}
}

// Wiersz 2: PRND 5 -> GEAR_UNKNOWN, unknown_value=1 (takze 4, -1, 1.5 i NaN: poza tabela).
func TestGearUnknown(t *testing.T) {
	for _, raw := range []float64{5, 4, -1, 1.5, math.NaN(), math.Inf(1)} {
		c := New(testConfig())
		v := one(t, c.OnFrame(control(base, raw), base))
		if v.Gear != vehicleGrpc.Gear_GEAR_UNKNOWN || v.GearFreshness != fresh {
			t.Errorf("PRND %v: gear = %v %v, want GEAR_UNKNOWN FRESH", raw, v.Gear, v.GearFreshness)
		}
		wantStat(t, c, "unknown_value", 1)
	}
}

// Wiersz 3: PRND w t=0, tick w t=600 ms -> gear_freshness STALE, jedno wyjscie. Bieg zostaje
// ostatni znany; granica to "<= gear_stale_after jest swieze".
func TestGearGoesStale(t *testing.T) {
	c := New(testConfig())
	one(t, c.OnFrame(control(base, 3), base))

	none(t, c.OnTick(base+25*ms))
	none(t, c.OnTick(base+500*ms)) // wiek == gear_stale_after: jeszcze FRESH

	v := one(t, c.OnTick(base+600*ms))
	if v.GearFreshness != stale || v.Gear != vehicleGrpc.Gear_GEAR_D {
		t.Errorf("after 600 ms: %v %v, want STALE with gear D kept", v.Gear, v.GearFreshness)
	}
	none(t, c.OnTick(base+625*ms)) // zmiana opublikowana raz, nie co tick
}

// Po ramce po ciszy STALE wraca do FRESH (zmiana pola => publikacja, takze gdy bieg ten sam).
func TestGearRecoversFresh(t *testing.T) {
	c := New(testConfig())
	one(t, c.OnFrame(control(base, 3), base))
	if v := one(t, c.OnTick(base+600*ms)); v.GearFreshness != stale {
		t.Fatalf("freshness = %v, want STALE", v.GearFreshness)
	}
	v := one(t, c.OnFrame(control(base+700*ms, 3), base+700*ms))
	if v.GearFreshness != fresh || v.Gear != vehicleGrpc.Gear_GEAR_D {
		t.Errorf("after new frame: %v %v, want D FRESH", v.Gear, v.GearFreshness)
	}
}

// Ramka z cache can-bridge starsza niz gear_stale_after jest od razu STALE.
func TestCachedControlFrameIsStale(t *testing.T) {
	c := New(testConfig())
	v := one(t, c.OnFrame(control(base, 0), base+2*sec))
	if v.GearFreshness != stale || v.Gear != vehicleGrpc.Gear_GEAR_P {
		t.Errorf("cached frame: %v %v, want P STALE", v.Gear, v.GearFreshness)
	}
}

// Wiersz 4: brak ramki swiatel -> lights_known=false; po pierwszej ramce true (takze starej,
// z cache: wiek ramki zdarzeniowej nic nie znaczy).
func TestLightsKnown(t *testing.T) {
	c := New(testConfig())
	v := one(t, c.OnFrame(control(base, 3), base))
	if v.LightsKnown {
		t.Error("lights_known = true before any lights frame")
	}
	if v.Headlights != vehicleGrpc.Headlights_HEADLIGHTS_UNSPECIFIED || v.TurnLeft != vehicleGrpc.TurnSignal_TURN_SIGNAL_UNSPECIFIED {
		t.Errorf("lights fields set before any frame: %v %v", v.Headlights, v.TurnLeft)
	}

	// Ramka swiatel sprzed minuty (cache) nadal jest wazna.
	v = one(t, c.OnFrame(lights(base-60*sec, 1, 0, 0, 0), base+ms))
	if !v.LightsKnown || v.Headlights != vehicleGrpc.Headlights_HEADLIGHTS_AUTO {
		t.Errorf("after cached lights frame: known=%v headlights=%v", v.LightsKnown, v.Headlights)
	}
}

// Wiersz 5: Headlights 0..4, 7 -> OFF..HIGH_BEAMS, UNKNOWN.
func TestHeadlightsMapping(t *testing.T) {
	tests := []struct {
		raw     float64
		want    vehicleGrpc.Headlights
		unknown uint64
	}{
		{0, vehicleGrpc.Headlights_HEADLIGHTS_OFF, 0},
		{1, vehicleGrpc.Headlights_HEADLIGHTS_AUTO, 0},
		{2, vehicleGrpc.Headlights_HEADLIGHTS_DAY, 0},
		{3, vehicleGrpc.Headlights_HEADLIGHTS_NIGHT, 0},
		{4, vehicleGrpc.Headlights_HEADLIGHTS_HIGH_BEAMS, 0},
		{5, vehicleGrpc.Headlights_HEADLIGHTS_UNKNOWN, 1},
		{7, vehicleGrpc.Headlights_HEADLIGHTS_UNKNOWN, 1},
	}
	for _, tc := range tests {
		t.Run(tc.want.String(), func(t *testing.T) {
			c := New(testConfig())
			v := one(t, c.OnFrame(lights(base, tc.raw, 0, 0, 0), base))
			if v.Headlights != tc.want || !v.LightsKnown {
				t.Errorf("Headlights %v: %v known=%v, want %v", tc.raw, v.Headlights, v.LightsKnown, tc.want)
			}
			wantStat(t, c, "unknown_value", tc.unknown)
		})
	}
}

// Wiersz 6: TurnSignal_Left 2, Emergency 1 -> turn_left ON, hazard=true; reszta wartosci
// kierunkowskazow, w tym obie strony niezaleznie i wartosc spoza tabeli.
func TestTurnSignalsAndHazard(t *testing.T) {
	const (
		off  = vehicleGrpc.TurnSignal_TURN_SIGNAL_OFF
		once = vehicleGrpc.TurnSignal_TURN_SIGNAL_ONCE
		on   = vehicleGrpc.TurnSignal_TURN_SIGNAL_ON
		unk  = vehicleGrpc.TurnSignal_TURN_SIGNAL_UNKNOWN
	)
	tests := []struct {
		name         string
		left, right  float64
		emergency    float64
		wantL, wantR vehicleGrpc.TurnSignal
		wantHazard   bool
		wantUnknown  uint64
	}{
		{"6 left ON + hazard", 2, 0, 1, on, off, true, 0},
		{"left ONCE", 1, 0, 0, once, off, false, 0},
		{"right ON", 0, 2, 0, off, on, false, 0},
		{"right ONCE, left ON", 2, 1, 0, on, once, false, 0},
		{"turn value 3 is unknown", 3, 0, 0, unk, off, false, 1},
		{"right value 7 is unknown", 0, 7, 0, off, unk, false, 1},
		{"emergency 2 is unknown, hazard false", 0, 0, 2, off, off, false, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := New(testConfig())
			v := one(t, c.OnFrame(lights(base, 0, tc.left, tc.right, tc.emergency), base))
			if v.TurnLeft != tc.wantL || v.TurnRight != tc.wantR || v.Hazard != tc.wantHazard {
				t.Errorf("left=%v right=%v hazard=%v, want %v %v %v",
					v.TurnLeft, v.TurnRight, v.Hazard, tc.wantL, tc.wantR, tc.wantHazard)
			}
			wantStat(t, c, "unknown_value", tc.wantUnknown)
		})
	}
}

// Wiersz 7: ta sama ramka powtorzona, bez zmian -> brak wyjscia do heartbeatu 1 s.
func TestNoOutputUntilHeartbeat(t *testing.T) {
	c := New(testConfig())
	one(t, c.OnFrame(lights(base, 2, 2, 0, 1), base)) // pierwsza publikacja w t=base

	none(t, c.OnFrame(lights(base+100*ms, 2, 2, 0, 1), base+100*ms)) // te same wartosci, nowszy czas
	none(t, c.OnFrame(lights(base+200*ms, 2, 2, 0, 1), base+200*ms))
	none(t, c.OnTick(base+999*ms))

	v := one(t, c.OnTick(base+1000*ms)) // heartbeat
	if v.Headlights != vehicleGrpc.Headlights_HEADLIGHTS_DAY || !v.Hazard {
		t.Errorf("heartbeat carries wrong state: %v", v)
	}
	none(t, c.OnTick(base+1999*ms))
	one(t, c.OnTick(base+2000*ms)) // odmierzane od ostatniej publikacji
	wantStat(t, c, "frames_lights", 3)
}

// Zmiana pola publikuje od razu, bez czekania na heartbeat.
func TestChangePublishesImmediately(t *testing.T) {
	c := New(testConfig())
	one(t, c.OnFrame(lights(base, 0, 0, 0, 0), base))
	v := one(t, c.OnFrame(lights(base+100*ms, 0, 2, 0, 0), base+100*ms))
	if v.TurnLeft != vehicleGrpc.TurnSignal_TURN_SIGNAL_ON {
		t.Errorf("turn_left = %v, want ON", v.TurnLeft)
	}
	v = one(t, c.OnFrame(control(base+150*ms, 1), base+150*ms))
	if v.Gear != vehicleGrpc.Gear_GEAR_R || v.TurnLeft != vehicleGrpc.TurnSignal_TURN_SIGNAL_ON {
		t.Errorf("gear change lost lights state: %v", v)
	}
}

// Cisza na magistrali: pierwszy tick publikuje stan poczatkowy (MISSING), potem co 1 s.
func TestSilentBusPublishesMissing(t *testing.T) {
	c := New(testConfig())
	v := one(t, c.OnTick(base))
	if v.GearFreshness != missing || v.LightsKnown || v.Gear != vehicleGrpc.Gear_GEAR_UNSPECIFIED {
		t.Errorf("initial status = %v, want MISSING, lights_known=false, GEAR_UNSPECIFIED", v)
	}
	none(t, c.OnTick(base+25*ms))
	none(t, c.OnTick(base+999*ms))
	one(t, c.OnTick(base+1000*ms))
}

// Przed pierwsza ramka biegu freshness to MISSING, takze gdy przyszly juz swiatla.
func TestGearMissingWhileOnlyLightsSeen(t *testing.T) {
	c := New(testConfig())
	v := one(t, c.OnFrame(lights(base, 0, 0, 0, 0), base))
	if v.GearFreshness != missing || v.Gear != vehicleGrpc.Gear_GEAR_UNSPECIFIED || !v.LightsKnown {
		t.Errorf("status = %v, want gear MISSING, lights known", v)
	}
	none(t, c.OnTick(base+600*ms)) // MISSING nie przechodzi w STALE
}

// Naglowek: source_* z najnowszej przyjetej ramki (obu rodzajow), takze w wyjsciu z ticka.
func TestHeaderSource(t *testing.T) {
	c := New(testConfig())
	ctl := control(base, 3)
	v := one(t, c.OnFrame(ctl, base))
	if v.Header.SourceMonoNs != base || v.Header.SourceUnixNs != ctl.Timestamp.AsTime().UnixNano() {
		t.Errorf("control header = %v", v.Header)
	}
	lt := lights(base+300*ms, 1, 0, 0, 0)
	v = one(t, c.OnFrame(lt, base+300*ms))
	if v.Header.SourceMonoNs != base+300*ms || v.Header.SourceUnixNs != lt.Timestamp.AsTime().UnixNano() {
		t.Errorf("lights header = %v", v.Header)
	}
	v = one(t, c.OnTick(base+1300*ms)) // heartbeat niesie czas ostatniej ramki
	if v.Header.SourceMonoNs != base+300*ms {
		t.Errorf("tick header source_mono_ns = %d, want %d", v.Header.SourceMonoNs, base+300*ms)
	}
}

// Powtorka migawki po ponownym polaczeniu z can-bridge (ten sam received_mono_ns) jest
// pomijana, osobno dla kazdej z dwoch ramek.
func TestReplayedFramesAreIgnored(t *testing.T) {
	c := New(testConfig())
	one(t, c.OnFrame(control(base, 3), base))
	one(t, c.OnFrame(lights(base+10*ms, 1, 0, 0, 0), base+10*ms))

	none(t, c.OnFrame(control(base, 0), base+20*ms)) // ten sam czas, inna wartosc: nie przyjmujemy
	none(t, c.OnFrame(lights(base+10*ms, 4, 2, 2, 1), base+20*ms))
	wantStat(t, c, "old_frames", 2)
	wantStat(t, c, "frames_control", 1)
	wantStat(t, c, "frames_lights", 1)
}

// Ramka bez swojego sygnalu jest pomijana (swiatla sa atomowe: czesciowej ramki nie mieszamy).
func TestMissingSignalIsIgnored(t *testing.T) {
	c := New(testConfig())
	none(t, c.OnFrame(frame("Dashboard_Control", 993, base, map[string]float64{"Mode": 0}), base))
	none(t, c.OnFrame(frame("Dashboard_Lights", 994, base, map[string]float64{
		"Headlights": 1, "TurnSignal_Left": 0, "TurnSignal_Right": 0}), base)) // brak Emergency
	wantStat(t, c, "missing_signal", 2)
	wantStat(t, c, "frames_control", 0)
	wantStat(t, c, "frames_lights", 0)

	// Po odrzuconej ramce rdzen nie wie nic: swiatla dalej nieznane.
	if v := one(t, c.OnTick(base)); v.LightsKnown || v.GearFreshness != missing {
		t.Errorf("status = %v, want nothing known", v)
	}
}

// Obce ramki rdzen ignoruje; Frames() zwraca obie nazwy z konfiguracji.
func TestFrames(t *testing.T) {
	c := New(testConfig())
	got := c.Frames()
	if len(got) != 2 || got[0] != "Dashboard_Control" || got[1] != "Dashboard_Lights" {
		t.Errorf("Frames() = %v", got)
	}
	none(t, c.OnFrame(frame("Other", 1, base, map[string]float64{"PRND": 1}), base))
	if c.Name() != "vehiclestatus" {
		t.Errorf("Name() = %q", c.Name())
	}
}

// Brak received_mono_ns (0) znaczy "przyszla teraz": wiek ramki wzgledem nowMono to 0.
func TestZeroReceivedMonoUsesNow(t *testing.T) {
	c := New(testConfig())
	v := one(t, c.OnFrame(control(0, 2), base))
	if v.GearFreshness != fresh || v.Gear != vehicleGrpc.Gear_GEAR_N {
		t.Errorf("status = %v, want N FRESH", v)
	}
	if v.Header.SourceMonoNs != base {
		t.Errorf("source_mono_ns = %d, want %d", v.Header.SourceMonoNs, base)
	}
}

// Rdzen spelnia kontrakty powloki.
var (
	_ core.FrameCore = (*Core)(nil)
	_ core.TickCore  = (*Core)(nil)
)

package display

import (
	"fmt"
	"testing"
	"time"

	batteryGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/battery/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	displayGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/display/v1"
	faultsGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/faults/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

const (
	ms = int64(time.Millisecond)
	s  = int64(time.Second)

	fresh   = commonGrpc.Freshness_FRESHNESS_FRESH
	stale   = commonGrpc.Freshness_FRESHNESS_STALE
	missing = commonGrpc.Freshness_FRESHNESS_MISSING
)

// fakeEnv to core.Env z ustawialnym czasem ostatniej ramki.
type fakeEnv struct{ last int64 }

func (e *fakeEnv) LastFrameMono() int64    { return e.last }
func (e *fakeEnv) FaultSuffixes() []string { return nil }
func (e *fakeEnv) StateDir() string        { return "" }

// harness: rdzen z domyslna konfiguracja, falszywe Env i reczny czas (ns).
type harness struct {
	t    *testing.T
	core *Core
	env  *fakeEnv
	now  int64
}

func newHarness(t *testing.T) *harness {
	env := &fakeEnv{}
	return &harness{t: t, core: New(DefaultConfig(), env), env: env, now: 100 * s}
}

// advance przesuwa czas; frames=true utrzymuje lacze CAN (ramka "przed chwila").
func (h *harness) advance(d time.Duration) { h.now += int64(d) }

// framesFlow ustawia ostatnia ramke na "teraz": lacze CAN zywe.
func (h *harness) framesFlow() { h.env.last = h.now }

// state buduje DisplayState w chwili h.now (bez wplywu na publikowanie).
func (h *harness) state() *displayGrpc.DisplayState { return h.core.build(h.now) }

func speedMsg(valid bool, kmh float64, srcMono int64) *vehicleGrpc.Speed {
	return &vehicleGrpc.Speed{Header: &commonGrpc.Header{SourceMonoNs: srcMono, SourceUnixNs: srcMono + 7}, SpeedKmh: kmh, Valid: valid}
}

func statusMsg(gear commonGrpc.Freshness, lightsKnown bool, srcMono int64) *vehicleGrpc.VehicleStatus {
	return &vehicleGrpc.VehicleStatus{
		Header: &commonGrpc.Header{SourceMonoNs: srcMono, SourceUnixNs: srcMono + 7},
		Gear:   vehicleGrpc.Gear_GEAR_D, GearFreshness: gear,
		Headlights: vehicleGrpc.Headlights_HEADLIGHTS_DAY,
		TurnLeft:   vehicleGrpc.TurnSignal_TURN_SIGNAL_ON, TurnRight: vehicleGrpc.TurnSignal_TURN_SIGNAL_OFF,
		Hazard: true, LightsKnown: lightsKnown,
	}
}

func batteryMsg(stale bool, srcMono int64) *batteryGrpc.BatteryPack {
	soc := 81.5
	return &batteryGrpc.BatteryPack{Header: &commonGrpc.Header{SourceMonoNs: srcMono}, PowerKw: 3.2, SocPct: &soc, Stale: stale}
}

func energyMsg(srcMono int64) *batteryGrpc.EnergyWindow {
	cons := 0.07
	return &batteryGrpc.EnergyWindow{Header: &commonGrpc.Header{SourceMonoNs: srcMono}, AvgPowerKw: 2.5, ConsumptionKwhPerKm: &cons, Coverage: 0.9, IntervalS: 810}
}

func odoMsg(valid bool, publishedMono int64) *vehicleGrpc.Odometer {
	return &vehicleGrpc.Odometer{Header: &commonGrpc.Header{PublishedMonoNs: publishedMono}, TotalKm: 1234.5, Valid: valid}
}

// healthMsg: SystemHealth z can-bridge w danym stanie i wieku ostatniego raportu.
func healthMsg(bridge healthGrpc.HealthState, seenAgeMs uint64, warnings ...*healthGrpc.Warning) *healthGrpc.SystemHealth {
	return &healthGrpc.SystemHealth{
		Overall:  healthGrpc.HealthState_HEALTH_STATE_DEGRADED,
		Services: []*healthGrpc.ServiceSummary{{Service: "can-bridge", State: bridge, LastSeenAgeMs: seenAgeMs}},
		Warnings: warnings,
	}
}

var bridgeOK = healthGrpc.HealthState_HEALTH_STATE_OK

func warn(text string, sev healthGrpc.WarningSeverity) *healthGrpc.Warning {
	return &healthGrpc.Warning{Code: 1, Text: text, SeverityLevel: sev}
}

// Jeden wiersz na kazda komorke tabeli swiezosci z zadania 18 (plus granice progow).
func TestFreshnessTable(t *testing.T) {
	type row struct {
		name  string
		group string
		setup func(h *harness)
		want  commonGrpc.Freshness
	}
	rows := []row{
		// speed
		{"speed/FRESH valid, source age 100 ms", "speed", func(h *harness) { h.core.OnSpeed(speedMsg(true, 50, h.now-100*ms), h.now) }, fresh},
		{"speed/FRESH at the 500 ms limit", "speed", func(h *harness) { h.core.OnSpeed(speedMsg(true, 50, h.now-500*ms), h.now) }, fresh},
		{"speed/STALE source age 501 ms", "speed", func(h *harness) { h.core.OnSpeed(speedMsg(true, 50, h.now-501*ms), h.now) }, stale},
		{"speed/STALE valid=false", "speed", func(h *harness) { h.core.OnSpeed(speedMsg(false, 50, h.now), h.now) }, stale},
		{"speed/STALE ages with time", "speed", func(h *harness) {
			h.core.OnSpeed(speedMsg(true, 50, h.now), h.now)
			h.advance(600 * time.Millisecond)
		}, stale},
		{"speed/MISSING never received", "speed", func(h *harness) {}, missing},
		// gear
		{"gear/FRESH", "gear", func(h *harness) { h.core.OnVehicleStatus(statusMsg(fresh, true, h.now), h.now) }, fresh},
		{"gear/STALE", "gear", func(h *harness) { h.core.OnVehicleStatus(statusMsg(stale, true, h.now), h.now) }, stale},
		{"gear/MISSING vehiclestatus has no gear frame yet", "gear", func(h *harness) { h.core.OnVehicleStatus(statusMsg(missing, false, 0), h.now) }, missing},
		{"gear/MISSING never received", "gear", func(h *harness) {}, missing},
		// lights
		{"lights/FRESH known and link ok", "lights", func(h *harness) {
			h.framesFlow()
			h.core.OnVehicleStatus(statusMsg(fresh, true, h.now), h.now)
		}, fresh},
		{"lights/STALE known, link down (no frame for 1 s)", "lights", func(h *harness) {
			h.env.last = h.now - 1000*ms
			h.core.OnVehicleStatus(statusMsg(fresh, true, h.now), h.now)
		}, stale},
		{"lights/STALE known, no frame ever seen", "lights", func(h *harness) {
			h.core.OnVehicleStatus(statusMsg(fresh, true, h.now), h.now)
		}, stale},
		{"lights/FRESH frame 999 ms ago", "lights", func(h *harness) {
			h.env.last = h.now - 999*ms
			h.core.OnVehicleStatus(statusMsg(fresh, true, h.now), h.now)
		}, fresh},
		{"lights/MISSING !lights_known", "lights", func(h *harness) {
			h.framesFlow()
			h.core.OnVehicleStatus(statusMsg(fresh, false, h.now), h.now)
		}, missing},
		{"lights/MISSING never received", "lights", func(h *harness) { h.framesFlow() }, missing},
		// battery
		{"battery/FRESH", "battery", func(h *harness) { h.core.OnBattery(batteryMsg(false, h.now-2900*ms), h.now) }, fresh},
		{"battery/FRESH at the 3 s limit", "battery", func(h *harness) { h.core.OnBattery(batteryMsg(false, h.now-3*s), h.now) }, fresh},
		{"battery/STALE stale=true", "battery", func(h *harness) { h.core.OnBattery(batteryMsg(true, h.now), h.now) }, stale},
		{"battery/STALE source age > 3 s", "battery", func(h *harness) { h.core.OnBattery(batteryMsg(false, h.now-3*s-ms), h.now) }, stale},
		{"battery/MISSING never received", "battery", func(h *harness) {}, missing},
		// energy
		{"energy/FRESH", "energy", func(h *harness) { h.core.OnEnergy(energyMsg(h.now-14*s), h.now) }, fresh},
		{"energy/FRESH at the 15 s limit", "energy", func(h *harness) { h.core.OnEnergy(energyMsg(h.now-15*s), h.now) }, fresh},
		{"energy/STALE source age > 15 s", "energy", func(h *harness) { h.core.OnEnergy(energyMsg(h.now-15*s-ms), h.now) }, stale},
		{"energy/MISSING never received", "energy", func(h *harness) {}, missing},
		// odometer
		{"odometer/FRESH valid, published 1 s ago", "odometer", func(h *harness) { h.core.OnOdometer(odoMsg(true, h.now-s), h.now) }, fresh},
		{"odometer/FRESH at the 3 s limit", "odometer", func(h *harness) { h.core.OnOdometer(odoMsg(true, h.now-3*s), h.now) }, fresh},
		{"odometer/STALE published > 3 s ago", "odometer", func(h *harness) { h.core.OnOdometer(odoMsg(true, h.now-3*s-ms), h.now) }, stale},
		{"odometer/MISSING valid=false", "odometer", func(h *harness) { h.core.OnOdometer(odoMsg(false, h.now), h.now) }, missing},
		{"odometer/MISSING never received", "odometer", func(h *harness) {}, missing},
		// system
		{"system/FRESH just received", "system", func(h *harness) { h.core.OnHealth(healthMsg(bridgeOK, 0), h.now) }, fresh},
		{"system/FRESH received 3 s ago", "system", func(h *harness) {
			h.core.OnHealth(healthMsg(bridgeOK, 0), h.now)
			h.advance(3 * time.Second)
		}, fresh},
		{"system/STALE received 3.001 s ago", "system", func(h *harness) {
			h.core.OnHealth(healthMsg(bridgeOK, 0), h.now)
			h.advance(3*time.Second + time.Millisecond)
		}, stale},
		{"system/MISSING never received", "system", func(h *harness) {}, missing},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			h := newHarness(t)
			r.setup(h)
			d := h.state()
			var got commonGrpc.Freshness
			switch r.group {
			case "speed":
				got = d.GetSpeed().GetFreshness()
			case "gear":
				got = d.GetGearFreshness()
			case "lights":
				got = d.GetLights().GetFreshness()
			case "battery":
				got = d.GetBattery().GetFreshness()
			case "energy":
				got = d.GetEnergy().GetFreshness()
			case "odometer":
				got = d.GetOdometer().GetFreshness()
			case "system":
				got = d.GetSystem().GetFreshness()
			}
			if got != r.want {
				t.Errorf("%s freshness = %v, want %v", r.group, got, r.want)
			}
		})
	}
}

// Brak wiadomosci => wszystko MISSING, wartosci zerowe, brak zrodla.
func TestInitialStateIsAllMissing(t *testing.T) {
	h := newHarness(t)
	d := h.state()
	for name, got := range map[string]commonGrpc.Freshness{
		"speed": d.Speed.Freshness, "gear": d.GearFreshness, "lights": d.Lights.Freshness, "battery": d.Battery.Freshness,
		"energy": d.Energy.Freshness, "odometer": d.Odometer.Freshness, "system": d.System.Freshness,
	} {
		if got != missing {
			t.Errorf("%s = %v, want MISSING", name, got)
		}
	}
	if d.System.DataLinkOk || d.Faults.TotalActive != 0 || len(d.Faults.Top) != 0 || d.Faults.MaxFaultsShown != 4 {
		t.Errorf("unexpected initial state: %v", d)
	}
	if d.Header.GetSourceMonoNs() != 0 || d.Header.GetSourceUnixNs() != 0 {
		t.Errorf("source = %v, want none", d.Header)
	}
}

// Wartosci grup przechodza 1:1, takze po zestarzeniu (ekran pokazuje ostatnia wartosc).
func TestValuesAreCopied(t *testing.T) {
	h := newHarness(t)
	h.framesFlow()
	h.core.OnSpeed(speedMsg(true, 42.5, h.now), h.now)
	h.core.OnVehicleStatus(statusMsg(fresh, true, h.now), h.now)
	h.core.OnBattery(batteryMsg(false, h.now), h.now)
	h.core.OnEnergy(energyMsg(h.now), h.now)
	h.core.OnOdometer(odoMsg(true, h.now), h.now)
	h.core.OnHealth(healthMsg(bridgeOK, 0), h.now)
	check := func(label string) {
		d := h.state()
		if d.Speed.SpeedKmh != 42.5 {
			t.Errorf("%s: speed = %v", label, d.Speed.SpeedKmh)
		}
		if d.Gear != vehicleGrpc.Gear_GEAR_D {
			t.Errorf("%s: gear = %v", label, d.Gear)
		}
		l := d.Lights
		if l.Headlights != vehicleGrpc.Headlights_HEADLIGHTS_DAY || l.TurnLeft != vehicleGrpc.TurnSignal_TURN_SIGNAL_ON ||
			l.TurnRight != vehicleGrpc.TurnSignal_TURN_SIGNAL_OFF || !l.Hazard {
			t.Errorf("%s: lights = %v", label, l)
		}
		if b := d.Battery; b.PowerKw != 3.2 || b.SocPct == nil || *b.SocPct != 81.5 || b.Stale {
			t.Errorf("%s: battery = %v", label, b)
		}
		if e := d.Energy; e.AvgPowerKw != 2.5 || e.ConsumptionKwhPerKm == nil || *e.ConsumptionKwhPerKm != 0.07 || e.Coverage != 0.9 || e.IntervalS != 810 {
			t.Errorf("%s: energy = %v", label, e)
		}
		if o := d.Odometer; o.TotalKm != 1234.5 || !o.Valid {
			t.Errorf("%s: odometer = %v", label, o)
		}
		if d.System.Overall != healthGrpc.HealthState_HEALTH_STATE_DEGRADED {
			t.Errorf("%s: overall = %v", label, d.System.Overall)
		}
	}
	check("fresh")
	h.advance(20 * time.Second) // wszystko STALE
	check("aged")
	if d := h.state(); d.Speed.Freshness != stale || d.Energy.Freshness != stale || d.System.Freshness != stale {
		t.Errorf("aged state not STALE: %v", d)
	}
}

// Opcjonalne pola (soc_pct, consumption) zostaja nieustawione, gdy ich nie ma w zrodle.
func TestOptionalFieldsStayUnset(t *testing.T) {
	h := newHarness(t)
	h.core.OnBattery(&batteryGrpc.BatteryPack{Header: &commonGrpc.Header{SourceMonoNs: h.now}, PowerKw: -1}, h.now)
	h.core.OnEnergy(&batteryGrpc.EnergyWindow{Header: &commonGrpc.Header{SourceMonoNs: h.now}}, h.now)
	d := h.state()
	if d.Battery.SocPct != nil || d.Energy.ConsumptionKwhPerKm != nil {
		t.Errorf("optional fields set: battery %v, energy %v", d.Battery, d.Energy)
	}
}

// Swiatla bez lights_known nie niosa wartosci (pola z VehicleStatus bylyby zgadywaniem).
func TestLightsValuesOnlyWhenKnown(t *testing.T) {
	h := newHarness(t)
	h.framesFlow()
	h.core.OnVehicleStatus(statusMsg(fresh, false, h.now), h.now)
	l := h.state().Lights
	if l.Headlights != 0 || l.TurnLeft != 0 || l.TurnRight != 0 || l.Hazard {
		t.Errorf("lights carry values while unknown: %v", l)
	}
}

// Brak lacza zbija tylko swiatla; bieg, predkosc i reszta zyja dalej.
func TestDataLinkOnlyAffectsLights(t *testing.T) {
	h := newHarness(t)
	h.core.OnSpeed(speedMsg(true, 10, h.now), h.now)
	h.core.OnVehicleStatus(statusMsg(fresh, true, h.now), h.now) // brak ramek w Env
	d := h.state()
	if d.Lights.Freshness != stale || d.System.DataLinkOk {
		t.Errorf("lights = %v, data_link_ok = %v; want STALE, false", d.Lights.Freshness, d.System.DataLinkOk)
	}
	if d.Speed.Freshness != fresh || d.GearFreshness != fresh {
		t.Errorf("speed %v, gear %v; want FRESH", d.Speed.Freshness, d.GearFreshness)
	}
}

// data_link_ok: tabela zrodel (health-monitor + ramki lokalne).
func TestDataLinkOK(t *testing.T) {
	st := healthGrpc.HealthState_HEALTH_STATE_DEGRADED
	for _, tc := range []struct {
		name      string
		health    *healthGrpc.SystemHealth // nil = health-monitor nigdy sie nie polaczyl
		healthAge time.Duration            // wiek SystemHealth w chwili oceny
		frameAge  time.Duration            // wiek ostatniej ramki; <0 = zadnej
		want      bool
	}{
		{"no health, frames flow (fallback)", nil, 0, 100 * time.Millisecond, true},
		{"no health, no frame ever", nil, 0, -1, false},
		{"no health, last frame 1 s ago", nil, 0, time.Second, false},
		{"no health, last frame 999 ms ago", nil, 0, 999 * time.Millisecond, true},
		{"health ok, frames flow", healthMsg(bridgeOK, 300), 200 * time.Millisecond, 100 * time.Millisecond, true},
		{"health ok but frames stopped", healthMsg(bridgeOK, 300), 200 * time.Millisecond, 1500 * time.Millisecond, false},
		{"health: can-bridge DEGRADED", healthMsg(st, 300), 200 * time.Millisecond, 100 * time.Millisecond, false},
		{"health: can-bridge OFFLINE", healthMsg(healthGrpc.HealthState_HEALTH_STATE_OFFLINE, 5000), 0, 100 * time.Millisecond, false},
		{"health: can-bridge report older than 2 s", healthMsg(bridgeOK, 2001), 0, 100 * time.Millisecond, false},
		{"health: can-bridge report 2 s old", healthMsg(bridgeOK, 2000), 0, 100 * time.Millisecond, true},
		{"health without can-bridge", &healthGrpc.SystemHealth{}, 0, 100 * time.Millisecond, false},
		{"health stale (4 s) falls back to frames", healthMsg(st, 300), 4 * time.Second, 100 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			if tc.health != nil {
				h.core.OnHealth(tc.health, h.now)
				h.advance(tc.healthAge)
			}
			if tc.frameAge >= 0 {
				h.env.last = h.now - int64(tc.frameAge)
			}
			if got := h.state().System.DataLinkOk; got != tc.want {
				t.Errorf("data_link_ok = %v, want %v", got, tc.want)
			}
		})
	}
}

// health-monitor nigdy nie polaczony: system MISSING, a swiatla FRESH dopoki ramki plyna;
// gdy ramki ustana, swiatla robia sie STALE.
func TestNoHealthMonitorLightsFollowFrames(t *testing.T) {
	h := newHarness(t)
	h.framesFlow()
	h.core.OnVehicleStatus(statusMsg(fresh, true, h.now), h.now)
	for i := 0; i < 40; i++ { // 2 s z ramkami co tick
		h.advance(50 * time.Millisecond)
		h.framesFlow()
		d := h.state()
		if d.System.Freshness != missing || d.Lights.Freshness != fresh || !d.System.DataLinkOk {
			t.Fatalf("t+%d ms: system %v, lights %v, link %v", (i+1)*50, d.System.Freshness, d.Lights.Freshness, d.System.DataLinkOk)
		}
	}
	h.advance(time.Second) // bez ramek
	if d := h.state(); d.System.Freshness != missing || d.Lights.Freshness != stale || d.System.DataLinkOk {
		t.Errorf("after frames stopped: system %v, lights %v, link %v", d.System.Freshness, d.Lights.Freshness, d.System.DataLinkOk)
	}
}

// Z health-monitor, ktory mowi, ze can-bridge nie jest OK, swiatla sa STALE mimo ramek.
func TestHealthBridgeNotOKDimsLights(t *testing.T) {
	h := newHarness(t)
	h.framesFlow()
	h.core.OnVehicleStatus(statusMsg(fresh, true, h.now), h.now)
	h.core.OnHealth(healthMsg(healthGrpc.HealthState_HEALTH_STATE_DEGRADED, 100), h.now)
	if d := h.state(); d.Lights.Freshness != stale || d.System.Freshness != fresh {
		t.Errorf("lights %v, system %v; want STALE, FRESH", d.Lights.Freshness, d.System.Freshness)
	}
}

// Usterki: 6 aktywnych => top ma 4 najnowsze (kolejnosc z rdzenia usterek), total_active=6.
func TestFaultsTopNewest(t *testing.T) {
	h := newHarness(t)
	var fl []*faultsGrpc.Fault
	for i := 6; i >= 1; i-- { // od najnowszej, jak w ActiveFaults
		fl = append(fl, &faultsGrpc.Fault{Node: fmt.Sprintf("n%d", i), Code: uint32(i), RaisedUnixNs: int64(i)})
	}
	h.core.OnFaults(&faultsGrpc.ActiveFaults{Faults: fl}, h.now)
	f := h.state().Faults
	if f.TotalActive != 6 || f.MaxFaultsShown != 4 || len(f.Top) != 4 {
		t.Fatalf("faults = total %d, max %d, top %d", f.TotalActive, f.MaxFaultsShown, len(f.Top))
	}
	for i, want := range []uint32{6, 5, 4, 3} {
		if f.Top[i].Code != want {
			t.Errorf("top[%d].code = %d, want %d", i, f.Top[i].Code, want)
		}
	}
}

func TestFaultsFewerThanMaxAndCleared(t *testing.T) {
	h := newHarness(t)
	h.core.OnFaults(&faultsGrpc.ActiveFaults{Faults: []*faultsGrpc.Fault{{Code: 1}, {Code: 2}}}, h.now)
	if f := h.state().Faults; f.TotalActive != 2 || len(f.Top) != 2 {
		t.Errorf("2 faults: total %d, top %d", f.TotalActive, len(f.Top))
	}
	h.core.OnFaults(&faultsGrpc.ActiveFaults{}, h.now)
	if f := h.state().Faults; f.TotalActive != 0 || len(f.Top) != 0 {
		t.Errorf("cleared: total %d, top %d", f.TotalActive, len(f.Top))
	}
}

// Liczby -display-max-* sa respektowane.
func TestMaxFaultsAndWarningsConfigurable(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxFaults, cfg.MaxWarnings = 2, 1
	c := New(cfg, &fakeEnv{})
	c.OnFaults(&faultsGrpc.ActiveFaults{Faults: []*faultsGrpc.Fault{{Code: 1}, {Code: 2}, {Code: 3}}}, 100*s)
	c.OnHealth(healthMsg(bridgeOK, 0, warn("a", healthGrpc.WarningSeverity_WARNING_SEVERITY_DEGRADED), warn("b", healthGrpc.WarningSeverity_WARNING_SEVERITY_DEGRADED)), 100*s)
	d := c.build(100 * s)
	if d.Faults.TotalActive != 3 || len(d.Faults.Top) != 2 || d.Faults.MaxFaultsShown != 2 {
		t.Errorf("faults = %v", d.Faults)
	}
	if len(d.System.Warnings) != 1 {
		t.Errorf("warnings = %v, want 1", d.System.Warnings)
	}
}

// Ostrzezenia: 5 => 3 pokazane, FAILED przed DEGRADED (wg severity_level); puste teksty
// (metryki) sie nie licza; przy rownej wadze kolejnosc z health-monitor.
func TestWarningsWorstFirstMaxThree(t *testing.T) {
	deg, fail, info := healthGrpc.WarningSeverity_WARNING_SEVERITY_DEGRADED, healthGrpc.WarningSeverity_WARNING_SEVERITY_FAILED, healthGrpc.WarningSeverity_WARNING_SEVERITY_INFO
	h := newHarness(t)
	h.core.OnHealth(healthMsg(bridgeOK, 0,
		warn("deg1", deg),
		warn("", fail), // bez tekstu: nie dla kierowcy
		warn("info", info),
		warn("fail1", fail),
		warn("deg2", deg),
		warn("fail2", fail),
	), h.now)
	got := h.state().System.Warnings
	want := []string{"fail1", "fail2", "deg1"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("warnings = %v, want %v", got, want)
	}
}

func TestWarningsFiveBecomeThree(t *testing.T) {
	deg, fail := healthGrpc.WarningSeverity_WARNING_SEVERITY_DEGRADED, healthGrpc.WarningSeverity_WARNING_SEVERITY_FAILED
	h := newHarness(t)
	h.core.OnHealth(healthMsg(bridgeOK, 0,
		warn("d1", deg), warn("d2", deg), warn("d3", deg), warn("f1", fail), warn("d4", deg)), h.now)
	got := h.state().System.Warnings
	if len(got) != 3 || got[0] != "f1" || got[1] != "d1" || got[2] != "d2" {
		t.Errorf("warnings = %v, want [f1 d1 d2]", got)
	}
}

func TestNoWarningsGivesEmptyList(t *testing.T) {
	h := newHarness(t)
	h.core.OnHealth(healthMsg(bridgeOK, 0), h.now)
	if w := h.state().System.Warnings; len(w) != 0 {
		t.Errorf("warnings = %v, want none", w)
	}
}

// header.source_* = najnowsze zrodlo sposrod grup FRESH (razem z czasem sciennym).
func TestHeaderSourceIsNewestFreshGroup(t *testing.T) {
	h := newHarness(t)
	h.framesFlow()
	h.core.OnSpeed(speedMsg(true, 1, h.now-300*ms), h.now)              // FRESH, starsze
	h.core.OnVehicleStatus(statusMsg(fresh, true, h.now-100*ms), h.now) // FRESH, najnowsze
	h.core.OnBattery(batteryMsg(true, h.now-10*ms), h.now)              // STALE (stale=true): nie liczy sie, choc nowsze
	d := h.state()
	if d.Header.SourceMonoNs != h.now-100*ms || d.Header.SourceUnixNs != h.now-100*ms+7 {
		t.Errorf("source = %v, want mono %d unix %d", d.Header, h.now-100*ms, h.now-100*ms+7)
	}
	// po zestarzeniu statusu (bieg STALE) najnowszym FRESH zrodlem jest to, co zostalo
	h.core.OnVehicleStatus(statusMsg(stale, false, h.now-100*ms), h.now)
	if got := h.state().Header.SourceMonoNs; got != h.now-300*ms {
		t.Errorf("source after gear stale = %d, want speed's %d", got, h.now-300*ms)
	}
}

func TestOutputIsDisplayState(t *testing.T) {
	h := newHarness(t)
	outs := h.core.OnTick(h.now)
	if len(outs) != 1 || outs[0].GetDisplay() == nil {
		t.Fatalf("first tick outputs = %v, want one DisplayState", outs)
	}
	if outs[0].GetDisplay().Faults.MaxFaultsShown != 4 {
		t.Errorf("max_faults_shown = %d", outs[0].GetDisplay().Faults.MaxFaultsShown)
	}
}

// --- publikowanie ---

// publishes liczy publikacje w zwroconych wyjsciach.
func publishes(outs []core.Output) int { return len(outs) }

// 100 zmian w 30 ms => dokladnie 1 publikacja (pierwsza, natychmiastowa), potem 1 po >= 33 ms.
func TestCoalescing100ChangesIn30ms(t *testing.T) {
	h := newHarness(t)
	total := 0
	for i := 0; i < 100; i++ {
		now := h.now + int64(i)*30*ms/99 // rowno rozlozone w [0, 30 ms]
		total += publishes(h.core.OnSpeed(speedMsg(true, float64(i), now), now))
	}
	if total != 1 {
		t.Fatalf("publishes within 30 ms = %d, want exactly 1", total)
	}
	if got := h.core.Stats()["coalesced"]; got != 99 {
		t.Errorf("coalesced = %d, want 99", got)
	}
	// tick tuz przed 33 ms od publikacji: nic
	if outs := h.core.OnTick(h.now + 32*ms); len(outs) != 0 {
		t.Errorf("tick at 32 ms published %d states", len(outs))
	}
	// pierwszy tick po 33 ms: dokladnie jedna publikacja z ostatnia wartoscia
	outs := h.core.OnTick(h.now + 33*ms)
	if len(outs) != 1 {
		t.Fatalf("tick at 33 ms published %d states, want 1", len(outs))
	}
	if got := outs[0].GetDisplay().Speed.SpeedKmh; got != 99 {
		t.Errorf("published speed = %v, want the last value 99", got)
	}
	// i nic wiecej, gdy nic sie nie zmienilo
	if outs := h.core.OnTick(h.now + 66*ms); len(outs) != 0 {
		t.Errorf("tick at 66 ms published %d states with no change", len(outs))
	}
	if got := h.core.Stats()["published"]; got != 2 {
		t.Errorf("published = %d, want 2", got)
	}
}

// Zmiana po przerwie dluzszej niz min_interval idzie od razu; w srodku okna czeka.
func TestChangePublishesImmediatelyWhenIntervalElapsed(t *testing.T) {
	h := newHarness(t)
	h.core.OnTick(h.now) // publikacja poczatkowa
	if outs := h.core.OnSpeed(speedMsg(true, 1, h.now+10*ms), h.now+10*ms); len(outs) != 0 {
		t.Errorf("change at 10 ms published %d states, want 0 (min interval)", len(outs))
	}
	if outs := h.core.OnSpeed(speedMsg(true, 2, h.now+40*ms), h.now+40*ms); len(outs) != 1 {
		t.Errorf("change at 40 ms published %d states, want 1", len(outs))
	}
}

// Bez wejsc przez 2 s: >= 4 heartbeaty (tick co 25 ms, max_interval 500 ms).
func TestHeartbeatWithoutInputs(t *testing.T) {
	h := newHarness(t)
	n := 0
	var times []int64
	for t0 := h.now; t0 <= h.now+2*s; t0 += 25 * ms {
		if outs := h.core.OnTick(t0); len(outs) > 0 {
			n += len(outs)
			times = append(times, t0-h.now)
		}
	}
	if n < 4 {
		t.Fatalf("publishes in 2 s without inputs = %d (%v ms), want >= 4", n, times)
	}
	for i := 1; i < len(times); i++ {
		if gap := times[i] - times[i-1]; gap > 500*ms+25*ms {
			t.Errorf("gap between heartbeats = %d ms, want <= 525", gap/ms)
		}
	}
}

// Uplyw czasu zmienia swiezosc: publikacja przy przekroczeniu progu, bez czekania na heartbeat.
func TestTickPublishesFreshnessChange(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxInterval = 10 * time.Second // heartbeat nie przeszkadza
	h := &harness{t: t, env: &fakeEnv{}, now: 100 * s}
	h.core = New(cfg, h.env)
	h.core.OnSpeed(speedMsg(true, 30, h.now), h.now) // pierwsza publikacja
	var changedAt int64
	for dt := int64(25 * ms); dt <= 2*s; dt += 25 * ms {
		if outs := h.core.OnTick(h.now + dt); len(outs) > 0 {
			d := outs[0].GetDisplay()
			if d.Speed.Freshness != stale {
				t.Fatalf("published at +%d ms with speed %v, want STALE", dt/ms, d.Speed.Freshness)
			}
			changedAt = dt
			break
		}
	}
	if changedAt < 500*ms || changedAt > 550*ms {
		t.Errorf("STALE published at +%d ms, want within one tick after 500 ms", changedAt/ms)
	}
}

// Utrata lacza CAN (brak ramek > 1 s) tez jest zmiana: swiatla STALE publikowane na ticku.
func TestTickPublishesDataLinkLoss(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxInterval = 10 * time.Second
	env := &fakeEnv{last: 100 * s}
	c := New(cfg, env)
	c.OnVehicleStatus(statusMsg(fresh, true, 100*s), 100*s)
	published := false
	for dt := int64(25 * ms); dt <= 2*s && !published; dt += 25 * ms {
		for _, o := range c.OnTick(100*s + dt) {
			published = true
			if o.GetDisplay().Lights.Freshness != stale || o.GetDisplay().System.DataLinkOk {
				t.Errorf("published at +%d ms: lights %v link %v", dt/ms, o.GetDisplay().Lights.Freshness, o.GetDisplay().System.DataLinkOk)
			}
		}
	}
	if !published {
		t.Error("loss of the CAN link did not produce a publication")
	}
}

func TestEveryConsumerMarksDirty(t *testing.T) {
	for name, in := range map[string]func(c *Core, now int64) []core.Output{
		"speed":    func(c *Core, now int64) []core.Output { return c.OnSpeed(speedMsg(true, 1, now), now) },
		"status":   func(c *Core, now int64) []core.Output { return c.OnVehicleStatus(statusMsg(fresh, true, now), now) },
		"battery":  func(c *Core, now int64) []core.Output { return c.OnBattery(batteryMsg(false, now), now) },
		"energy":   func(c *Core, now int64) []core.Output { return c.OnEnergy(energyMsg(now), now) },
		"odometer": func(c *Core, now int64) []core.Output { return c.OnOdometer(odoMsg(true, now), now) },
		"faults":   func(c *Core, now int64) []core.Output { return c.OnFaults(&faultsGrpc.ActiveFaults{}, now) },
		"health":   func(c *Core, now int64) []core.Output { return c.OnHealth(healthMsg(bridgeOK, 0), now) },
	} {
		t.Run(name, func(t *testing.T) {
			c := New(DefaultConfig(), &fakeEnv{})
			c.OnTick(100 * s) // publikacja poczatkowa
			if outs := in(c, 100*s+10*ms); len(outs) != 0 {
				t.Fatalf("published inside min interval")
			}
			if outs := c.OnTick(100*s + 40*ms); len(outs) != 1 {
				t.Errorf("tick after min interval published %d states, want 1 (input was lost)", len(outs))
			}
		})
	}
}

func TestNilInputsAreIgnored(t *testing.T) {
	c := New(DefaultConfig(), &fakeEnv{})
	for _, outs := range [][]core.Output{
		c.OnSpeed(nil, 1), c.OnVehicleStatus(nil, 1), c.OnBattery(nil, 1), c.OnEnergy(nil, 1),
		c.OnOdometer(nil, 1), c.OnFaults(nil, 1), c.OnHealth(nil, 1),
	} {
		if outs != nil {
			t.Errorf("nil input produced %v", outs)
		}
	}
	if st := c.Stats(); st["published"] != 0 || st["coalesced"] != 0 {
		t.Errorf("stats = %v", st)
	}
}

// Brak Env (nil) nie panikuje: brak ramek.
func TestNilEnv(t *testing.T) {
	c := New(DefaultConfig(), nil)
	if c.build(100 * s).System.DataLinkOk {
		t.Error("data_link_ok with no env")
	}
}

func TestStatsKeys(t *testing.T) {
	c := New(DefaultConfig(), &fakeEnv{})
	st := c.Stats()
	if _, ok := st["published"]; !ok {
		t.Error("no published counter")
	}
	if _, ok := st["coalesced"]; !ok {
		t.Error("no coalesced counter")
	}
	if c.Name() != "display" {
		t.Errorf("Name = %q", c.Name())
	}
}

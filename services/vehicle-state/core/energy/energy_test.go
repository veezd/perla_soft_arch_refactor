package energy

import (
	"math"
	"strings"
	"testing"
	"time"

	batteryGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/battery/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

const sec = int64(time.Second)

// Brak testow energii w rpi_utilities/tools/tests/tests.py (jest tam tylko symulator ramek), wiec
// przypadki z tabeli zadania 15 sa napisane od zera. Czas jest reczny: argument nowMono jest
// nieuzywany, wiec wszedzie przekazujemy wartosc, ktora zepsulaby wynik, gdyby rdzen jej uzywal.
const bogusNow = int64(-1)

// testConfig: okres publikacji 1 s przy probkach co 1 s = wyjscie przy kazdej probce.
func testConfig() Config {
	return Config{Interval: 900 * time.Second, ReportPeriod: time.Second, MaxGap: 5 * time.Second, MinDistanceKm: 0.01}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// pack buduje BatteryPack z moca w kW; t to header.source_mono_ns w sekundach.
func pack(tSec float64, kw float64) *batteryGrpc.BatteryPack {
	mono := int64(tSec * float64(sec))
	return &batteryGrpc.BatteryPack{
		Header:  &commonGrpc.Header{SourceMonoNs: mono, SourceUnixNs: 1_700_000_000_000_000_000 + mono},
		PowerKw: kw,
	}
}

func odo(km float64, valid bool) *vehicleGrpc.Odometer {
	return &vehicleGrpc.Odometer{TotalKm: km, Valid: valid}
}

// window zwraca jedyne EnergyWindow z wyjsc (albo nil, gdy wyjsc nie ma).
func window(t *testing.T, outs []core.Output) *batteryGrpc.EnergyWindow {
	t.Helper()
	switch len(outs) {
	case 0:
		return nil
	case 1:
		w := outs[0].GetEnergy()
		if w == nil {
			t.Fatalf("output is not an EnergyWindow: %v", outs[0])
		}
		return w
	}
	t.Fatalf("outputs = %d, want at most 1", len(outs))
	return nil
}

// feed podaje probki co step sekund od from do to wlacznie (moc z kwAt, przebieg z kmAt, jesli
// niepusty) i zwraca ostatnie niepuste okno.
func feed(t *testing.T, c *Core, from, to, step float64, kwAt func(float64) float64, kmAt func(float64) float64) *batteryGrpc.EnergyWindow {
	t.Helper()
	var last *batteryGrpc.EnergyWindow
	for ts := from; ts <= to+1e-9; ts += step {
		if kmAt != nil {
			c.OnOdometer(odo(kmAt(ts), true), bogusNow)
		}
		if w := window(t, c.OnBattery(pack(ts, kwAt(ts)), bogusNow)); w != nil {
			last = w
		}
	}
	return last
}

func constKw(kw float64) func(float64) float64 { return func(float64) float64 { return kw } }

func wantNear(t *testing.T, what string, got, want float64) {
	t.Helper()
	if !near(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// 1: stala moc 2 kW przez 20 min, probki co 1 s: okno pelne, 15 min = 0.5 kWh.
func TestConstantPowerFullWindow(t *testing.T) {
	c := New(testConfig())
	w := feed(t, c, 0, 1200, 1, constKw(2), nil)
	wantNear(t, "avg_power_kw", w.GetAvgPowerKw(), 2)
	wantNear(t, "coverage", w.GetCoverage(), 1)
	wantNear(t, "energy_kwh", w.GetEnergyKwh(), 0.5)
	wantNear(t, "interval_s", w.GetIntervalS(), 900)
	if w.ConsumptionKwhPerKm != nil {
		t.Errorf("consumption = %v, want unset (no distance)", *w.ConsumptionKwhPerKm)
	}
	if got := w.GetHeader().GetSourceMonoNs(); got != 1200*sec {
		t.Errorf("header.source_mono_ns = %d, want %d (last accepted sample)", got, 1200*sec)
	}
	if got := w.GetHeader().GetSourceUnixNs(); got != 1_700_000_000_000_000_000+1200*sec {
		t.Errorf("header.source_unix_ns = %d, want the one of the last accepted sample", got)
	}
	// Historia jest przycinana: okno 900 s przy probkach co 1 s to ~901 wpisow, nie 1201.
	if n := len(c.history); n != 901 {
		t.Errorf("history length = %d, want 901 (window + 1 reference entry)", n)
	}
}

// 2: tylko pierwsze 60 s: srednia z tego, co jest, coverage = 60/900.
func TestPartialWindowCoverage(t *testing.T) {
	c := New(testConfig())
	w := feed(t, c, 0, 60, 1, constKw(2), nil)
	wantNear(t, "avg_power_kw", w.GetAvgPowerKw(), 2)
	wantNear(t, "coverage", w.GetCoverage(), 60.0/900)
	wantNear(t, "energy_kwh", w.GetEnergyKwh(), 2.0*60/3600)
}

// Pierwsza probka tylko wyznacza punkt odniesienia (brak wyjscia); okno powstaje od drugiej.
func TestFirstSampleOnlyReference(t *testing.T) {
	c := New(testConfig())
	if outs := c.OnBattery(pack(10, 2), bogusNow); len(outs) != 0 {
		t.Fatalf("first sample produced %d outputs", len(outs))
	}
	w := window(t, c.OnBattery(pack(11, 2), bogusNow))
	if w == nil {
		t.Fatal("second sample produced no output")
	}
	wantNear(t, "coverage", w.GetCoverage(), 1.0/900)
}

// 3: skok obciazenia 1 -> 3 kW w t = 10 min, odczyt w t = 20 min. Probka t=600 ma juz 3 kW, wiec
// trapez 599..600 wnosi 2000 J. Okno [300, 1200] s: 299 s * 1 kW + 2000 J + 600 s * 3 kW.
func TestLoadStepInterpolatedWindow(t *testing.T) {
	step := func(ts float64) float64 {
		if ts >= 600 {
			return 3
		}
		return 1
	}
	t.Run("window edge on a sample", func(t *testing.T) {
		c := New(testConfig())
		w := feed(t, c, 0, 1200, 1, step, nil)
		energyJ := 299*1000.0 + 2000 + 600*3000
		wantNear(t, "avg_power_kw", w.GetAvgPowerKw(), energyJ/900/1000)
		wantNear(t, "energy_kwh", w.GetEnergyKwh(), energyJ/3.6e6)
		wantNear(t, "coverage", w.GetCoverage(), 1)
	})
	// Interwal 900.5 s: krawedz okna (299.5 s) wypada w polowie przedzialu 299..300, w ktorym
	// moc jest stala 1 kW; interpolacja liniowa sum daje dokladnie polowe jego energii (500 J),
	// bez niej okno objeloby 1 s za duzo albo za malo.
	t.Run("window edge between samples", func(t *testing.T) {
		cfg := testConfig()
		cfg.Interval = 900500 * time.Millisecond
		c := New(cfg)
		w := feed(t, c, 0, 1200, 1, step, nil)
		energyJ := 299.5*1000.0 + 2000 + 600*3000
		wantNear(t, "avg_power_kw", w.GetAvgPowerKw(), energyJ/900.5/1000)
		wantNear(t, "energy_kwh", w.GetEnergyKwh(), energyJ/3.6e6)
		wantNear(t, "coverage", w.GetCoverage(), 1)
	})
	// Krawedz w przedziale ze skokiem (299..300: 1 -> 3 kW, 2000 J): sumy narastaja liniowo, wiec
	// polowa przedzialu to 1000 J (dokladne calkowanie liniowo zmieniajacej sie mocy dalaby inny wynik): tak
	// liczy energy.py.
	t.Run("window edge inside the step segment", func(t *testing.T) {
		cfg := testConfig()
		cfg.Interval = 900500 * time.Millisecond
		c := New(cfg)
		stepAt300 := func(ts float64) float64 {
			if ts >= 300 {
				return 3
			}
			return 1
		}
		w := feed(t, c, 0, 1200, 1, stepAt300, nil)
		energyJ := 0.5*2000 + 900*3000.0
		wantNear(t, "avg_power_kw", w.GetAvgPowerKw(), energyJ/900.5/1000)
	})
}

// 4: przerwa 10 s (> max_gap) jest wycieta: energia, czas i dystans nie rosna, gaps=1.
func TestGapIsCutOut(t *testing.T) {
	c := New(testConfig())
	km := func(ts float64) float64 { return 1000 + ts/120 } // 30 km/h
	feed(t, c, 0, 100, 1, constKw(2), km)
	// 100 -> 110 bez probek (10 s), potem dalej od 110.
	w := feed(t, c, 110, 200, 1, constKw(2), km)
	if got := c.Stats()["gaps"]; got != 1 {
		t.Errorf("gaps = %d, want 1", got)
	}
	// Pokryte: 100 s przed przerwa + 90 s po niej = 190 s z 200 s uplyniecia.
	wantNear(t, "coverage", w.GetCoverage(), 190.0/900)
	wantNear(t, "energy_kwh", w.GetEnergyKwh(), 2.0*190/3600)
	wantNear(t, "avg_power_kw", w.GetAvgPowerKw(), 2) // dzielone przez czas pokryty, nie nominalny
	// Dystans z przerwy (10 s * 30 km/h) nie jest doliczony.
	wantNear(t, "distance_km", w.GetDistanceKm(), 190.0/120)
	if w.ConsumptionKwhPerKm == nil {
		t.Fatal("consumption unset")
	}
	wantNear(t, "consumption", *w.ConsumptionKwhPerKm, (2.0*190/3600)/(190.0/120))
}

// 5: przerwa 4 s (< max_gap) jest calkowana jak zwykly przedzial; dokladnie max_gap tez.
func TestShortGapIsIntegrated(t *testing.T) {
	for _, gap := range []float64{4, 5} {
		c := New(testConfig())
		feed(t, c, 0, 10, 1, constKw(2), nil)
		w := feed(t, c, 10+gap, 10+gap, 1, constKw(2), nil)
		if w == nil {
			t.Fatalf("gap %v: no output", gap)
		}
		if got := c.Stats()["gaps"]; got != 0 {
			t.Errorf("gap %v: gaps = %d, want 0", gap, got)
		}
		wantNear(t, "coverage", w.GetCoverage(), (10+gap)/900)
		wantNear(t, "energy_kwh", w.GetEnergyKwh(), 2.0*(10+gap)/3600)
	}
}

// 6: postoj (Delta km = 0): brak zuzycia na km, reszta jest.
func TestStationaryHasNoConsumption(t *testing.T) {
	c := New(testConfig())
	w := feed(t, c, 0, 120, 1, constKw(0.5), func(float64) float64 { return 5000 })
	if w == nil {
		t.Fatal("no output")
	}
	if w.ConsumptionKwhPerKm != nil {
		t.Errorf("consumption = %v, want unset", *w.ConsumptionKwhPerKm)
	}
	wantNear(t, "distance_km", w.GetDistanceKm(), 0)
	wantNear(t, "avg_power_kw", w.GetAvgPowerKw(), 0.5)
}

// Dystans ponizej progu -energy-min-distance-km: brak zuzycia; od progu w gore: jest.
func TestConsumptionNeedsMinDistance(t *testing.T) {
	for _, tc := range []struct {
		name  string
		km    float64 // dystans w oknie
		unset bool
	}{
		{"just below the threshold", 0.0099, true},
		{"just above the threshold", 0.0101, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := New(testConfig())
			// dystans okna rozkladamy rowno na 10 probek
			w := feed(t, c, 0, 10, 1, constKw(2), func(ts float64) float64 { return 1000 + tc.km*ts/10 })
			if (w.ConsumptionKwhPerKm == nil) != tc.unset {
				t.Errorf("consumption set = %v, want unset = %v (distance %v)", w.ConsumptionKwhPerKm != nil, tc.unset, w.GetDistanceKm())
			}
		})
	}
}

// 7: 2 kW i 30 km/h przez 15 min (7.5 km): 0.5 kWh / 7.5 km.
func TestConsumptionAtConstantSpeed(t *testing.T) {
	c := New(testConfig())
	w := feed(t, c, 0, 901, 1, constKw(2), func(ts float64) float64 { return 100 + ts/120 })
	wantNear(t, "distance_km", w.GetDistanceKm(), 7.5)
	wantNear(t, "energy_kwh", w.GetEnergyKwh(), 0.5)
	if w.ConsumptionKwhPerKm == nil {
		t.Fatal("consumption unset")
	}
	wantNear(t, "consumption", *w.ConsumptionKwhPerKm, 0.5/7.5)
}

// 8: ujemna moc (MPPT, rekuperacja): ujemna srednia i energia, bez bledu; zuzycie tez ujemne.
func TestNegativePower(t *testing.T) {
	c := New(testConfig())
	w := feed(t, c, 0, 100, 1, constKw(-1.5), func(ts float64) float64 { return ts / 120 })
	if w == nil {
		t.Fatal("no output")
	}
	wantNear(t, "avg_power_kw", w.GetAvgPowerKw(), -1.5)
	wantNear(t, "energy_kwh", w.GetEnergyKwh(), -1.5*100/3600)
	if w.ConsumptionKwhPerKm == nil || *w.ConsumptionKwhPerKm >= 0 {
		t.Errorf("consumption = %v, want negative", w.ConsumptionKwhPerKm)
	}
}

// 9: odometr cofa sie (restart z innym stanem): przyrost = 0, a dalsze przyrosty licza sie od
// nowej wartosci. Dystans: 0.1 (1000 -> 1000.1), 0 (spadek), 0.1 (999 -> 999.1).
func TestOdometerGoingDownAddsNoDistance(t *testing.T) {
	c := New(testConfig())
	kms := []float64{1000, 1000.1, 999, 999.1}
	var w *batteryGrpc.EnergyWindow
	for i, km := range kms {
		c.OnOdometer(odo(km, true), bogusNow)
		if got := window(t, c.OnBattery(pack(float64(i), 1), bogusNow)); got != nil {
			w = got
		}
	}
	wantNear(t, "distance_km", w.GetDistanceKm(), 0.2)
}

// Przebieg z valid=false tez sie liczy (tylko przyrosty), a pierwszy Odometer w trakcie pracy
// nie jest skokiem o caly przebieg.
func TestOdometerValidityAndLateStart(t *testing.T) {
	c := New(testConfig())
	// Dwie probki bez przebiegu: dystans 0.
	feed(t, c, 0, 1, 1, constKw(1), nil)
	// Pierwszy Odometer (valid=false, 5000 km) przed trzecia probka: nie wolno doliczyc 5000 km.
	c.OnOdometer(odo(5000, false), bogusNow)
	w := window(t, c.OnBattery(pack(2, 1), bogusNow))
	wantNear(t, "distance_km after the first odometer", w.GetDistanceKm(), 0)
	// Kolejne przyrosty (nadal valid=false) sa liczone.
	c.OnOdometer(odo(5000.5, false), bogusNow)
	w = window(t, c.OnBattery(pack(3, 1), bogusNow))
	wantNear(t, "distance_km", w.GetDistanceKm(), 0.5)
}

// 10: probki stale=true sa ignorowane i liczone; nie przesuwaja czasu ostatniej probki.
func TestStaleSamplesIgnored(t *testing.T) {
	c := New(testConfig())
	c.OnBattery(pack(0, 1), bogusNow)
	c.OnBattery(pack(1, 1), bogusNow)
	stale := pack(2, 99) // inna moc: gdyby wpadla do sum, wynik by sie zmienil
	stale.Stale = true
	stale.StaleReason = batteryGrpc.StaleReason_STALE_REASON_JK_COMM_ERROR
	if outs := c.OnBattery(stale, bogusNow); len(outs) != 0 {
		t.Errorf("stale sample produced %d outputs", len(outs))
	}
	// NO_FRESH_FRAME ma source_mono_ns ostatniej dobrej ramki: to stale, a nie powtorka.
	noFresh := pack(1, 1)
	noFresh.Stale = true
	c.OnBattery(noFresh, bogusNow)
	w := window(t, c.OnBattery(pack(3, 1), bogusNow))
	st := c.Stats()
	if st["samples_rejected_stale"] != 2 || st["samples_duplicate"] != 0 || st["samples_accepted"] != 3 {
		t.Errorf("stats = %v, want rejected_stale=2 duplicate=0 accepted=3", st)
	}
	// 1 -> 3: dt = 2 s <= max_gap, integrowane miedzy dwiema dobrymi probkami.
	wantNear(t, "coverage", w.GetCoverage(), 3.0/900)
	wantNear(t, "avg_power_kw", w.GetAvgPowerKw(), 1)
}

// 11: powtorzona probka (ten sam source_mono_ns) i probka z cofnietym czasem sa ignorowane.
func TestDuplicateSamplesIgnored(t *testing.T) {
	c := New(testConfig())
	c.OnBattery(pack(0, 1), bogusNow)
	if w := window(t, c.OnBattery(pack(1, 1), bogusNow)); w == nil {
		t.Fatal("no output for the second sample")
	}
	before := *c
	for _, p := range []*batteryGrpc.BatteryPack{pack(1, 50), pack(0.5, 50)} {
		if outs := c.OnBattery(p, bogusNow); len(outs) != 0 {
			t.Errorf("duplicate at %v produced %d outputs", p.GetHeader().GetSourceMonoNs(), len(outs))
		}
	}
	if got := c.Stats()["samples_duplicate"]; got != 2 {
		t.Errorf("samples_duplicate = %d, want 2", got)
	}
	if c.energyJ != before.energyJ || c.covered != before.covered || len(c.history) != len(before.history) || c.lastMono != before.lastMono {
		t.Error("a duplicate changed the sums, history or last sample")
	}
}

// 12: okno jest publikowane co najwyzej raz na report-period czasu PROBKI (nie scienny).
func TestReportPeriod(t *testing.T) {
	cfg := testConfig()
	cfg.ReportPeriod = 5 * time.Second
	c := New(cfg)
	var got []int64
	for ts := 0; ts <= 30; ts++ {
		if w := window(t, c.OnBattery(pack(float64(ts), 2), bogusNow)); w != nil {
			got = append(got, w.GetHeader().GetSourceMonoNs()/sec)
		}
	}
	want := []int64{1, 6, 11, 16, 21, 26}
	if len(got) != len(want) {
		t.Fatalf("published at %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("published at %v, want %v", got, want)
		}
	}
}

// Okres publikacji liczy sie od ostatniej PUBLIKACJI, a probki w miedzyczasie nadal wchodza do
// sum (nie sa gubione).
func TestSamplesBetweenReportsStillCount(t *testing.T) {
	cfg := testConfig()
	cfg.ReportPeriod = 5 * time.Second
	c := New(cfg)
	var w *batteryGrpc.EnergyWindow
	for ts := 0; ts <= 6; ts++ {
		if got := window(t, c.OnBattery(pack(float64(ts), 2), bogusNow)); got != nil {
			w = got
		}
	}
	wantNear(t, "coverage at the last report (t=6)", w.GetCoverage(), 6.0/900)
	wantNear(t, "energy_kwh", w.GetEnergyKwh(), 2.0*6/3600)
}

// Przerwa dluzsza niz okno: po niej okno nie zawiera czasu pokrytego danymi, wiec nie ma wyjscia
// (zamiast starej wartosci z nowym naglowkiem); pierwsza probka po niej znow sie liczy.
func TestNoOutputWhileWindowHasNoCoveredTime(t *testing.T) {
	c := New(testConfig())
	feed(t, c, 0, 10, 1, constKw(2), nil)
	if outs := c.OnBattery(pack(2000, 2), bogusNow); len(outs) != 0 {
		t.Errorf("sample after a gap longer than the window produced %d outputs", len(outs))
	}
	w := window(t, c.OnBattery(pack(2001, 2), bogusNow))
	if w == nil {
		t.Fatal("no output after the window recovered")
	}
	wantNear(t, "coverage", w.GetCoverage(), 1.0/900)
	wantNear(t, "energy_kwh", w.GetEnergyKwh(), 2.0/3600)
}

// NaN/Inf w mocy nie moze trafic do sum.
func TestNonFinitePowerRejected(t *testing.T) {
	c := New(testConfig())
	c.OnBattery(pack(0, 1), bogusNow)
	for i, v := range []float64{math.NaN(), math.Inf(1)} {
		if outs := c.OnBattery(pack(float64(i+1), v), bogusNow); len(outs) != 0 {
			t.Errorf("power %v produced output", v)
		}
	}
	if got := c.Stats()["samples_rejected_invalid"]; got != 2 {
		t.Errorf("samples_rejected_invalid = %d, want 2", got)
	}
	w := window(t, c.OnBattery(pack(3, 1), bogusNow))
	wantNear(t, "avg_power_kw", w.GetAvgPowerKw(), 1)
	// Odrzucona probka nie przesuwa czasu: 0 -> 3 jest jednym przedzialem.
	wantNear(t, "coverage", w.GetCoverage(), 3.0/900)
}

// nil i niefinitywny przebieg nie psuja stanu i nic nie publikuja.
func TestNilAndInvalidInputs(t *testing.T) {
	c := New(testConfig())
	if outs := c.OnBattery(nil, bogusNow); len(outs) != 0 {
		t.Error("nil BatteryPack produced output")
	}
	if outs := c.OnOdometer(nil, bogusNow); len(outs) != 0 {
		t.Error("nil Odometer produced output")
	}
	c.OnOdometer(odo(100, true), bogusNow)
	c.OnOdometer(odo(math.NaN(), true), bogusNow)
	c.OnOdometer(odo(math.Inf(1), true), bogusNow)
	if !c.haveKm || c.km != 100 {
		t.Errorf("km = %v (have %v), want the last finite 100", c.km, c.haveKm)
	}
}

// Wyjscie jest niemutowalne: kolejne okna to osobne obiekty.
func TestOutputsAreIndependent(t *testing.T) {
	c := New(testConfig())
	c.OnBattery(pack(0, 1), bogusNow)
	a := window(t, c.OnBattery(pack(1, 1), bogusNow))
	avg := a.GetAvgPowerKw()
	b := window(t, c.OnBattery(pack(2, 3), bogusNow))
	if a == b || a.GetAvgPowerKw() != avg {
		t.Error("a published window was modified by a later sample")
	}
}

func TestConfigValidate(t *testing.T) {
	if err := DefaultConfig().Validate(); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
		flag   string
	}{
		{"interval", func(c *Config) { c.Interval = 0 }, "-energy-interval"},
		{"report period", func(c *Config) { c.ReportPeriod = -time.Second }, "-energy-report-period"},
		{"max gap", func(c *Config) { c.MaxGap = 0 }, "-energy-max-gap"},
		{"min distance zero", func(c *Config) { c.MinDistanceKm = 0 }, "-energy-min-distance-km"},
		{"min distance NaN", func(c *Config) { c.MinDistanceKm = math.NaN() }, "-energy-min-distance-km"},
		{"min distance Inf", func(c *Config) { c.MinDistanceKm = math.Inf(1) }, "-energy-min-distance-km"},
	} {
		cfg := DefaultConfig()
		tc.mutate(&cfg)
		err := cfg.Validate()
		if err == nil {
			t.Errorf("%s: no error", tc.name)
		} else if !strings.Contains(err.Error(), tc.flag) {
			t.Errorf("%s: error %q does not mention %s", tc.name, err, tc.flag)
		}
	}
}

func TestName(t *testing.T) {
	if got := New(testConfig()).Name(); got != "energy" {
		t.Errorf("Name() = %q", got)
	}
}

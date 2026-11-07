package odometer

import (
	"math"
	"testing"
	"time"

	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

const (
	ms   = int64(time.Millisecond)
	sec  = int64(time.Second)
	base = int64(50_000_000_000_000) // dowolny punkt CLOCK_MONOTONIC; testy nigdy nie czytaja prawdziwego zegara
)

// newCore tworzy rdzen z waznym przebiegiem startowym 100 km.
func newCore(t *testing.T, mutate ...func(*Config)) *Core {
	t.Helper()
	cfg := DefaultConfig()
	for _, m := range mutate {
		m(&cfg)
	}
	c, err := New(cfg, 100, true)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// speedAt buduje Speed z probki o czasie zrodla base+atMs.
func speedAt(atMs int64, kmh float64, valid bool) *vehicleGrpc.Speed {
	return &vehicleGrpc.Speed{
		Header:   &commonGrpc.Header{SourceMonoNs: base + atMs*ms, SourceUnixNs: 1_700_000_000_000_000_000 + atMs*ms},
		SpeedKmh: kmh,
		Valid:    valid,
	}
}

// feed podaje rdzeniowi wazna probke; "teraz" to czas probki.
func feed(c *Core, atMs int64, kmh float64) {
	c.OnSpeed(speedAt(atMs, kmh, true), base+atMs*ms)
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func wantTotal(t *testing.T, c *Core, want, tol float64) {
	t.Helper()
	if got := c.TotalKm(); !near(got, want, tol) {
		t.Errorf("total_km = %.9f, want %.9f (+-%g)", got, want, tol)
	}
}

func odometerOf(t *testing.T, outs []core.Output) *vehicleGrpc.Odometer {
	t.Helper()
	if len(outs) != 1 {
		t.Fatalf("got %d outputs, want exactly 1", len(outs))
	}
	o := outs[0].GetOdometer()
	if o == nil {
		t.Fatalf("output is not an Odometer: %v", outs[0])
	}
	return o
}

// Wiersz 1: 36 km/h stale, probki co 100 ms przez 1 h -> +36.000 km (+-1e-6).
func TestConstantSpeedForAnHour(t *testing.T) {
	c := newCore(t)
	for i := int64(0); i <= 36000; i++ { // 36000 przedzialow po 100 ms = 3600 s
		feed(c, i*100, 36)
	}
	wantTotal(t, c, 100+36, 1e-6)
	if got := c.Stats()["gaps_skipped"]; got != 0 {
		t.Errorf("gaps_skipped = %d, want 0", got)
	}
	if got := c.Stats()["samples"]; got != 36001 {
		t.Errorf("samples = %d, want 36001", got)
	}
}

// Wiersz 2: rampa 0 -> 36 km/h przez 10 s, krok 100 ms -> wynik trapezow.
func TestRampIsIntegratedWithTrapezoids(t *testing.T) {
	c := newCore(t)
	var want float64
	prev := 0.0
	for i := int64(0); i <= 100; i++ {
		v := 36 * float64(i) / 100
		feed(c, i*100, v)
		if i > 0 {
			want += (prev + v) / 2 * 0.1 / 3600 // oczekiwanie liczone niezaleznie od rdzenia
		}
		prev = v
	}
	wantTotal(t, c, 100+want, 1e-9)
	// rampa liniowa: srednia 18 km/h przez 10 s = 0.05 km (trapezy sa dla niej dokladne)
	wantTotal(t, c, 100.05, 1e-9)
}

// Wiersz 3: probki w t=0 i t=1500 ms (przerwa) -> bez przyrostu, gaps_skipped=1.
func TestGapLongerThanMaxIsNotIntegrated(t *testing.T) {
	c := newCore(t)
	feed(c, 0, 36)
	feed(c, 1500, 36)
	wantTotal(t, c, 100, 0)
	if got := c.Stats()["gaps_skipped"]; got != 1 {
		t.Errorf("gaps_skipped = %d, want 1", got)
	}
	// po przerwie calkowanie rusza od tej probki: nastepny przedzial 100 ms liczy sie normalnie
	feed(c, 1600, 36)
	wantTotal(t, c, 100+36*0.1/3600, 1e-12)
}

// Wiersz 4: przerwa dokladnie 1000 ms jest jeszcze calkowana (dt > max = przerwa, dt == max nie).
func TestGapOfExactlyMaxIsIntegrated(t *testing.T) {
	c := newCore(t)
	feed(c, 0, 36)
	feed(c, 1000, 36)
	wantTotal(t, c, 100+36.0/3600, 1e-12) // 1 s * 36 km/h = 0.01 km
	if got := c.Stats()["gaps_skipped"]; got != 0 {
		t.Errorf("gaps_skipped = %d, want 0", got)
	}
}

func TestMaxIntegrationGapIsConfigurable(t *testing.T) {
	c := newCore(t, func(c *Config) { c.MaxIntegrationGap = 200 * time.Millisecond })
	feed(c, 0, 36)
	feed(c, 201, 36)
	wantTotal(t, c, 100, 0)
	feed(c, 401, 36) // 200 ms = max: calkowane
	wantTotal(t, c, 100+36*0.2/3600, 1e-12)
}

// Wiersz 5: probka valid=false miedzy dwiema waznymi -> zaden z dwoch przedzialow nie jest calkowany.
func TestInvalidSampleBreaksBothIntervals(t *testing.T) {
	c := newCore(t)
	feed(c, 0, 36)
	c.OnSpeed(speedAt(100, 36, false), base+100*ms)
	feed(c, 200, 36)
	wantTotal(t, c, 100, 0)
	// dopiero para dwoch kolejnych waznych probek znow calkuje
	feed(c, 300, 36)
	wantTotal(t, c, 100+36*0.1/3600, 1e-12)
	if got := c.Stats()["gaps_skipped"]; got != 0 {
		t.Errorf("gaps_skipped = %d, want 0 (invalid samples are not gaps)", got)
	}
}

// Wiersz 5 (wariant): valid=false z tym samym czasem zrodla co ostatnia wazna probka (tak
// rdzen speed publikuje utrate silnikow) tez przerywa calkowanie.
func TestInvalidSampleWithSameSourceTimeStillBreaks(t *testing.T) {
	c := newCore(t)
	feed(c, 0, 36)
	feed(c, 100, 36)
	c.OnSpeed(speedAt(100, 36, false), base+300*ms) // ten sam czas zrodla, niewazna
	feed(c, 400, 36)
	wantTotal(t, c, 100+36*0.1/3600, 1e-12) // tylko pierwszy przedzial 0-100 ms
}

// Wiersz 6: duplikat source_mono jest ignorowany (nie calkuje i nie psuje poprzedniej probki).
func TestDuplicateSourceMonoIsIgnored(t *testing.T) {
	c := newCore(t)
	feed(c, 0, 36)
	feed(c, 100, 36)
	feed(c, 100, 72) // duplikat czasu: ignorowany, nawet z inna predkoscia
	feed(c, 200, 36)
	wantTotal(t, c, 100+2*36*0.1/3600, 1e-12) // dwa przedzialy, nie trzy
	if got := c.Stats()["gaps_skipped"]; got != 1 {
		t.Errorf("gaps_skipped = %d, want 1 (dt <= 0 counts as skipped)", got)
	}
}

func TestOutOfOrderSampleIsIgnored(t *testing.T) {
	c := newCore(t)
	feed(c, 0, 36)
	feed(c, 200, 36)
	feed(c, 100, 36) // starsza niz poprzednia: pomijamy, poprzednia (200 ms) zostaje
	feed(c, 300, 36)
	wantTotal(t, c, 100+36*(0.2+0.1)/3600, 1e-12) // 0-200 ms i 200-300 ms; probka 100 ms pominieta
}

// Przebieg nigdy nie maleje: znak predkosci nie ma znaczenia, a NaN/Inf nie psuja sumy.
func TestTotalNeverDecreases(t *testing.T) {
	c := newCore(t)
	feed(c, 0, 10)
	prev := c.TotalKm()
	for i, kmh := range []float64{-36, 36, math.NaN(), 36, math.Inf(1), 36, 36} {
		feed(c, int64(i+1)*100, kmh)
		if got := c.TotalKm(); got < prev || math.IsNaN(got) || math.IsInf(got, 0) {
			t.Fatalf("after sample %d (%v km/h) total went %v -> %v", i, kmh, prev, got)
		}
		prev = c.TotalKm()
	}
	if prev <= 100 {
		t.Errorf("total_km = %v, want > 100", prev)
	}
}

// Wiersz 7: wyzwalacze zapisu. +0.1 km -> zapis; +0.05 km i 60 s -> zapis.
func TestPersistTriggers(t *testing.T) {
	t.Run("distance", func(t *testing.T) {
		c := newCore(t)
		for i := int64(0); i <= 99; i++ { // 9.9 s * 36 km/h = 0.099 km
			feed(c, i*100, 36)
		}
		if km, ok := c.PersistRequested(base + 9900*ms); ok {
			t.Fatalf("persist requested at +%.3f km (< 0.1): %v", c.TotalKm()-100, km)
		}
		feed(c, 10100, 36) // 10.1 s -> 0.101 km
		km, ok := c.PersistRequested(base + 10100*ms)
		if !ok {
			t.Fatalf("no persist request at +%.3f km (>= 0.1)", c.TotalKm()-100)
		}
		if !near(km, c.TotalKm(), 0) {
			t.Errorf("km to write = %v, want total %v", km, c.TotalKm())
		}
	})

	t.Run("max interval with a small distance", func(t *testing.T) {
		c := newCore(t)
		for i := int64(0); i <= 50; i++ { // 5 s * 36 km/h = 0.05 km
			feed(c, i*100, 36)
		}
		wantTotal(t, c, 100.05, 1e-9)
		// odniesienie 60 s to pierwsze zdarzenie rdzenia (base)
		if _, ok := c.PersistRequested(base + 59*sec); ok {
			t.Error("persist requested after 59 s with only +0.05 km")
		}
		if _, ok := c.PersistRequested(base + 60*sec); !ok {
			t.Error("no persist request after 60 s with +0.05 km unpersisted")
		}
	})

	t.Run("nothing unpersisted means no request", func(t *testing.T) {
		c := newCore(t)
		c.OnTick(base)
		if _, ok := c.PersistRequested(base + time.Hour.Nanoseconds()); ok {
			t.Error("persist requested with nothing to write")
		}
	})

	t.Run("interval counts from the last persist", func(t *testing.T) {
		c := newCore(t)
		feed(c, 0, 36)
		feed(c, 1000, 36) // +0.01 km
		c.Persisted(c.TotalKm(), base+30*sec)
		feed(c, 31_000, 36)
		feed(c, 31_900, 36) // znowu cos niezapisanego
		if _, ok := c.PersistRequested(base + 89*sec); ok {
			t.Error("persist requested 59 s after the last persist")
		}
		if _, ok := c.PersistRequested(base + 90*sec); !ok {
			t.Error("no persist request 60 s after the last persist")
		}
	})

	t.Run("custom thresholds", func(t *testing.T) {
		c := newCore(t, func(c *Config) { c.PersistMinDeltaKm = 0.01; c.PersistMaxInterval = 5 * time.Second })
		feed(c, 0, 36)
		feed(c, 1000, 36) // +0.01 km: prog dystansu
		if _, ok := c.PersistRequested(base + 1000*ms); !ok {
			t.Error("no persist request at the custom distance threshold")
		}
	})
}

// Po zapisie rdzen publikuje Odometer od razu, z nowym persisted_km; potem nie prosi o to samo.
func TestPersistedPublishesImmediately(t *testing.T) {
	c := newCore(t)
	feed(c, 0, 36)
	feed(c, 1000, 36)
	km, ok := c.PersistRequested(base + 1000*ms)
	if ok {
		t.Fatalf("0.01 km must not trigger a write yet, got %v", km)
	}
	outs := c.Persisted(c.TotalKm(), base+1000*ms)
	o := odometerOf(t, outs)
	if !near(o.GetPersistedKm(), c.TotalKm(), 0) || !near(o.GetTotalKm(), c.TotalKm(), 0) || !o.GetValid() {
		t.Errorf("Odometer after persist = %v", o)
	}
	if _, ok := c.FlushRequest(); ok {
		t.Error("flush requested right after a persist")
	}
	if got := c.Stats()["persists"]; got != 1 {
		t.Errorf("persists = %d, want 1", got)
	}
	// publikacja z ticka tuz po zapisie jest zbedna (stan ten sam)
	if outs := c.OnTick(base + 1010*ms); len(outs) != 0 {
		t.Errorf("tick 10 ms after the publication produced %d outputs", len(outs))
	}
}

// Blad zapisu: wartosc zostaje w RAM, ponowienie najwczesniej po 5 s, licznik persist_errors.
func TestPersistFailureRetriesAfterFiveSeconds(t *testing.T) {
	c := newCore(t)
	for i := int64(0); i <= 110; i++ { // +0.11 km
		feed(c, i*100, 36)
	}
	now := base + 11_000*ms
	if _, ok := c.PersistRequested(now); !ok {
		t.Fatal("expected a persist request")
	}
	c.PersistFailed(now)
	if got := c.Stats()["persist_errors"]; got != 1 {
		t.Errorf("persist_errors = %d, want 1", got)
	}
	if _, ok := c.PersistRequested(now + 4999*ms); ok {
		t.Error("retry before 5 s")
	}
	km, ok := c.PersistRequested(now + 5000*ms)
	if !ok {
		t.Fatal("no retry after 5 s")
	}
	if !near(km, c.TotalKm(), 0) {
		t.Errorf("retry writes %v, want the current total %v (still in RAM)", km, c.TotalKm())
	}
	c.Persisted(km, now+5000*ms)
	if _, ok := c.PersistRequested(now + 5001*ms); ok {
		t.Error("persist requested again after a successful retry")
	}
}

// Wiersz 13 (czesc czysta): przy zamknieciu niezapisany dystans (0.03 km) trafia do zapisu,
// bez wzgledu na progi.
func TestFlushRequestWithSmallUnpersistedDistance(t *testing.T) {
	c := newCore(t)
	for i := int64(0); i <= 30; i++ { // 3 s * 36 km/h = 0.03 km
		feed(c, i*100, 36)
	}
	if _, ok := c.PersistRequested(base + 3*sec); ok {
		t.Fatal("0.03 km must not trigger a regular write")
	}
	km, ok := c.FlushRequest()
	if !ok || !near(km, 100.03, 1e-9) {
		t.Errorf("FlushRequest = %v, %v; want 100.03, true", km, ok)
	}
}

// Wiersz 8 (czesc czysta): bez waznego stanu rdzen liczy od 0, publikuje valid=false i nigdy
// nie prosi o zapis.
func TestInvalidStartIntegratesFromZeroAndNeverPersists(t *testing.T) {
	c, err := New(DefaultConfig(), 12345, false) // initialKm jest ignorowane przy valid=false
	if err != nil {
		t.Fatal(err)
	}
	for i := int64(0); i <= 600; i++ { // 60 s * 36 km/h = 0.6 km
		feed(c, i*100, 36)
	}
	wantTotal(t, c, 0.6, 1e-9)
	for _, now := range []int64{base + 60*sec, base + time.Hour.Nanoseconds()} {
		if km, ok := c.PersistRequested(now); ok {
			t.Errorf("persist requested for an invalid odometer: %v", km)
		}
	}
	if km, ok := c.FlushRequest(); ok {
		t.Errorf("flush requested for an invalid odometer: %v", km)
	}
	o := odometerOf(t, c.OnTick(base+61*sec))
	if o.GetValid() || !near(o.GetTotalKm(), 0.6, 1e-9) || o.GetPersistedKm() != 0 {
		t.Errorf("Odometer = %v, want valid=false total_km=0.6 persisted_km=0", o)
	}
}

// Publikacja: pierwszy tick od razu, potem co PublishInterval (500 ms); header z ostatniej probki.
func TestTickPublishesEveryInterval(t *testing.T) {
	c := newCore(t)
	feed(c, 0, 36)
	feed(c, 100, 36)

	o := odometerOf(t, c.OnTick(base+100*ms))
	if !o.GetValid() || o.GetPersistedKm() != 100 || !near(o.GetTotalKm(), 100+36*0.1/3600, 1e-12) {
		t.Errorf("first Odometer = %v", o)
	}
	if h := o.GetHeader(); h.GetSourceMonoNs() != base+100*ms || h.GetSourceUnixNs() == 0 {
		t.Errorf("header = %v, want source_mono_ns of the last sample", h)
	}
	if outs := c.OnTick(base + 599*ms); len(outs) != 0 {
		t.Errorf("tick after 499 ms published %d outputs", len(outs))
	}
	if outs := c.OnTick(base + 600*ms); len(outs) != 1 {
		t.Errorf("tick after 500 ms published %d outputs, want 1", len(outs))
	}
	if outs := c.OnTick(base + 700*ms); len(outs) != 0 {
		t.Errorf("tick after 100 ms published %d outputs", len(outs))
	}
}

func TestPublishIntervalIsConfigurable(t *testing.T) {
	c := newCore(t, func(c *Config) { c.PublishInterval = time.Second })
	if len(c.OnTick(base)) != 1 || len(c.OnTick(base+999*ms)) != 0 || len(c.OnTick(base+1000*ms)) != 1 {
		t.Error("publication does not follow -odometer-publish-interval")
	}
}

func TestOnSpeedNeverPublishes(t *testing.T) {
	c := newCore(t)
	for i := range int64(20) {
		if outs := c.OnSpeed(speedAt(i*100, 36, true), base+i*100*ms); len(outs) != 0 {
			t.Fatalf("OnSpeed returned %d outputs", len(outs))
		}
	}
}

func TestNewValidation(t *testing.T) {
	bad := []func(*Config){
		func(c *Config) { c.PersistMinDeltaKm = 0 },
		func(c *Config) { c.PersistMinDeltaKm = math.NaN() },
		func(c *Config) { c.PersistMaxInterval = 0 },
		func(c *Config) { c.MaxIntegrationGap = -time.Second },
		func(c *Config) { c.MaxPlausibleKm = 0 },
		func(c *Config) { c.MaxPlausibleKm = math.Inf(1) },
		func(c *Config) { c.PublishInterval = 0 },
	}
	for i, m := range bad {
		cfg := DefaultConfig()
		m(&cfg)
		if _, err := New(cfg, 0, true); err == nil {
			t.Errorf("case %d: New accepted an invalid config %+v", i, cfg)
		}
	}
	for _, km := range []float64{-1, 2_000_000, math.NaN()} {
		if _, err := New(DefaultConfig(), km, true); err == nil {
			t.Errorf("New accepted an initial odometer of %v km", km)
		}
	}
	if _, err := New(DefaultConfig(), 0, true); err != nil {
		t.Errorf("0 km is a valid odometer: %v", err)
	}
}

func TestDefaultConfigMatchesThePlan(t *testing.T) {
	want := Config{
		PersistMinDeltaKm:  0.1,
		PersistMaxInterval: 60 * time.Second,
		MaxIntegrationGap:  time.Second,
		MaxPlausibleKm:     1_000_000,
		PublishInterval:    500 * time.Millisecond,
	}
	if got := DefaultConfig(); got != want {
		t.Errorf("DefaultConfig = %+v, want %+v", got, want)
	}
}

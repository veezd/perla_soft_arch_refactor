// Package energy to rdzen okna energii vehicle-state (plan: docs/plan/15-core-energy.md):
// srednia moc pakietu [kW] i zuzycie [kWh/km] w ruchomym oknie (domyslnie 15 min), z pokryciem
// okna i wycinaniem przerw w danych. To port algorytmu rpi_utilities/energy.py (_accumulate,
// _trim, _window_start, _recalculate, report); matematyka jest ta sama, rozni sie tylko:
//   - wartosci nie sa zaokraglane (zaokraglanie nalezy do klienta),
//   - czas probki to header.source_mono_ns BatteryPack, a nie time.monotonic() w chwili obslugi,
//   - nie ma buforowania sygnalow: rdzen baterii dostarcza cale probki z jednej ramki.
//
// Rdzen jest czysty (G8): zadnej sieci, dysku, goroutyn ani time.Now(); caly czas bierze
// z naglowkow wejsc, argument nowMono jest nieuzywany. Implementuje core.BatteryConsumer
// i core.OdometerConsumer, wiec nie ma wlasnych ramek ani ticka: wyjscie (EnergyWindow) powstaje
// tylko wraz z przyjeta probka mocy.
//
// Stan to sumy narastajace od startu: energia E [J], czas pokryty danymi C [s], dystans D [km]
// i historia wpisow (t, E, C, D). Srednia z okna to roznica sum na jego koncach, wiec koszt
// jednej probki nie zalezy od dlugosci okna.
package energy

import (
	"fmt"
	"math"
	"time"

	batteryGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/battery/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// Name to nazwa rdzenia w logach, komunikatach o bledach konfiguracji i licznikach
// (<Name>_<klucz>).
const Name = "energy"

// Config to parametry rdzenia (flagi -energy-*, patrz Factory; domyslne w DefaultConfig).
type Config struct {
	Interval      time.Duration // dlugosc okna
	ReportPeriod  time.Duration // najrzadziej co tyle czasu probki publikujemy okno
	MaxGap        time.Duration // dt miedzy probkami wiekszy niz to = przerwa w danych, bez calkowania
	MinDistanceKm float64       // zuzycie na km tylko przy dystansie w oknie >= tyle [km]
}

// DefaultConfig zwraca domyslne wartosci z zadania 15 (te same co w flagach i perla.yaml).
func DefaultConfig() Config {
	return Config{
		Interval:      900 * time.Second,
		ReportPeriod:  5 * time.Second,
		MaxGap:        5 * time.Second,
		MinDistanceKm: 0.01,
	}
}

// Validate sprawdza konfiguracje; blad konczy start uslugi kodem 2 (G10).
func (c Config) Validate() error {
	if c.Interval <= 0 {
		return fmt.Errorf("-energy-interval must be positive, got %v", c.Interval)
	}
	if c.ReportPeriod <= 0 {
		return fmt.Errorf("-energy-report-period must be positive, got %v", c.ReportPeriod)
	}
	if c.MaxGap <= 0 {
		return fmt.Errorf("-energy-max-gap must be positive, got %v", c.MaxGap)
	}
	if !(c.MinDistanceKm > 0) || math.IsInf(c.MinDistanceKm, 0) { // !(>0) lapie tez NaN
		return fmt.Errorf("-energy-min-distance-km must be a positive finite number, got %v", c.MinDistanceKm)
	}
	return nil
}

// entry to jeden wpis historii: stan sum narastajacych w chwili t.
type entry struct {
	t        int64   // source_mono_ns probki [ns]
	energyJ  float64 // E [J]
	coveredS float64 // C [s]
	distKm   float64 // D [km]
}

// Core to rdzen okna energii. Nie jest bezpieczny dla wielu goroutyn (tylko petla vehicle-state).
type Core struct {
	cfg Config

	history []entry
	energyJ float64
	covered float64 // [s]
	distKm  float64

	// Ostatnia przyjeta probka mocy.
	haveLast  bool
	lastMono  int64
	lastPower float64 // [W]
	// header.source_unix_ns ostatniej przyjetej probki (source_mono_ns to lastMono)
	lastUnixNs int64

	// Ostatni przebieg z Odometer (uzywany tez przy valid=false: licza sie tylko przyrosty) i jego
	// wartosc z chwili poprzedniej probki mocy. Dopoki ktorejs z nich nie znamy, przyrost
	// dystansu to 0, zeby pierwszy Odometer nie wygladal jak skok o caly przebieg.
	haveKm     bool
	km         float64
	havePrevKm bool
	prevKm     float64

	reported     bool
	lastReported int64 // czas probki ostatniej publikacji

	accepted, rejectedStale, rejectedInvalid, duplicate, gaps uint64
}

var (
	_ core.BatteryConsumer  = (*Core)(nil)
	_ core.OdometerConsumer = (*Core)(nil)
	_ core.StatsSource      = (*Core)(nil)
)

// New tworzy rdzen; cfg musi byc zwalidowany (patrz Factory).
func New(cfg Config) *Core { return &Core{cfg: cfg} }

func (c *Core) Name() string { return Name }

// Stats zwraca narastajace liczniki: samples_accepted (przyjete probki mocy),
// samples_rejected_stale (BatteryPack ze stale=true), samples_rejected_invalid (moc NaN/Inf),
// samples_duplicate (probka nie nowsza od ostatniej przyjetej: powtorka albo cofniety czas),
// gaps (przerwy w danych dluzsze niz -energy-max-gap, wycieta energia, czas i dystans).
func (c *Core) Stats() map[string]uint64 {
	return map[string]uint64{
		"samples_accepted":         c.accepted,
		"samples_rejected_stale":   c.rejectedStale,
		"samples_rejected_invalid": c.rejectedInvalid,
		"samples_duplicate":        c.duplicate,
		"gaps":                     c.gaps,
	}
}

// OnOdometer zapamietuje ostatni przebieg. Nic nie publikuje: okno idzie wraz z probka mocy.
func (c *Core) OnOdometer(o *vehicleGrpc.Odometer, _ int64) []core.Output {
	if o == nil || math.IsNaN(o.GetTotalKm()) || math.IsInf(o.GetTotalKm(), 0) {
		return nil
	}
	c.km, c.haveKm = o.GetTotalKm(), true
	return nil
}

// OnBattery przyjmuje probke mocy (tylko stale=false i nowsza od poprzedniej przyjetej),
// aktualizuje sumy i okno, i zwraca EnergyWindow, gdy minal okres publikacji.
func (c *Core) OnBattery(b *batteryGrpc.BatteryPack, _ int64) []core.Output {
	if b == nil {
		return nil
	}
	// stale przed duplikatem: wyjscie NO_FRESH_FRAME ma ten sam source_mono_ns co ostatnia
	// dobra ramka i nie jest powtorka probki.
	if b.GetStale() {
		c.rejectedStale++
		return nil
	}
	t := b.GetHeader().GetSourceMonoNs()
	if c.haveLast && t <= c.lastMono {
		c.duplicate++
		return nil
	}
	powerW := b.GetPowerKw() * 1000
	if math.IsNaN(powerW) || math.IsInf(powerW, 0) {
		c.rejectedInvalid++ // NaN w sumie zatrulby okno do konca dzialania
		return nil
	}
	c.accepted++

	if !c.haveLast {
		// Pierwsza probka wyznacza tylko punkt odniesienia: nie znamy jeszcze ani dlugosci
		// przedzialu, ani przejechanego w nim dystansu.
		c.remember(t, powerW, b)
		c.history = append(c.history, entry{t: t})
		return nil
	}

	dt := t - c.lastMono
	var tickKm float64
	if c.haveKm && c.havePrevKm {
		tickKm = math.Max(0, c.km-c.prevKm)
	}

	if dt <= int64(c.cfg.MaxGap) { // dt > 0 gwarantuje sprawdzenie wyzej
		// Trapez: miedzy probkami moc zmienia sie liniowo.
		sec := float64(dt) / float64(time.Second)
		c.energyJ += (c.lastPower + powerW) / 2 * sec
		c.covered += sec
		c.distKm += tickKm
	} else {
		// Przerwa w danych: ani energia, ani dystans z tego czasu nie zostaly zmierzone, wiec
		// wycinamy go z obu osi (i z czasu) naraz. Same kilometry zanizylyby kWh/km o cala
		// energie, ktora na nie poszla.
		c.gaps++
	}

	c.remember(t, powerW, b)
	c.history = append(c.history, entry{t: t, energyJ: c.energyJ, coveredS: c.covered, distKm: c.distKm})
	c.trim(t)

	w, ok := c.window(t)
	if !ok {
		return nil
	}
	if c.reported && t-c.lastReported < int64(c.cfg.ReportPeriod) {
		return nil
	}
	c.reported, c.lastReported = true, t
	return []core.Output{w}
}

// remember zapamietuje probke jako poprzednia (czas, moc, przebieg i naglowek zrodla).
func (c *Core) remember(t int64, powerW float64, b *batteryGrpc.BatteryPack) {
	c.haveLast, c.lastMono, c.lastPower = true, t, powerW
	c.lastUnixNs = b.GetHeader().GetSourceUnixNs()
	c.prevKm, c.havePrevKm = c.km, c.haveKm
}

// trim zostawia najnowszy wpis starszy od okna (punkt odniesienia dla jego poczatku); bez
// niego okno skracaloby sie do czasu od pierwszej probki, ktora sie w nim zmiescila.
func (c *Core) trim(t int64) {
	cutoff := t - int64(c.cfg.Interval)
	drop := 0
	for len(c.history)-drop > 1 && c.history[drop+1].t <= cutoff {
		drop++
	}
	if drop > 0 {
		c.history = c.history[:copy(c.history, c.history[drop:])]
	}
}

// windowStart zwraca stan sum dokladnie w chwili t - interval. Punkt odniesienia lezy o pol
// probki przed krawedzia okna, wiec bez interpolacji srednia obejmowalaby przedzial dluzszy od
// nastawionego. Miedzy dwoma sasiednimi wpisami wszystkie trzy sumy narastaja liniowo (a w
// przerwie stoja), wiec wystarczy proporcja.
func (c *Core) windowStart(t int64) entry {
	cutoff := t - int64(c.cfg.Interval)
	oldest := c.history[0]
	if len(c.history) < 2 || oldest.t >= cutoff {
		return oldest // okno jeszcze sie nie wypelnilo
	}
	next := c.history[1]
	span := next.t - oldest.t
	if span <= 0 {
		return oldest
	}
	ratio := float64(cutoff-oldest.t) / float64(span)
	return entry{
		t:        cutoff,
		energyJ:  oldest.energyJ + (next.energyJ-oldest.energyJ)*ratio,
		coveredS: oldest.coveredS + (next.coveredS-oldest.coveredS)*ratio,
		distKm:   oldest.distKm + (next.distKm-oldest.distKm)*ratio,
	}
}

// window liczy EnergyWindow z roznicy sum i poczatku okna; ok=false, gdy okno nie zawiera
// jeszcze czasu pokrytego danymi.
func (c *Core) window(t int64) (core.Output, bool) {
	start := c.windowStart(t)
	energyJ := c.energyJ - start.energyJ
	coveredS := c.covered - start.coveredS
	distKm := c.distKm - start.distKm
	if coveredS <= 0 {
		return nil, false
	}

	// Dzielimy przez czas faktycznie pokryty danymi, a nie przez nominalna dlugosc okna: przerwa
	// jest wycieta z osi czasu tak samo jak z dystansu, bo inaczej wygladalaby jak jazda
	// z zerowym poborem. Na ile okno jest wypelnione mowi osobno coverage.
	energyKwh := energyJ / 3_600_000
	intervalS := c.cfg.Interval.Seconds()
	w := &batteryGrpc.EnergyWindow{
		Header:     &commonGrpc.Header{SourceUnixNs: c.lastUnixNs, SourceMonoNs: c.lastMono},
		AvgPowerKw: energyJ / coveredS / 1000,
		EnergyKwh:  energyKwh,
		DistanceKm: distKm,
		IntervalS:  intervalS,
		Coverage:   math.Min(1, coveredS/intervalS),
	}
	// Na postoju i przy manewrowaniu mianownik zbiega do zera, a kWh/km rosnie do wartosci bez
	// sensu: ponizej progu nie podajemy jej wcale.
	if distKm >= c.cfg.MinDistanceKm {
		v := energyKwh / distKm
		w.ConsumptionKwhPerKm = &v
	}
	return &stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_Energy{Energy: w}}, true
}

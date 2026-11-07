// Package display to rdzen stanu ekranu vehicle-state (plan: docs/plan/18-core-display.md,
// ADR 0003): sklada jeden display.v1.DisplayState ze wszystkich wyjsc innych rdzeni i z
// SystemHealth, a kazdej grupie danych ocenia swiezosc. Nie liczy niczego domenowego i nie
// formatuje liczb ani nie wybiera ikon (to prezentacja, dashboard).
//
// Rdzen jest czysty (G8): zadnej sieci, dysku, goroutyn ani time.Now(); "teraz" to argument
// nowMono. Jest ostatni w kolejnosci rdzeni, wiec dostaje wyjscia wszystkich pozostalych przez
// interfejsy core.*Consumer, SystemHealth przez core.HealthConsumer, tick co 25 ms przez
// core.TickCore, a z Env bierze LastFrameMono (zapasowe data_link_ok). Flagi i konstruktor dla
// powloki sa w factory.go.
//
// Swiezosc grup (domyslne progi w DefaultConfig, flagi -display-stale-after-*):
//
//	speed    FRESH: valid i wiek zrodla <= 500 ms     MISSING: nic nie przyszlo   inaczej STALE
//	gear     FRESH: gear_freshness == FRESH           MISSING: brak statusu albo gear_freshness MISSING
//	lights   FRESH: lights_known i data_link_ok       MISSING: brak statusu albo !lights_known
//	battery  FRESH: !stale i wiek zrodla <= 3 s       MISSING: nic nie przyszlo
//	energy   FRESH: wiek zrodla <= 15 s               MISSING: nic nie przyszlo
//	odometer FRESH: valid i wiek publikacji <= 3 s    MISSING: nic nie przyszlo albo !valid
//	system   FRESH: SystemHealth sprzed <= 3 s        MISSING: nic nie przyszlo
//
// Wiek zrodla to now - header.source_mono_ns wiadomosci (gdy rdzen go nie ustawil: moment
// odbioru). Wiek publikacji odometru to now - header.published_mono_ns (petla ustawia go tuz
// przed przekazaniem wiadomosci dalej, wiec to praktycznie moment odbioru).
//
// Reguly starego dokumentu, ktore w procesie nie maja sensu i swiadomie ich nie ma:
// "producent OFFLINE => MISSING" i "wiadomosc retained starsza niz 3 x heartbeat producenta".
// Rdzenie sa w jednym procesie i jednej goroutynie (wspolny los, ADR 0003), a swiezosc
// kazdej grupy liczy sie z wieku jej danych przy kazdym ticku.
//
// Publikacja: kazda zmiana wejscia (albo swiezosci wynikajacej z uplywu czasu, wykrywana na
// ticku) oznacza stan jako brudny; publikujemy od razu, gdy od poprzedniej publikacji minelo
// co najmniej MinInterval, w przeciwnym razie zmiana czeka (liczy sie w "coalesced") i idzie z
// kolejna publikacja na ticku. Gdy od ostatniej publikacji minelo MaxInterval, idzie
// heartbeat takze bez zmian, zeby ekran mogl wykryc zerwane lacze. Pierwsza publikacja jest
// natychmiastowa (pierwsze wejscie albo pierwszy tick).
package display

import (
	"sort"
	"time"

	batteryGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/battery/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	displayGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/display/v1"
	faultsGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/faults/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// Name to nazwa rdzenia w logach i komunikatach o bledach konfiguracji.
const Name = "display"

// Stale (nie flagi): zadanie 18 ich nie wymienia.
const (
	// dataLinkMaxFrameAge: lacze CAN jest zywe, gdy najnowsza ramka przetworzona przez petle
	// ma mniej niz tyle (regula "last_frame_age_ms < 1000" zadania 18).
	dataLinkMaxFrameAge = time.Second
	// bridgeService to nazwa can-bridge w SystemHealth.services (jak w health-monitor/rules.go).
	bridgeService = "can-bridge"
	// bridgeMaxSeenAgeMs: can-bridge liczy sie jako zywy, gdy jego ostatni raport do
	// health-monitor mial najwyzej tyle ms w chwili budowania SystemHealth. Raportuje co 1 s,
	// wiec 2 s to jeden stracony raport (po 3 s health-monitor i tak ogloszilby go OFFLINE).
	bridgeMaxSeenAgeMs = 2000
)

// Config to parametry rdzenia (flagi z factory.go, domyslne wartosci w DefaultConfig).
type Config struct {
	MinInterval time.Duration // minimalny odstep miedzy publikacjami (limit ~30 Hz)
	MaxInterval time.Duration // maksymalny odstep miedzy publikacjami (heartbeat)

	StaleSpeed    time.Duration // wiek zrodla predkosci, do ktorego jest FRESH
	StaleBattery  time.Duration // wiek zrodla baterii
	StaleEnergy   time.Duration // wiek zrodla okna energii
	StaleOdometer time.Duration // wiek publikacji przebiegu
	StaleSystem   time.Duration // wiek ostatniego SystemHealth

	MaxFaults   int // ile usterek w faults.top
	MaxWarnings int // ile ostrzezen w system.warnings
}

// DefaultConfig zwraca domyslne wartosci z zadania 18 (te same co w flagach i perla.yaml).
func DefaultConfig() Config {
	return Config{
		MinInterval:   33 * time.Millisecond,
		MaxInterval:   500 * time.Millisecond,
		StaleSpeed:    500 * time.Millisecond,
		StaleBattery:  3 * time.Second,
		StaleEnergy:   15 * time.Second,
		StaleOdometer: 3 * time.Second,
		StaleSystem:   3 * time.Second,
		MaxFaults:     4,
		MaxWarnings:   3,
	}
}

// freshSet to oceny swiezosci wszystkich grup i data_link_ok; porownywalny, zeby wykryc zmiane
// wynikajaca tylko z uplywu czasu.
type freshSet struct {
	speed, gear, lights, battery, energy, odometer, system commonGrpc.Freshness
	dataLinkOK                                             bool
}

// Core sklada DisplayState. Implementuje core.TickCore, core.HealthConsumer i wszystkie
// *Consumer wyjsc innych rdzeni.
type Core struct {
	cfg Config
	env core.Env

	// Ostatnie wiadomosci wejsciowe (nil = nigdy nie przyszla) i moment odbioru (nowMono).
	speed    *vehicleGrpc.Speed
	speedAt  int64
	status   *vehicleGrpc.VehicleStatus
	battery  *batteryGrpc.BatteryPack
	battAt   int64
	energy   *batteryGrpc.EnergyWindow
	energyAt int64
	odo      *vehicleGrpc.Odometer
	odoAt    int64
	faults   *faultsGrpc.ActiveFaults
	health   *healthGrpc.SystemHealth
	healthAt int64

	published bool
	lastPub   int64    // nowMono ostatniej publikacji
	dirty     bool     // od ostatniej publikacji cos sie zmienilo
	seen      freshSet // swiezosc ocenona ostatnio (przy wejsciu albo ticku), do wykrycia zmiany z uplywu czasu

	nPublished, nCoalesced uint64
}

var (
	_ core.TickCore              = (*Core)(nil)
	_ core.SpeedConsumer         = (*Core)(nil)
	_ core.VehicleStatusConsumer = (*Core)(nil)
	_ core.BatteryConsumer       = (*Core)(nil)
	_ core.EnergyConsumer        = (*Core)(nil)
	_ core.OdometerConsumer      = (*Core)(nil)
	_ core.FaultsConsumer        = (*Core)(nil)
	_ core.HealthConsumer        = (*Core)(nil)
	_ core.StatsSource           = (*Core)(nil)
)

// New tworzy rdzen; cfg musi byc zwalidowany (patrz Factory). env daje LastFrameMono dla
// zapasowego data_link_ok (nil = brak ramek).
func New(cfg Config, env core.Env) *Core { return &Core{cfg: cfg, env: env} }

func (c *Core) Name() string { return Name }

// Stats zwraca liczniki: published (wyslane stany) i coalesced (zmiany wejsc, ktore nie
// wywolaly publikacji od razu, bo limit czestotliwosci kazal im czekac na nastepna).
func (c *Core) Stats() map[string]uint64 {
	return map[string]uint64{"published": c.nPublished, "coalesced": c.nCoalesced}
}

func (c *Core) OnSpeed(s *vehicleGrpc.Speed, nowMono int64) []core.Output {
	if s == nil {
		return nil
	}
	c.speed, c.speedAt = s, nowMono
	return c.changed(nowMono)
}

func (c *Core) OnVehicleStatus(v *vehicleGrpc.VehicleStatus, nowMono int64) []core.Output {
	if v == nil {
		return nil
	}
	c.status = v
	return c.changed(nowMono)
}

func (c *Core) OnBattery(b *batteryGrpc.BatteryPack, nowMono int64) []core.Output {
	if b == nil {
		return nil
	}
	c.battery, c.battAt = b, nowMono
	return c.changed(nowMono)
}

func (c *Core) OnEnergy(e *batteryGrpc.EnergyWindow, nowMono int64) []core.Output {
	if e == nil {
		return nil
	}
	c.energy, c.energyAt = e, nowMono
	return c.changed(nowMono)
}

func (c *Core) OnOdometer(o *vehicleGrpc.Odometer, nowMono int64) []core.Output {
	if o == nil {
		return nil
	}
	c.odo, c.odoAt = o, nowMono
	return c.changed(nowMono)
}

func (c *Core) OnFaults(a *faultsGrpc.ActiveFaults, nowMono int64) []core.Output {
	if a == nil {
		return nil
	}
	c.faults = a
	return c.changed(nowMono)
}

func (c *Core) OnHealth(h *healthGrpc.SystemHealth, nowMono int64) []core.Output {
	if h == nil {
		return nil
	}
	c.health, c.healthAt = h, nowMono
	return c.changed(nowMono)
}

// OnTick ocenia swiezosc na nowo (uplyw czasu tez zmienia stan: np. FRESH -> STALE) i
// publikuje, gdy cos czeka i minal MinInterval albo gdy czas na heartbeat.
func (c *Core) OnTick(nowMono int64) []core.Output {
	if fs := c.evaluate(nowMono); fs != c.seen {
		c.seen = fs
		return c.changed(nowMono)
	}
	return c.publishIfDue(nowMono)
}

// changed oznacza stan jako brudny po zmianie wejscia lub swiezosci. Zmiana, ktora nie moze
// jeszcze wyjsc, liczy sie jako scalona.
func (c *Core) changed(nowMono int64) []core.Output {
	c.dirty = true
	c.seen = c.evaluate(nowMono)
	if outs := c.publishIfDue(nowMono); outs != nil {
		return outs
	}
	c.nCoalesced++
	return nil
}

// publishIfDue publikuje: pierwszy raz zawsze, potem gdy stan jest brudny i minal MinInterval,
// albo gdy minal MaxInterval (heartbeat).
func (c *Core) publishIfDue(nowMono int64) []core.Output {
	since := time.Duration(nowMono - c.lastPub)
	if !c.published || (c.dirty && since >= c.cfg.MinInterval) || since >= c.cfg.MaxInterval {
		return c.publish(nowMono)
	}
	return nil
}

func (c *Core) publish(nowMono int64) []core.Output {
	c.published, c.lastPub, c.dirty = true, nowMono, false
	c.nPublished++
	return []core.Output{&stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_Display{Display: c.build(nowMono)}}}
}

// age zwraca now - mono, nie mniej niz 0 (ramka z cache can-bridge albo zegar o ulamek za
// wczesnie nie moga dac ujemnego wieku).
func age(now, mono int64) time.Duration {
	if now <= mono {
		return 0
	}
	return time.Duration(now - mono)
}

// sourceAge to wiek zrodla wiadomosci: z header.source_mono_ns, a gdy rdzen go nie ustawil
// (0) z momentu odbioru.
func sourceAge(now int64, h *commonGrpc.Header, receivedAt int64) time.Duration {
	mono := h.GetSourceMonoNs()
	if mono <= 0 {
		mono = receivedAt
	}
	return age(now, mono)
}

// dataLinkOK: czy lacze CAN jest zywe. Ramka przetworzona przez petle w ciagu ostatniej
// sekundy (Env.LastFrameMono, wiek ramek mierzony lokalnie, jak last_frame_age_ms) jest
// warunkiem koniecznym. Gdy mamy swiezy SystemHealth, dodatkowo can-bridge musi byc w nim OK
// (patrz bridgeAlive); bez health-monitor (nigdy sie nie polaczyl albo SystemHealth jest
// starszy niz -display-stale-after-system) decyduje sama ramka, wiec swiatla nie robia sie
// STALE tylko dlatego, ze monitoring nie dziala.
func (c *Core) dataLinkOK(now int64) bool {
	var last int64
	if c.env != nil {
		last = c.env.LastFrameMono()
	}
	if last <= 0 || age(now, last) >= dataLinkMaxFrameAge {
		return false
	}
	if c.healthFresh(now) {
		return bridgeAlive(c.health)
	}
	return true
}

// bridgeAlive: SystemHealth pokazuje can-bridge w stanie OK z raportem sprzed najwyzej
// bridgeMaxSeenAgeMs. ServiceSummary nie niesie last_frame_age_ms (gauge can-bridge jest tylko
// w health-monitor, a regula 2 daje ostrzezenie dopiero powyzej 2 s), wiec "zywy" znaczy:
// can-bridge sam ocenil sie jako OK (u niego DEGRADED od 3 s bez ramki) i meldowal sie niedawno.
func bridgeAlive(h *healthGrpc.SystemHealth) bool {
	for _, s := range h.GetServices() {
		if s.GetService() == bridgeService {
			return s.GetState() == healthGrpc.HealthState_HEALTH_STATE_OK && s.GetLastSeenAgeMs() <= bridgeMaxSeenAgeMs
		}
	}
	return false
}

func (c *Core) healthFresh(now int64) bool {
	return c.health != nil && age(now, c.healthAt) <= c.cfg.StaleSystem
}

// evaluate ocenia swiezosc wszystkich grup w chwili now.
func (c *Core) evaluate(now int64) freshSet {
	const (
		fresh   = commonGrpc.Freshness_FRESHNESS_FRESH
		stale   = commonGrpc.Freshness_FRESHNESS_STALE
		missing = commonGrpc.Freshness_FRESHNESS_MISSING
	)
	pick := func(ok bool) commonGrpc.Freshness {
		if ok {
			return fresh
		}
		return stale
	}
	fs := freshSet{dataLinkOK: c.dataLinkOK(now)}

	switch {
	case c.speed == nil:
		fs.speed = missing
	default:
		fs.speed = pick(c.speed.GetValid() && sourceAge(now, c.speed.GetHeader(), c.speedAt) <= c.cfg.StaleSpeed)
	}

	switch {
	case c.status == nil:
		fs.gear, fs.lights = missing, missing
	default:
		switch c.status.GetGearFreshness() {
		case commonGrpc.Freshness_FRESHNESS_FRESH:
			fs.gear = fresh
		case commonGrpc.Freshness_FRESHNESS_STALE:
			fs.gear = stale
		default: // MISSING (jeszcze nie bylo ramki biegu) albo UNSPECIFIED: nic nie dotarlo
			fs.gear = missing
		}
		if c.status.GetLightsKnown() {
			fs.lights = pick(fs.dataLinkOK)
		} else {
			fs.lights = missing
		}
	}

	switch {
	case c.battery == nil:
		fs.battery = missing
	default:
		fs.battery = pick(!c.battery.GetStale() && sourceAge(now, c.battery.GetHeader(), c.battAt) <= c.cfg.StaleBattery)
	}

	switch {
	case c.energy == nil:
		fs.energy = missing
	default:
		fs.energy = pick(sourceAge(now, c.energy.GetHeader(), c.energyAt) <= c.cfg.StaleEnergy)
	}

	switch {
	case c.odo == nil || !c.odo.GetValid():
		fs.odometer = missing
	default:
		published := c.odo.GetHeader().GetPublishedMonoNs()
		if published <= 0 {
			published = c.odoAt
		}
		fs.odometer = pick(age(now, published) <= c.cfg.StaleOdometer)
	}

	switch {
	case c.health == nil:
		fs.system = missing
	default:
		fs.system = pick(c.healthFresh(now))
	}
	return fs
}

// build sklada DisplayState z biezacego stanu. Wyjscie jest niemutowalne, wiec za kazdym
// razem powstaje nowa wiadomosc; wiadomosci wejsciowe (np. Fault) sa tylko wspoldzielone,
// bo rdzenie i petla nigdy ich nie zmieniaja po publikacji.
func (c *Core) build(now int64) *displayGrpc.DisplayState {
	fs := c.evaluate(now)
	d := &displayGrpc.DisplayState{
		GearFreshness: fs.gear,
		Speed:         &displayGrpc.SpeedView{Freshness: fs.speed},
		Lights:        &displayGrpc.LightsView{Freshness: fs.lights},
		Battery:       &displayGrpc.BatteryView{Freshness: fs.battery},
		Energy:        &displayGrpc.EnergyView{Freshness: fs.energy},
		Odometer:      &displayGrpc.OdometerView{Freshness: fs.odometer},
		Faults:        &displayGrpc.FaultsView{MaxFaultsShown: uint32(c.cfg.MaxFaults)},
		System:        &displayGrpc.SystemView{Freshness: fs.system, DataLinkOk: fs.dataLinkOK},
	}

	// Wartosci grup (takze STALE: ekran pokazuje ostatnia wartosc przyciemniona); przed
	// pierwsza wiadomoscia pola maja wartosci zerowe, a swiezosc MISSING.
	if s := c.speed; s != nil {
		d.Speed.SpeedKmh = s.GetSpeedKmh()
	}
	if v := c.status; v != nil {
		d.Gear = v.GetGear()
		if v.GetLightsKnown() {
			d.Lights.Headlights = v.GetHeadlights()
			d.Lights.TurnLeft = v.GetTurnLeft()
			d.Lights.TurnRight = v.GetTurnRight()
			d.Lights.Hazard = v.GetHazard()
		}
	}
	if b := c.battery; b != nil {
		d.Battery.PowerKw = b.GetPowerKw()
		if b.SocPct != nil {
			soc := b.GetSocPct()
			d.Battery.SocPct = &soc
		}
		d.Battery.Stale = b.GetStale()
	}
	if e := c.energy; e != nil {
		d.Energy.AvgPowerKw = e.GetAvgPowerKw()
		if e.ConsumptionKwhPerKm != nil {
			cons := e.GetConsumptionKwhPerKm()
			d.Energy.ConsumptionKwhPerKm = &cons
		}
		d.Energy.Coverage = e.GetCoverage()
		d.Energy.IntervalS = e.GetIntervalS()
	}
	if o := c.odo; o != nil {
		d.Odometer.TotalKm = o.GetTotalKm()
		d.Odometer.Valid = o.GetValid()
	}
	if a := c.faults; a != nil {
		// ActiveFaults jest juz posortowane od najnowszej usterki (zadanie 16).
		fl := a.GetFaults()
		d.Faults.TotalActive = uint32(len(fl))
		if len(fl) > c.cfg.MaxFaults {
			fl = fl[:c.cfg.MaxFaults]
		}
		d.Faults.Top = append([]*faultsGrpc.Fault(nil), fl...)
	}
	if h := c.health; h != nil {
		d.System.Overall = h.GetOverall()
		d.System.Warnings = warningTexts(h.GetWarnings(), c.cfg.MaxWarnings)
	}

	d.Header = c.source(fs)
	return d
}

// source wybiera header.source_*: najnowsze zrodlo (source_mono_ns) sposrod grup FRESH, razem
// z jego czasem sciennym (pomiar opoznienia koniec-koniec). Grupy bez zrodla CAN (source 0,
// np. przebieg) i SystemHealth sie nie licza.
func (c *Core) source(fs freshSet) *commonGrpc.Header {
	best := &commonGrpc.Header{}
	consider := func(f commonGrpc.Freshness, h *commonGrpc.Header) {
		if f == commonGrpc.Freshness_FRESHNESS_FRESH && h.GetSourceMonoNs() > best.SourceMonoNs {
			best.SourceMonoNs, best.SourceUnixNs = h.GetSourceMonoNs(), h.GetSourceUnixNs()
		}
	}
	consider(fs.speed, c.speed.GetHeader())
	consider(fs.gear, c.status.GetHeader())
	consider(fs.lights, c.status.GetHeader())
	consider(fs.battery, c.battery.GetHeader())
	consider(fs.energy, c.energy.GetHeader())
	consider(fs.odometer, c.odo.GetHeader())
	return best
}

// warningTexts zwraca do max niepustych tekstow ostrzezen, najwazniejsze pierwsze
// (severity_level malejaco: FAILED, DEGRADED, INFO; przy rownej wadze zostaje kolejnosc z
// health-monitor). Ostrzezenia z pustym tekstem sa tylko dla metryk i nie trafiaja na ekran.
func warningTexts(ws []*healthGrpc.Warning, max int) []string {
	shown := make([]*healthGrpc.Warning, 0, len(ws))
	for _, w := range ws {
		if w.GetText() != "" {
			shown = append(shown, w)
		}
	}
	sort.SliceStable(shown, func(i, j int) bool { return shown[i].GetSeverityLevel() > shown[j].GetSeverityLevel() })
	if len(shown) > max {
		shown = shown[:max]
	}
	var out []string
	for _, w := range shown {
		out = append(out, w.GetText())
	}
	return out
}

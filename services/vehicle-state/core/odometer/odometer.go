// Package odometer to rdzen przebiegu vehicle-state (plan: docs/plan/13-core-odometer.md):
// calkuje predkosc z rdzenia speed metoda trapezow i mowi, kiedy przebieg trzeba zapisac.
//
// Rdzen jest czysty (G8): zadnej sieci, dysku, goroutyn ani time.Now(); "teraz" to argument
// nowMono, a czas probki to header.source_mono_ns wiadomosci Speed. Zapis pliku
// <state-dir>/odometer.json, wczytanie przy starcie, status FAILED/DEGRADED i tryby
// administracyjne robi powloka (odometer_*.go w pakiecie main): rdzen tylko ZADA zapisu
// (PersistRequested, FlushRequest) i dostaje wynik (Persisted, PersistFailed).
//
// Kolejnosc wywolan w powloce: OnSpeed/OnTick -> PersistRequested -> zapis -> Persisted albo
// PersistFailed. Rdzen implementuje core.SpeedConsumer i core.TickCore.
package odometer

import (
	"fmt"
	"math"
	"time"

	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// Name to nazwa rdzenia w logach i komunikatach o bledach konfiguracji.
const Name = "odometer"

// RetryInterval: po bledzie zapisu kolejna proba nie wczesniej niz po tym czasie (stala,
// nie flaga: regula zadania 13).
const RetryInterval = 5 * time.Second

// Config to parametry rdzenia (flagi z odometer_factory.go, domyslne w DefaultConfig).
type Config struct {
	PersistMinDeltaKm  float64       // zapis, gdy niezapisany dystans >= tyle [km]
	PersistMaxInterval time.Duration // zapis, gdy jest cokolwiek niezapisanego i minelo tyle od ostatniego zapisu
	MaxIntegrationGap  time.Duration // dt miedzy probkami wiekszy niz to = przerwa w danych, bez calkowania
	MaxPlausibleKm     float64       // wczytany przebieg musi byc < tyle [km]
	PublishInterval    time.Duration // okres publikacji Odometer na ticku
}

// DefaultConfig zwraca domyslne wartosci z zadania 13 (te same co w flagach i perla.yaml).
func DefaultConfig() Config {
	return Config{
		PersistMinDeltaKm:  0.1,
		PersistMaxInterval: 60 * time.Second,
		MaxIntegrationGap:  time.Second,
		MaxPlausibleKm:     1_000_000,
		PublishInterval:    500 * time.Millisecond,
	}
}

// Validate sprawdza konfiguracje; blad konczy start uslugi kodem 2 (G10).
func (c Config) Validate() error {
	if !(c.PersistMinDeltaKm > 0) || math.IsInf(c.PersistMinDeltaKm, 0) { // !(>0) lapie tez NaN
		return fmt.Errorf("-odometer-persist-min-delta-km must be a positive finite number, got %v", c.PersistMinDeltaKm)
	}
	if c.PersistMaxInterval <= 0 {
		return fmt.Errorf("-odometer-persist-max-interval must be positive, got %v", c.PersistMaxInterval)
	}
	if c.MaxIntegrationGap <= 0 {
		return fmt.Errorf("-odometer-max-integration-gap must be positive, got %v", c.MaxIntegrationGap)
	}
	if !(c.MaxPlausibleKm > 0) || math.IsInf(c.MaxPlausibleKm, 0) {
		return fmt.Errorf("-odometer-max-plausible-km must be a positive finite number, got %v", c.MaxPlausibleKm)
	}
	if c.PublishInterval <= 0 {
		return fmt.Errorf("-odometer-publish-interval must be positive, got %v", c.PublishInterval)
	}
	return nil
}

// sample to poprzednia probka predkosci.
type sample struct {
	kmh   float64
	mono  int64 // header.source_mono_ns
	valid bool
}

// Core calkuje przebieg. Nie jest bezpieczny dla wielu goroutyn (tylko petla vehicle-state).
type Core struct {
	cfg Config

	valid     bool    // false: nie ma wiarygodnego stanu z dysku (brak pliku albo uszkodzony)
	total     float64 // zapisany + niezapisany; przy valid=false liczony od 0
	persisted float64 // ostatnia wartosc znana jako zapisana na dysku

	prev     sample
	havePrev bool
	// header ostatniej probki: source_* publikowanego Odometer
	srcUnixNs, srcMonoNs int64

	started         bool
	lastPersistMono int64 // odniesienie dla PersistMaxInterval: ostatni zapis albo pierwsze zdarzenie
	retryAt         int64 // nie ponawiaj zapisu przed tym czasem (po bledzie)

	published   bool
	lastPubMono int64

	samples, gapsSkipped, persists, persistErrors uint64
}

var (
	_ core.SpeedConsumer = (*Core)(nil)
	_ core.TickCore      = (*Core)(nil)
)

// New tworzy rdzen. initialKm to przebieg wczytany z dysku (uzywany tylko przy valid=true i
// musi miescic sie w 0 <= km < MaxPlausibleKm); przy valid=false rdzen liczy od 0, publikuje
// valid=false i nigdy nie zada zapisu (do czasu, az tryb administracyjny naprawi plik i
// usluga wstanie ponownie).
func New(cfg Config, initialKm float64, valid bool) (*Core, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	c := &Core{cfg: cfg, valid: valid}
	if valid {
		if !(initialKm >= 0 && initialKm < cfg.MaxPlausibleKm) {
			return nil, fmt.Errorf("initial odometer %v km is outside 0..%v", initialKm, cfg.MaxPlausibleKm)
		}
		c.total, c.persisted = initialKm, initialKm
	}
	return c, nil
}

func (c *Core) Name() string { return Name }

// TotalKm to przebieg razem z niezapisanym dystansem.
func (c *Core) TotalKm() float64 { return c.total }

// PersistedKm to ostatnia wartosc zapisana na dysku (przy valid=false 0).
func (c *Core) PersistedKm() float64 { return c.persisted }

// Valid mowi, czy przebieg ma wiarygodny punkt wyjscia z dysku.
func (c *Core) Valid() bool { return c.valid }

// Stats zwraca narastajace liczniki: samples (odebrane probki Speed), gaps_skipped (probki z
// przerwa w danych albo nieparzystym czasem: bez calkowania), persists (udane zapisy),
// persist_errors (nieudane zapisy).
func (c *Core) Stats() map[string]uint64 {
	return map[string]uint64{
		"samples":        c.samples,
		"gaps_skipped":   c.gapsSkipped,
		"persists":       c.persists,
		"persist_errors": c.persistErrors,
	}
}

// touch ustawia odniesienie czasu dla PersistMaxInterval przy pierwszym zdarzeniu.
func (c *Core) touch(nowMono int64) {
	if !c.started {
		c.started, c.lastPersistMono = true, nowMono
	}
}

// OnSpeed calkuje jedna probke Speed (reguly 1-4 zadania 13). Czas probki to
// header.source_mono_ns. Nic nie publikuje: Odometer idzie na ticku i po zapisie.
func (c *Core) OnSpeed(s *vehicleGrpc.Speed, nowMono int64) []core.Output {
	c.touch(nowMono)
	c.samples++

	cur := sample{
		kmh:   math.Abs(s.GetSpeedKmh()), // predkosc ma byc >= 0; znak nie moze zmniejszyc przebiegu
		mono:  s.GetHeader().GetSourceMonoNs(),
		valid: s.GetValid(),
	}
	if math.IsNaN(cur.kmh) || math.IsInf(cur.kmh, 0) {
		cur.valid = false // nie wolno wpuscic NaN/Inf do sumy
	}
	if h := s.GetHeader(); h != nil && cur.mono >= c.srcMonoNs {
		c.srcUnixNs, c.srcMonoNs = h.GetSourceUnixNs(), cur.mono
	}

	// 1. biezaca albo poprzednia probka niewazna: zapamietaj i nie calkuj
	if !cur.valid || !c.havePrev || !c.prev.valid {
		c.prev, c.havePrev = cur, true
		return nil
	}

	// 2. dt <= 0 (duplikat albo przestawiona kolejnosc): probka jest ignorowana, poprzednia
	// zostaje. dt > max: przerwa w danych, nie doliczamy dystansu (inaczej ostatnia predkosc
	// zostalaby przemnozona przez czas awarii), ale wznawiamy od tej probki.
	dt := cur.mono - c.prev.mono
	if dt <= 0 {
		c.gapsSkipped++
		return nil
	}
	if dt > int64(c.cfg.MaxIntegrationGap) {
		c.gapsSkipped++
		c.prev = cur
		return nil
	}

	// 3. trapezy: dkm = (v_prev + v_cur) / 2 * dt / 3600 s (jak mileage.py, ale na czasie zrodla)
	dkm := (c.prev.kmh + cur.kmh) / 2 * (float64(dt) / float64(time.Second) / 3600)
	// 4. przebieg nigdy nie maleje
	if dkm > 0 {
		c.total += dkm
	}
	c.prev = cur
	return nil
}

// OnTick publikuje Odometer co PublishInterval (pierwszy raz od razu), takze przy valid=false,
// zeby odbiorcy znali ten stan.
func (c *Core) OnTick(nowMono int64) []core.Output {
	c.touch(nowMono)
	if c.published && nowMono-c.lastPubMono < int64(c.cfg.PublishInterval) {
		return nil
	}
	return []core.Output{c.publish(nowMono)}
}

func (c *Core) publish(nowMono int64) core.Output {
	c.published, c.lastPubMono = true, nowMono
	return &stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_Odometer{Odometer: &vehicleGrpc.Odometer{
		Header:      &commonGrpc.Header{SourceUnixNs: c.srcUnixNs, SourceMonoNs: c.srcMonoNs},
		TotalKm:     c.total,
		PersistedKm: c.persisted,
		Valid:       c.valid,
	}}}
}

// PersistRequested mowi, czy powloka ma teraz zapisac przebieg, i podaje wartosc do zapisu:
//   - niezapisany dystans >= PersistMinDeltaKm, albo
//   - jest cokolwiek niezapisanego i od ostatniego zapisu (albo startu) minelo PersistMaxInterval.
//
// Nigdy nie zada zapisu przy valid=false ani przed uplywem RetryInterval po bledzie zapisu.
func (c *Core) PersistRequested(nowMono int64) (km float64, ok bool) {
	c.touch(nowMono)
	if !c.valid || nowMono < c.retryAt {
		return 0, false
	}
	unpersisted := c.total - c.persisted
	if unpersisted >= c.cfg.PersistMinDeltaKm ||
		(unpersisted > 0 && nowMono-c.lastPersistMono >= int64(c.cfg.PersistMaxInterval)) {
		return c.total, true
	}
	return 0, false
}

// FlushRequest mowi, czy przy zamknieciu (Shutdown) jest co zapisac: valid i niezapisany
// dystans > 0. Ignoruje RetryInterval.
func (c *Core) FlushRequest() (km float64, ok bool) {
	if c.valid && c.total > c.persisted {
		return c.total, true
	}
	return 0, false
}

// Persisted zglasza udany zapis wartosci km. Zwraca Odometer do natychmiastowej publikacji
// (persisted_km sie zmienilo).
func (c *Core) Persisted(km float64, nowMono int64) []core.Output {
	c.touch(nowMono)
	if km > c.persisted {
		c.persisted = km
	}
	c.lastPersistMono, c.retryAt = nowMono, 0
	c.persists++
	return []core.Output{c.publish(nowMono)}
}

// PersistFailed zglasza nieudany zapis: przebieg zostaje w RAM, a kolejna prosba o zapis
// przyjdzie nie wczesniej niz po RetryInterval.
func (c *Core) PersistFailed(nowMono int64) {
	c.touch(nowMono)
	c.persistErrors++
	c.retryAt = nowMono + int64(RetryInterval)
}

package main

import (
	"flag"
	"log/slog"
	"sync/atomic"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core/odometer"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// odometerFactory to CoreFactory rdzenia przebiegu (zadanie 13). Siedzi w pakiecie main, a nie
// w core/odometer, bo odometr robi wejscie-wyjscie (plik <state-dir>/odometer.json): rdzen
// zostaje czysty (G8), a tutaj jest powloka wokol niego (odometerCore).
func odometerFactory(fl *flag.FlagSet) shell.CoreBuilder {
	d := odometer.DefaultConfig()
	var cfg odometer.Config
	fl.Float64Var(&cfg.PersistMinDeltaKm, "odometer-persist-min-delta-km", d.PersistMinDeltaKm, "odometer: write the mileage file when this many km are unpersisted")
	fl.DurationVar(&cfg.PersistMaxInterval, "odometer-persist-max-interval", d.PersistMaxInterval, "odometer: write the mileage file at least this often while any distance is unpersisted")
	fl.DurationVar(&cfg.MaxIntegrationGap, "odometer-max-integration-gap", d.MaxIntegrationGap, "odometer: no integration across a gap between speed samples longer than this")
	fl.Float64Var(&cfg.MaxPlausibleKm, "odometer-max-plausible-km", d.MaxPlausibleKm, "odometer: a stored mileage at or above this is treated as corrupt")
	fl.DurationVar(&cfg.PublishInterval, "odometer-publish-interval", d.PublishInterval, "odometer: how often the Odometer state is published")
	return func(env core.Env) (core.Core, error) {
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
		return newOdometerCore(cfg, env.StateDir(), clock.Real())
	}
}

// odometerCore to rdzen przebiegu z zapisem pliku: opakowuje czysty odometer.Core i robi to,
// o co on prosi (PersistRequested, FlushRequest). Implementuje SpeedConsumer, TickCore,
// Shutdowner i StatusSource; wszystko poza Status jest wolane tylko z goroutyny petli.
type odometerCore struct {
	core *odometer.Core
	path string
	clk  clock.Clock // czas scienny do written_unix_ns

	// loadReason != "": stan z dysku jest niewazny (FAILED do czasu naprawy trybem administracyjnym)
	loadReason string
	// persistFailing: ostatni zapis sie nie udal (DEGRADED); czytane tez spoza petli (Status)
	persistFailing atomic.Bool

	limiter *logging.Limiter
}

var (
	_ core.SpeedConsumer = (*odometerCore)(nil)
	_ core.TickCore      = (*odometerCore)(nil)
	_ core.Shutdowner    = (*odometerCore)(nil)
	_ core.StatusSource  = (*odometerCore)(nil)
)

// newOdometerCore wczytuje plik przebiegu i buduje rdzen (reguly wczytania z zadania 13):
//   - poprawny plik: valid=true, start z jego wartosci,
//   - brak pliku: valid=false, FAILED "no odometer state, import required", plik nie powstaje,
//   - plik uszkodzony albo spoza zakresu: valid=false, FAILED "odometer state corrupted",
//     plik jest przemianowany na odometer.json.corrupt-<unix> (nigdy po cichu nadpisany),
//   - plik nieczytelny (I/O, uprawnienia): valid=false, FAILED "odometer state unreadable".
//
// Przy valid=false rdzen liczy od 0 i nigdy nie zapisuje pliku. Nie zwraca bledu dla
// zlego stanu pliku: usluga ma dzialac i pokazywac FAILED (nie wolno zgadywac przebiegu).
func newOdometerCore(cfg odometer.Config, stateDir string, clk clock.Clock) (*odometerCore, error) {
	path := odometerPath(stateDir)
	l := readState(path, cfg.MaxPlausibleKm)
	o := &odometerCore{path: path, clk: clk, limiter: logging.NewLimiter(clk)}

	switch l.status {
	case stateValid:
		slog.Info("odometer state loaded", "path", path, "total_km", l.km)
	case stateMissing:
		slog.Error("no odometer state: import the legacy mileage with --odometer-import-legacy or set it with --odometer-set-total-km",
			"path", path)
	case stateCorrupt:
		if moved, err := quarantine(path, clk.Now()); err != nil {
			slog.Error("odometer state corrupted and could not be moved aside", "path", path, "detail", l.detail, "err", err)
		} else {
			slog.Error("odometer state corrupted, moved aside", "path", path, "moved_to", moved, "detail", l.detail)
		}
	case stateUnreadable:
		slog.Error("odometer state unreadable", "path", path, "err", l.err)
	}
	o.loadReason = l.failedReason()

	c, err := odometer.New(cfg, l.km, l.status == stateValid)
	if err != nil {
		return nil, err
	}
	o.core = c
	return o, nil
}

func (o *odometerCore) Name() string { return odometer.Name }

// Stats deleguje do rdzenia (samples, gaps_skipped, persists, persist_errors).
func (o *odometerCore) Stats() map[string]uint64 { return o.core.Stats() }

// Status (core.StatusSource): FAILED bez waznego stanu z dysku, DEGRADED przy bledzie zapisu.
// Bezpieczne dla wielu goroutyn: czyta tylko pola niezmienne i atomic.
func (o *odometerCore) Status() (healthGrpc.HealthState, string) {
	switch {
	case o.loadReason != "":
		return healthGrpc.HealthState_HEALTH_STATE_FAILED, o.loadReason
	case o.persistFailing.Load():
		return healthGrpc.HealthState_HEALTH_STATE_DEGRADED, reasonPersistFailed
	}
	return healthGrpc.HealthState_HEALTH_STATE_OK, ""
}

func (o *odometerCore) OnSpeed(s *vehicleGrpc.Speed, nowMono int64) []core.Output {
	o.core.OnSpeed(s, nowMono)
	return o.persistIfRequested(nowMono)
}

// OnTick: najpierw ewentualny zapis (jego Odometer wychodzi od razu), potem publikacja z ticka
// (rdzen pominie ja, gdy zapis przed chwila opublikowal ten sam stan).
func (o *odometerCore) OnTick(nowMono int64) []core.Output {
	outs := o.persistIfRequested(nowMono)
	return append(outs, o.core.OnTick(nowMono)...)
}

// persistIfRequested zapisuje przebieg, gdy rdzen o to prosi. Blad zapisu zostawia wartosc w
// RAM, ustawia DEGRADED i licznik persist_errors; rdzen ponowi probe po odometer.RetryInterval.
func (o *odometerCore) persistIfRequested(nowMono int64) []core.Output {
	km, ok := o.core.PersistRequested(nowMono)
	if !ok {
		return nil
	}
	if err := writeState(o.path, km, o.clk.Now()); err != nil {
		o.core.PersistFailed(nowMono)
		o.persistFailing.Store(true)
		if allow, suppressed := o.limiter.Allow("persist_failed"); allow {
			slog.Error("odometer persist failed, keeping the value in memory and retrying",
				"path", o.path, "total_km", km, "retry_in", odometer.RetryInterval, "err", err, "suppressed", suppressed)
		}
		return nil
	}
	if o.persistFailing.Swap(false) {
		slog.Info("odometer persist recovered", "path", o.path, "total_km", km)
	}
	return o.core.Persisted(km, nowMono)
}

// Shutdown (core.Shutdowner, SIGTERM): zapisuje niezapisany dystans, bez wzgledu na progi
// i na RetryInterval. Wolno blokowac (unit: TimeoutStopSec=10).
func (o *odometerCore) Shutdown() {
	km, ok := o.core.FlushRequest()
	if !ok {
		return
	}
	if err := writeState(o.path, km, o.clk.Now()); err != nil {
		o.persistFailing.Store(true)
		slog.Error("odometer flush on shutdown failed, unpersisted distance is lost",
			"path", o.path, "total_km", km, "persisted_km", o.core.PersistedKm(), "err", err)
		return
	}
	slog.Info("odometer flushed on shutdown", "path", o.path, "total_km", km)
}

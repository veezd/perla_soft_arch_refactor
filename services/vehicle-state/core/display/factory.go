package display

import (
	"flag"
	"fmt"
	"time"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// Factory rejestruje flagi -display-* (nazwy i domyslne wg zadania 18) i zwraca CoreBuilder.
// Fabryka siedzi w pakiecie rdzenia: shell nie importuje core/display, wiec cyklu nie ma.
// Blad walidacji z CoreBuilder konczy start kodem 2.
var Factory shell.CoreFactory = func(fs *flag.FlagSet) shell.CoreBuilder {
	c := DefaultConfig()
	fs.DurationVar(&c.MinInterval, "display-min-interval", c.MinInterval, "display core: minimum interval between display states (33ms = max ~30 Hz)")
	fs.DurationVar(&c.MaxInterval, "display-max-interval", c.MaxInterval, "display core: maximum interval between display states (heartbeat)")
	fs.DurationVar(&c.StaleSpeed, "display-stale-after-speed", c.StaleSpeed, "display core: speed source older than this = STALE")
	fs.DurationVar(&c.StaleBattery, "display-stale-after-battery", c.StaleBattery, "display core: battery source older than this = STALE")
	fs.DurationVar(&c.StaleEnergy, "display-stale-after-energy", c.StaleEnergy, "display core: energy window source older than this = STALE")
	fs.DurationVar(&c.StaleOdometer, "display-stale-after-odometer", c.StaleOdometer, "display core: odometer published longer ago than this = STALE")
	fs.DurationVar(&c.StaleSystem, "display-stale-after-system", c.StaleSystem, "display core: SystemHealth received longer ago than this = STALE")
	fs.IntVar(&c.MaxFaults, "display-max-faults", c.MaxFaults, "display core: number of newest active faults shown (faults.top)")
	fs.IntVar(&c.MaxWarnings, "display-max-warnings", c.MaxWarnings, "display core: number of system warnings shown")
	return func(env core.Env) (core.Core, error) {
		if err := c.validate(); err != nil {
			return nil, err
		}
		return New(c, env), nil
	}
}

// validate sprawdza ustawienia: czasy dodatnie, heartbeat nie krotszy niz minimalny odstep,
// liczby dodatnie.
func (c Config) validate() error {
	for _, d := range []struct {
		flag  string
		value time.Duration
	}{
		{"-display-min-interval", c.MinInterval},
		{"-display-max-interval", c.MaxInterval},
		{"-display-stale-after-speed", c.StaleSpeed},
		{"-display-stale-after-battery", c.StaleBattery},
		{"-display-stale-after-energy", c.StaleEnergy},
		{"-display-stale-after-odometer", c.StaleOdometer},
		{"-display-stale-after-system", c.StaleSystem},
	} {
		if d.value <= 0 {
			return fmt.Errorf("%s must be positive, got %v", d.flag, d.value)
		}
	}
	if c.MaxInterval < c.MinInterval {
		return fmt.Errorf("-display-max-interval (%v) must not be shorter than -display-min-interval (%v)", c.MaxInterval, c.MinInterval)
	}
	if c.MaxFaults <= 0 {
		return fmt.Errorf("-display-max-faults must be positive, got %d", c.MaxFaults)
	}
	if c.MaxWarnings <= 0 {
		return fmt.Errorf("-display-max-warnings must be positive, got %d", c.MaxWarnings)
	}
	return nil
}

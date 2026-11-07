package energy

import (
	"flag"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// Factory rejestruje flagi -energy-* (nazwy i domyslne wg zadania 15) i zwraca CoreBuilder.
// Fabryka siedzi w pakiecie rdzenia: shell nie importuje core/energy, wiec cyklu nie ma.
// Blad walidacji z CoreBuilder konczy start kodem 2.
var Factory shell.CoreFactory = func(fs *flag.FlagSet) shell.CoreBuilder {
	d := DefaultConfig()
	var c Config
	fs.DurationVar(&c.Interval, "energy-interval", d.Interval, "energy core: length of the moving window")
	fs.DurationVar(&c.ReportPeriod, "energy-report-period", d.ReportPeriod, "energy core: publish the window at most this often (by sample time)")
	fs.DurationVar(&c.MaxGap, "energy-max-gap", d.MaxGap, "energy core: a longer gap between power samples is cut out of energy, time and distance")
	fs.Float64Var(&c.MinDistanceKm, "energy-min-distance-km", d.MinDistanceKm, "energy core: consumption [kWh/km] only when the window distance is at least this [km]")
	return func(core.Env) (core.Core, error) {
		if err := c.Validate(); err != nil {
			return nil, err
		}
		return New(c), nil
	}
}

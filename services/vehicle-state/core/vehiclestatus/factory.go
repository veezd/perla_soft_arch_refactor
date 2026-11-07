package vehiclestatus

import (
	"flag"
	"fmt"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/candb"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// Factory rejestruje flagi -status-* (nazwy i domyslne wg zadania 17) i zwraca CoreBuilder.
// Fabryka siedzi w pakiecie rdzenia: shell nie importuje core/vehiclestatus, wiec cyklu nie ma.
// Blad walidacji z CoreBuilder konczy start kodem 2.
var Factory shell.CoreFactory = func(fs *flag.FlagSet) shell.CoreBuilder {
	var c Config
	fs.StringVar(&c.ControlFrame, "status-control-frame", "Dashboard_Control", "vehicle status core: DBC name of the frame with the gear")
	fs.StringVar(&c.GearSignal, "status-gear-signal", "PRND", "vehicle status core: gear signal (0 P, 1 R, 2 N, 3 D)")
	fs.StringVar(&c.LightsFrame, "status-lights-frame", "Dashboard_Lights", "vehicle status core: DBC name of the event-driven lights frame")
	fs.DurationVar(&c.GearStaleAfter, "status-gear-stale-after", 500*time.Millisecond, "vehicle status core: gear frame older than this = gear_freshness STALE")
	return func(core.Env) (core.Core, error) {
		if err := c.validate(); err != nil {
			return nil, err
		}
		return New(c), nil
	}
}

// validate sprawdza ustawienia; sygnaly musza istniec w ramkach z DBC (gdy sama ramka nie
// istnieje, blad zglasza powloka przy rozwiazywaniu nazw ramek).
func (c Config) validate() error {
	for _, n := range []struct{ flag, value string }{
		{"-status-control-frame", c.ControlFrame},
		{"-status-gear-signal", c.GearSignal},
		{"-status-lights-frame", c.LightsFrame},
	} {
		if n.value == "" {
			return fmt.Errorf("%s must not be empty", n.flag)
		}
	}
	if c.ControlFrame == c.LightsFrame {
		return fmt.Errorf("-status-control-frame and -status-lights-frame must differ, both are %q", c.ControlFrame)
	}
	if c.GearStaleAfter <= 0 {
		return fmt.Errorf("-status-gear-stale-after must be positive, got %v", c.GearStaleAfter)
	}
	if _, ok := candb.MessageByName(c.ControlFrame); ok && !candb.HasSignal(c.ControlFrame, c.GearSignal) {
		return fmt.Errorf("signal %q is not in frame %q of the DBC", c.GearSignal, c.ControlFrame)
	}
	if _, ok := candb.MessageByName(c.LightsFrame); ok {
		for _, s := range []string{sigHeadlights, sigTurnLeft, sigTurnRight, sigEmergency} {
			if !candb.HasSignal(c.LightsFrame, s) {
				return fmt.Errorf("signal %q is not in frame %q of the DBC", s, c.LightsFrame)
			}
		}
	}
	return nil
}

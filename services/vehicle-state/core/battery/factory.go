package battery

import (
	"flag"
	"fmt"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/candb"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// Factory rejestruje flagi -battery-* (nazwy i domyslne wg zadania 14) i zwraca CoreBuilder.
// Fabryka siedzi w pakiecie rdzenia: shell nie importuje core/battery, wiec cyklu nie ma.
// Blad walidacji z CoreBuilder konczy start kodem 2.
var Factory shell.CoreFactory = func(fs *flag.FlagSet) shell.CoreBuilder {
	var c Config
	fs.StringVar(&c.Frame, "battery-frame", "BMSMaster_JK_Pack", "battery core: DBC name of the JK pack frame")
	fs.StringVar(&c.SignalVoltage, "battery-signal-voltage", "BMSMaster_JK_PackVoltage", "battery core: pack voltage signal [V]")
	fs.StringVar(&c.SignalCurrent, "battery-signal-current", "BMSMaster_JK_PackCurrent", "battery core: pack current signal [A], JK's own sign")
	fs.StringVar(&c.SignalSOC, "battery-signal-soc", "BMSMaster_JK_SOC", "battery core: state of charge signal [%]")
	fs.StringVar(&c.SignalSOH, "battery-signal-soh", "BMSMaster_JK_SOH", "battery core: state of health signal [%]")
	fs.StringVar(&c.SignalStatusFlags, "battery-signal-status-flags", "BMSMaster_JK_StatusFlags", "battery core: status flags signal")
	fs.IntVar(&c.CurrentSign, "battery-current-sign", -1, "battery core: current_a = sign * pack current so that positive = discharge (only 1 or -1)")
	fs.IntVar(&c.JKCommErrorBit, "battery-jk-comm-error-bit", 6, "battery core: StatusFlags bit that means JK comm error (0..31)")
	fs.DurationVar(&c.StaleAfter, "battery-stale-after", 3*time.Second, "battery core: no frame for this long = stale (NO_FRESH_FRAME)")
	return func(core.Env) (core.Core, error) {
		if err := c.validate(); err != nil {
			return nil, err
		}
		return New(c), nil
	}
}

// validate sprawdza ustawienia; nazwy sygnalow musza istniec w ramce z DBC (gdy sama ramka
// nie istnieje, blad zglasza powloka przy rozwiazywaniu nazw ramek).
func (c Config) validate() error {
	for _, n := range []struct{ flag, value string }{
		{"-battery-frame", c.Frame},
		{"-battery-signal-voltage", c.SignalVoltage},
		{"-battery-signal-current", c.SignalCurrent},
		{"-battery-signal-soc", c.SignalSOC},
		{"-battery-signal-soh", c.SignalSOH},
		{"-battery-signal-status-flags", c.SignalStatusFlags},
	} {
		if n.value == "" {
			return fmt.Errorf("%s must not be empty", n.flag)
		}
	}
	if c.CurrentSign != 1 && c.CurrentSign != -1 {
		return fmt.Errorf("-battery-current-sign must be 1 or -1, got %d", c.CurrentSign)
	}
	if c.JKCommErrorBit < 0 || c.JKCommErrorBit > 31 {
		return fmt.Errorf("-battery-jk-comm-error-bit must be 0..31, got %d", c.JKCommErrorBit)
	}
	if c.StaleAfter <= 0 {
		return fmt.Errorf("-battery-stale-after must be positive, got %v", c.StaleAfter)
	}
	if _, ok := candb.MessageByName(c.Frame); ok {
		for _, s := range []string{c.SignalVoltage, c.SignalCurrent, c.SignalSOC, c.SignalSOH, c.SignalStatusFlags} {
			if !candb.HasSignal(c.Frame, s) {
				return fmt.Errorf("signal %q is not in frame %q of the DBC", s, c.Frame)
			}
		}
	}
	return nil
}

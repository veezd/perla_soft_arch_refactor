package speed

import (
	"flag"
	"fmt"

	"github.com/Eko-Energia/Perla-main/services/internal/candb"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// Factory rejestruje flagi rdzenia predkosci (zadanie 12) i zwraca jego CoreBuilder. Lezy w
// pakiecie rdzenia, bo shell importuje tylko pakiet core (nie core/speed), wiec cyklu nie ma;
// logika rdzenia (speed.go) pozostaje czysta, a flagi i walidacja wzgledem DBC sa tutaj.
//
// Nieistniejaca ramka to blad powloki (kod 2 z lista wszystkich nieznanych nazw); tutaj
// sprawdzamy sygnal w ramce, ktora w DBC jest: literowka w nazwie sygnalu inaczej dawalaby
// po cichu tylko bad_frames.
func Factory(fs *flag.FlagSet) shell.CoreBuilder {
	d := DefaultConfig()
	cfg := Config{}
	fs.StringVar(&cfg.LeftFrame, "speed-left-frame", d.LeftFrame, "DBC frame with the left motor RPM")
	fs.StringVar(&cfg.LeftSignal, "speed-left-signal", d.LeftSignal, "signal with the left motor RPM")
	fs.StringVar(&cfg.RightFrame, "speed-right-frame", d.RightFrame, "DBC frame with the right motor RPM")
	fs.StringVar(&cfg.RightSignal, "speed-right-signal", d.RightSignal, "signal with the right motor RPM")
	fs.Float64Var(&cfg.KmhPerRPM, "kmh-per-rpm", d.KmhPerRPM, "km/h per 1 motor RPM (wheel radius and gear ratio)")
	fs.DurationVar(&cfg.MotorStaleAfter, "motor-stale-after", d.MotorStaleAfter, "a motor with no frame for longer than this is not used")
	fs.DurationVar(&cfg.MinPublishInterval, "speed-min-publish-interval", d.MinPublishInterval, "minimum interval between speed updates")
	return func(core.Env) (core.Core, error) {
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
		for _, m := range []struct{ flag, frame, signal string }{
			{"-speed-left-signal", cfg.LeftFrame, cfg.LeftSignal},
			{"-speed-right-signal", cfg.RightFrame, cfg.RightSignal},
		} {
			if _, ok := candb.MessageByName(m.frame); ok && !candb.HasSignal(m.frame, m.signal) {
				return nil, fmt.Errorf("%s: frame %s has no signal %q in the DBC", m.flag, m.frame, m.signal)
			}
		}
		return New(cfg)
	}
}

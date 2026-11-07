package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/candb"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core/faults"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// faultsFactory to CoreFactory rdzenia usterek (zadanie 16). Siedzi w pakiecie main, a nie
// w core/faults, bo robi wejscie-wyjscie (odczyt errors.csv) i zna DBC: rdzen zostaje czysty
// (G8). Sufiksy ramek usterek bierze z Env.FaultSuffixes() (flaga -faults-suffixes powloki),
// wiec nie ma wlasnej flagi sufiksow.
func faultsFactory(fl *flag.FlagSet) shell.CoreBuilder {
	errorsCSV := fl.String("faults-errors-csv", "", "fault code names (frame_name,code,name); empty or a missing file = names unknown")
	rawFallback := fl.Bool("faults-raw-fallback", true, "frames without signals: take the fault code from bytes 0-1 of raw_data (little-endian)")
	grace := fl.Duration("faults-startup-grace", 5*time.Second, "after start, events get restored=true for this long (cached frames from can-bridge)")
	maxActive := fl.Int("faults-max-active", 64, "max active faults, the oldest beyond it are dropped from the list")
	autoClear := fl.String("faults-auto-clear", "", "optional auto-clear: suffix=duration list, e.g. _NODE=10s (empty = off)")
	nodeSilence := fl.String("faults-node-silence", "", "optional node silence: frame=period list, e.g. MPPT_NODE=1s; no frame for 3 periods = fault (empty = off)")

	return func(env core.Env) (core.Core, error) {
		autoRules, err := faults.ParseAutoClear(*autoClear)
		if err != nil {
			return nil, err
		}
		silence, err := faults.ParseNodeSilence(*nodeSilence)
		if err != nil {
			return nil, err
		}
		for _, s := range silence {
			if _, ok := candb.IDByName(s.Frame); !ok {
				return nil, fmt.Errorf("-faults-node-silence: frame %q is not in the DBC", s.Frame)
			}
		}
		names, err := loadErrorsCSV(*errorsCSV)
		if err != nil {
			return nil, err
		}
		return faults.New(faults.Config{
			Suffixes:     env.FaultSuffixes(),
			Names:        names,
			RawFallback:  *rawFallback,
			StartupGrace: *grace,
			MaxActive:    *maxActive,
			AutoClear:    autoRules,
			NodeSilence:  silence,
		})
	}
}

// loadErrorsCSV wczytuje tabele nazw usterek raz, przy starcie. Pusta sciezka i brak pliku to
// nie blad (errors.csv dojdzie z przyszla wersja CAN-DATABASE): usterki pokazuja wezel i kod.
// Plik, ktorego nie da sie odczytac albo ma zly naglowek, to blad konfiguracji.
func loadErrorsCSV(path string) (faults.Names, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		slog.Info("fault names file not found, faults will show node and code only", "path", path)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("-faults-errors-csv: %w", err)
	}
	defer f.Close()
	names, skipped, err := faults.ParseErrorsCSV(f)
	if err != nil {
		return nil, fmt.Errorf("-faults-errors-csv %s: %w", path, err)
	}
	if skipped > 0 {
		slog.Warn("fault names file has unreadable rows, skipped", "path", path, "skipped", skipped)
	}
	slog.Info("fault names loaded", "path", path, "entries", len(names))
	return names, nil
}

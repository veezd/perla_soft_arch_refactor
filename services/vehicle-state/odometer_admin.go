package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core/odometer"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// Tryby administracyjne odometru (zadanie 13): flagi tego samego pliku binarnego, uruchamiane
// przy ZATRZYMANEJ usludze. Wykonuja sie w realMain zaraz po sparsowaniu flag i konczy sie
// wtedy proces, wiec usluga nie startuje. Kody wyjscia: 0 = zrobione, 2 = niepoprawne dane
// albo flagi (nic nie zapisano), 1 = blad wejscia-wyjscia.

const (
	flagImportLegacy = "odometer-import-legacy"
	flagSetTotalKm   = "odometer-set-total-km"
	flagShow         = "odometer-show"
)

// odometerAdmin trzyma flagi trybow administracyjnych. Rejestruje je przez register na tym
// samym FlagSet co flagi rdzeni, zeby -h je pokazywal, a parser je znal.
type odometerAdmin struct {
	fs  *flag.FlagSet
	out io.Writer
	clk clock.Clock

	importLegacy, setTotalKm *string
	show                     *bool
}

func newOdometerAdmin(out io.Writer, clk clock.Clock) *odometerAdmin {
	return &odometerAdmin{out: out, clk: clk}
}

// register ma sygnature shell.CoreFactory, ale nie dodaje rdzenia: zwraca nil-owy builder,
// ktory realMain usuwa z cfg.Builders zaraz po parsowaniu (patrz tam).
func (a *odometerAdmin) register(fs *flag.FlagSet) shell.CoreBuilder {
	a.fs = fs
	a.importLegacy = fs.String(flagImportLegacy, "", "admin (service stopped): read the mileage from a legacy rpi_utilities mileage.txt, write <state-dir>/odometer.json, print old/new and exit")
	a.setTotalKm = fs.String(flagSetTotalKm, "", "admin (service stopped): write this odometer value [km] to <state-dir>/odometer.json, print old/new and exit")
	a.show = fs.Bool(flagShow, false, "admin: print <state-dir>/odometer.json and whether it is valid, then exit")
	return nil
}

// requested zwraca nazwy ustawionych flag administracyjnych (po sparsowaniu). Flaga ustawiona
// jawnie na pusty tekst tez sie liczy (to blad danych, nie brak trybu); -odometer-show=false
// to nie tryb.
func (a *odometerAdmin) requested() []string {
	var set []string
	a.fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case flagImportLegacy, flagSetTotalKm:
			set = append(set, "-"+f.Name)
		case flagShow:
			if *a.show {
				set = append(set, "-"+f.Name)
			}
		}
	})
	return set
}

// maxPlausibleKm bierze granice z -odometer-max-plausible-km (gdy flaga rdzenia jest
// zarejestrowana), inaczej z domyslnej konfiguracji.
func (a *odometerAdmin) maxPlausibleKm() float64 {
	if f := a.fs.Lookup("odometer-max-plausible-km"); f != nil {
		if v, err := strconv.ParseFloat(f.Value.String(), 64); err == nil && v > 0 {
			return v
		}
	}
	return odometer.DefaultConfig().MaxPlausibleKm
}

// run wykonuje zadany tryb i zwraca kod wyjscia procesu. Wynik idzie na a.out, bledy na stderr.
func (a *odometerAdmin) run(stateDir string, stderr io.Writer) int {
	modes := a.requested()
	if len(modes) > 1 {
		fmt.Fprintf(stderr, "vehicle-state: only one of %s may be given\n", strings.Join(modes, ", "))
		return 2
	}
	path := odometerPath(stateDir)
	maxKm := a.maxPlausibleKm()

	switch modes[0] {
	case "-" + flagShow:
		return a.runShow(path, maxKm)
	case "-" + flagSetTotalKm:
		km, err := strconv.ParseFloat(strings.TrimSpace(*a.setTotalKm), 64)
		if err != nil {
			fmt.Fprintf(stderr, "vehicle-state: -%s %q is not a number\n", flagSetTotalKm, *a.setTotalKm)
			return 2
		}
		if !inRange(km, maxKm) {
			fmt.Fprintf(stderr, "vehicle-state: -%s %v is outside 0..%v km\n", flagSetTotalKm, km, maxKm)
			return 2
		}
		return a.writeNew(path, stateDir, km, stderr)
	default: // -odometer-import-legacy
		content, err := readLegacyFile(*a.importLegacy)
		if err != nil {
			fmt.Fprintf(stderr, "vehicle-state: -%s: %v\n", flagImportLegacy, err)
			return 1
		}
		km, err := parseLegacyMileage(content, maxKm)
		if err != nil {
			fmt.Fprintf(stderr, "vehicle-state: -%s %s: %v\n", flagImportLegacy, *a.importLegacy, err)
			return 2
		}
		return a.writeNew(path, stateDir, km, stderr)
	}
}

// readLegacyFile czyta maly plik mileage.txt (wiekszy niz limit to nie jest ten plik).
func readLegacyFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, odometerMaxFileLen+1))
	if err != nil {
		return "", err
	}
	if len(raw) > odometerMaxFileLen {
		return "", errors.New("file is too large to be a mileage file")
	}
	return string(raw), nil
}

func formatKm(km float64) string { return strconv.FormatFloat(km, 'f', -1, 64) + " km" }

// describeOld opisuje dotychczasowy stan pliku do wydruku "old".
func describeOld(l loadedState) string {
	switch l.status {
	case stateValid:
		return formatKm(l.km)
	case stateMissing:
		return "none (no state file)"
	case stateCorrupt:
		return "invalid (" + l.detail + ")"
	}
	return "unreadable (" + l.detail + ")"
}

// writeNew zapisuje nowa wartosc, drukuje old/new i zwraca kod wyjscia. Uszkodzony stary
// plik jest najpierw przemianowany na .corrupt-<unix> (nigdy po cichu nadpisany); nieczytelnego
// pliku nie ruszamy.
func (a *odometerAdmin) writeNew(path, stateDir string, km float64, stderr io.Writer) int {
	old := readState(path, a.maxPlausibleKm())
	if old.status == stateUnreadable {
		fmt.Fprintf(stderr, "vehicle-state: cannot read %s, not overwriting it: %s\n", path, old.detail)
		return 1
	}
	moved := ""
	if old.status == stateCorrupt {
		var err error
		if moved, err = quarantine(path, a.clk.Now()); err != nil {
			fmt.Fprintf(stderr, "vehicle-state: cannot move the corrupt %s aside: %v\n", path, err)
			return 1
		}
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		fmt.Fprintf(stderr, "vehicle-state: %v\n", err)
		return 1
	}
	if err := writeState(path, km, a.clk.Now()); err != nil {
		fmt.Fprintf(stderr, "vehicle-state: cannot write %s: %v\n", path, err)
		return 1
	}
	fmt.Fprintf(a.out, "state file: %s\n", path)
	fmt.Fprintf(a.out, "old: %s\n", describeOld(old))
	if moved != "" {
		fmt.Fprintf(a.out, "moved the invalid file to: %s\n", moved)
	}
	fmt.Fprintf(a.out, "new: %s\n", formatKm(km))
	return 0
}

// runShow drukuje plik i jego poprawnosc (zawsze kod 0: to odczyt, nic nie zmienia na dysku).
func (a *odometerAdmin) runShow(path string, maxKm float64) int {
	l := readState(path, maxKm)
	fmt.Fprintf(a.out, "state file: %s\n", path)
	switch l.status {
	case stateValid:
		fmt.Fprintln(a.out, "valid: yes")
		fmt.Fprintf(a.out, "total_km: %s\n", strconv.FormatFloat(l.km, 'f', -1, 64))
		if l.written != 0 {
			fmt.Fprintf(a.out, "written: %s\n", time.Unix(0, l.written).UTC().Format(time.RFC3339))
		}
	case stateMissing:
		fmt.Fprintln(a.out, "valid: no (no state file; the service would be FAILED: "+reasonNoOdometerState+")")
	case stateCorrupt:
		fmt.Fprintf(a.out, "valid: no (%s; the service would move it aside and be FAILED)\n", l.detail)
	case stateUnreadable:
		fmt.Fprintf(a.out, "valid: no (unreadable: %s)\n", l.detail)
	}
	if len(l.raw) > 0 {
		fmt.Fprintf(a.out, "content: %s\n", strings.TrimSpace(string(l.raw)))
	}
	return 0
}

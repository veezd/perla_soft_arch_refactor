package vehiclestatus

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Eko-Energia/Perla-main/services/internal/candb"
)

// Test zgodnosci z DBC (wiersz 8): tabele z tables.go musza byc rowne tabelom VAL_ z
// can-db/CAN_DB.dbc (przez candb.ValueTable). Zmiana VAL_ w DBC bez zmiany kodu (nowa wartosc,
// usunieta wartosc, zmieniona nazwa) wywala ten test. Wymaga `scripts/generate.sh` (pakiet candb/gen).

// normalize sprowadza nazwe do postaci porownywalnej: wielkie litery, bez podkreslen, wiec
// "HIGHBEAMS" z DBC i "HEADLIGHTS_HIGH_BEAMS" z enuma (po zdjeciu prefiksu) to to samo.
func normalize(s string) string {
	return strings.ReplaceAll(strings.ToUpper(s), "_", "")
}

// enumNames zamienia tabele kodu na wartosc -> znormalizowana nazwa enuma (bez prefiksu).
func enumNames[T fmt.Stringer](table map[int64]T, prefix string) map[int64]string {
	out := make(map[int64]string, len(table))
	for v, e := range table {
		out[v] = normalize(strings.TrimPrefix(e.String(), prefix))
	}
	return out
}

// boolNames: hazard to bool, a VAL_ 994 Emergency ma OFF/ON.
func boolNames(table map[int64]bool) map[int64]string {
	out := make(map[int64]string, len(table))
	for v, b := range table {
		out[v] = map[bool]string{false: "OFF", true: "ON"}[b]
	}
	return out
}

// diffTables zwraca roznice miedzy tabela kodu a tabela DBC (puste = zgodne).
func diffTables(code, dbc map[int64]string) []string {
	var diffs []string
	for v, name := range code {
		d, ok := dbc[v]
		switch {
		case !ok:
			diffs = append(diffs, fmt.Sprintf("value %d (%s) is in the code but not in the DBC", v, name))
		case normalize(d) != name:
			diffs = append(diffs, fmt.Sprintf("value %d: code %q, DBC %q", v, name, d))
		}
	}
	for v, d := range dbc {
		if _, ok := code[v]; !ok {
			diffs = append(diffs, fmt.Sprintf("value %d (%q) is in the DBC but not in the code", v, d))
		}
	}
	slices.Sort(diffs)
	return diffs
}

func TestTablesMatchDBC(t *testing.T) {
	cfg := testConfig()
	tests := []struct {
		name          string
		frame, signal string
		code          map[int64]string
	}{
		{"VAL_ 993 PRND", cfg.ControlFrame, cfg.GearSignal, enumNames(gearTable, "GEAR_")},
		{"VAL_ 994 Headlights", cfg.LightsFrame, sigHeadlights, enumNames(headlightsTable, "HEADLIGHTS_")},
		{"VAL_ 994 TurnSignal_Left", cfg.LightsFrame, sigTurnLeft, enumNames(turnSignalTable, "TURN_SIGNAL_")},
		{"VAL_ 994 TurnSignal_Right", cfg.LightsFrame, sigTurnRight, enumNames(turnSignalTable, "TURN_SIGNAL_")},
		{"VAL_ 994 Emergency", cfg.LightsFrame, sigEmergency, boolNames(hazardTable)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dbc := candb.ValueTable(tc.frame, tc.signal)
			if dbc == nil {
				t.Fatalf("no VAL_ table for %s.%s in the DBC", tc.frame, tc.signal)
			}
			if diffs := diffTables(tc.code, dbc); len(diffs) > 0 {
				t.Errorf("code tables differ from the DBC, update tables.go and the proto enum comments:\n  %s",
					strings.Join(diffs, "\n  "))
			}
		})
	}
}

// Kontrola negatywna: porownanie naprawde wykrywa kazdy rodzaj zmiany w DBC. Bez tego test
// powyzej moglby przechodzic bez niczego nie sprawdzajac.
func TestDiffTablesDetectsDBCChanges(t *testing.T) {
	code := enumNames(headlightsTable, "HEADLIGHTS_")
	actual := candb.ValueTable("Dashboard_Lights", sigHeadlights)
	if actual == nil {
		t.Fatal("no VAL_ table for Dashboard_Lights.Headlights in the DBC")
	}

	mutate := func(f func(m map[int64]string)) map[int64]string {
		m := maps.Clone(actual)
		f(m)
		return m
	}
	tests := []struct {
		name string
		dbc  map[int64]string
	}{
		{"new value in the DBC", mutate(func(m map[int64]string) { m[5] = "FOG" })},
		{"value removed from the DBC", mutate(func(m map[int64]string) { delete(m, 3) })},
		{"value renamed in the DBC", mutate(func(m map[int64]string) { m[2] = "DUSK" })},
		{"value renumbered in the DBC", mutate(func(m map[int64]string) { m[6] = m[4]; delete(m, 4) })},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if len(diffTables(code, tc.dbc)) == 0 {
				t.Error("diffTables did not detect the change")
			}
		})
	}
	if d := diffTables(code, actual); len(d) != 0 {
		t.Errorf("unmutated DBC differs: %v", d)
	}
}

// Domyslne nazwy ramek i sygnalow z flag istnieja w DBC (walidacja fabryki je sprawdza).
func TestDefaultsExistInDBC(t *testing.T) {
	if err := testConfig().validate(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Dashboard_Control", "Dashboard_Lights"} {
		if _, ok := candb.IDByName(name); !ok {
			t.Errorf("frame %q is not in the DBC", name)
		}
	}
	if id, _ := candb.IDByName("Dashboard_Control"); id != 993 {
		t.Errorf("Dashboard_Control id = %d, want 993", id)
	}
	if id, _ := candb.IDByName("Dashboard_Lights"); id != 994 {
		t.Errorf("Dashboard_Lights id = %d, want 994", id)
	}
}

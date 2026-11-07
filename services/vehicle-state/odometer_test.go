package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"

	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core/odometer"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

const (
	odoMs   = int64(time.Millisecond)
	odoBase = int64(50_000_000_000_000)
)

var odoWall = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

// --- pomocnicy ---

func odoClock() *clock.Manual {
	c := &clock.Manual{}
	c.Set(odoWall, odoBase)
	return c
}

func odoWrite(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, odometerFileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// odoDirNames zwraca posortowane nazwy plikow w katalogu stanu.
func odoDirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func odoQuarantined(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, odometerFileName+".corrupt-*"))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(m)
	return m
}

// odoRead parsuje plik przebiegu (test zaklada, ze jest poprawny).
func odoRead(t *testing.T, dir string) odometerFileJSON {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, odometerFileName))
	if err != nil {
		t.Fatal(err)
	}
	var j odometerFileJSON
	if err := json.Unmarshal(raw, &j); err != nil {
		t.Fatalf("state file %q is not JSON: %v", raw, err)
	}
	if j.TotalKm == nil {
		t.Fatalf("state file %q has no total_km", raw)
	}
	return j
}

func odoNew(t *testing.T, dir string, clk clock.Clock, mutate ...func(*odometer.Config)) *odometerCore {
	t.Helper()
	cfg := odometer.DefaultConfig()
	for _, m := range mutate {
		m(&cfg)
	}
	o, err := newOdometerCore(cfg, dir, clk)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func odoSpeed(atMs int64, kmh float64) *vehicleGrpc.Speed {
	return &vehicleGrpc.Speed{Header: &commonGrpc.Header{SourceMonoNs: odoBase + atMs*odoMs}, SpeedKmh: kmh, Valid: true}
}

// odoDrive podaje jazde ze stala predkoscia: probki co 100 ms od fromMs do toMs wlacznie, "teraz"
// = czas probki. Zwraca wszystkie wyjscia.
func odoDrive(o *odometerCore, fromMs, toMs int64, kmh float64) []core.Output {
	var outs []core.Output
	for at := fromMs; at <= toMs; at += 100 {
		outs = append(outs, o.OnSpeed(odoSpeed(at, kmh), odoBase+at*odoMs)...)
	}
	return outs
}

func odoOdometers(outs []core.Output) []*vehicleGrpc.Odometer {
	var res []*vehicleGrpc.Odometer
	for _, o := range outs {
		if v := o.GetOdometer(); v != nil {
			res = append(res, v)
		}
	}
	return res
}

func odoWantStatus(t *testing.T, o *odometerCore, state healthGrpc.HealthState, reason string) {
	t.Helper()
	if s, r := o.Status(); s != state || r != reason {
		t.Errorf("Status = %v %q, want %v %q", s, r, state, reason)
	}
}

const (
	odoOK       = healthGrpc.HealthState_HEALTH_STATE_OK
	odoDegraded = healthGrpc.HealthState_HEALTH_STATE_DEGRADED
	odoFailed   = healthGrpc.HealthState_HEALTH_STATE_FAILED
)

// --- wczytanie pliku (wiersze 8, 9, 10) ---

func TestOdometerLoad(t *testing.T) {
	tests := []struct {
		name       string
		content    *string // nil = brak pliku
		wantValid  bool
		wantKm     float64
		wantReason string
		wantMoved  bool // plik powinien trafic do .corrupt-*
	}{
		{name: "valid", content: ptr(`{"format":1,"total_km":12345.6789,"written_unix_ns":1}`), wantValid: true, wantKm: 12345.6789},
		{name: "valid zero", content: ptr(`{"format":1,"total_km":0,"written_unix_ns":1}`), wantValid: true, wantKm: 0},
		{name: "valid with unknown field", content: ptr(`{"format":1,"total_km":7.5,"written_unix_ns":1,"x":true}`), wantValid: true, wantKm: 7.5},
		// wiersz 8
		{name: "missing file", content: nil, wantReason: "no odometer state, import required"},
		// wiersz 9
		{name: "garbage", content: ptr("\x00\x01 not json {"), wantReason: "odometer state corrupted", wantMoved: true},
		{name: "empty file", content: ptr(""), wantReason: "odometer state corrupted", wantMoved: true},
		{name: "truncated json", content: ptr(`{"format":1,"total_km":12`), wantReason: "odometer state corrupted", wantMoved: true},
		{name: "legacy text", content: ptr("12345.6789\n"), wantReason: "odometer state corrupted", wantMoved: true},
		// wiersz 10
		{name: "negative", content: ptr(`{"format":1,"total_km":-1,"written_unix_ns":1}`), wantReason: "odometer state corrupted", wantMoved: true},
		{name: "implausible", content: ptr(`{"format":1,"total_km":2000000,"written_unix_ns":1}`), wantReason: "odometer state corrupted", wantMoved: true},
		{name: "exactly max", content: ptr(`{"format":1,"total_km":1000000,"written_unix_ns":1}`), wantReason: "odometer state corrupted", wantMoved: true},
		{name: "unknown format", content: ptr(`{"format":2,"total_km":5,"written_unix_ns":1}`), wantReason: "odometer state corrupted", wantMoved: true},
		{name: "no format", content: ptr(`{"total_km":5}`), wantReason: "odometer state corrupted", wantMoved: true},
		{name: "total_km missing is not 0", content: ptr(`{"format":1,"written_unix_ns":1}`), wantReason: "odometer state corrupted", wantMoved: true},
		{name: "total_km is a string", content: ptr(`{"format":1,"total_km":"5"}`), wantReason: "odometer state corrupted", wantMoved: true},
		{name: "json null", content: ptr(`null`), wantReason: "odometer state corrupted", wantMoved: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.content != nil {
				odoWrite(t, dir, *tc.content)
			}
			o := odoNew(t, dir, odoClock())

			if o.core.Valid() != tc.wantValid {
				t.Errorf("valid = %v, want %v", o.core.Valid(), tc.wantValid)
			}
			if tc.wantValid {
				odoWantStatus(t, o, odoOK, "")
				if o.core.TotalKm() != tc.wantKm || o.core.PersistedKm() != tc.wantKm {
					t.Errorf("total/persisted = %v / %v, want %v", o.core.TotalKm(), o.core.PersistedKm(), tc.wantKm)
				}
			} else {
				odoWantStatus(t, o, odoFailed, tc.wantReason)
				if o.core.TotalKm() != 0 {
					t.Errorf("total = %v, want integration from 0", o.core.TotalKm())
				}
			}

			// Odometer z pierwszego ticka niesie valid
			got := odoOdometers(o.OnTick(odoBase))
			if len(got) != 1 || got[0].GetValid() != tc.wantValid {
				t.Errorf("first Odometer = %v, want valid=%v", got, tc.wantValid)
			}

			moved := odoQuarantined(t, dir)
			switch {
			case tc.wantMoved:
				if len(moved) != 1 {
					t.Fatalf("quarantined files = %v, want exactly 1", moved)
				}
				if b, _ := os.ReadFile(moved[0]); string(b) != *tc.content {
					t.Errorf("quarantined content %q, want the original %q", b, *tc.content)
				}
				if _, err := os.Stat(filepath.Join(dir, odometerFileName)); !os.IsNotExist(err) {
					t.Errorf("the corrupt %s is still in place (stat err %v)", odometerFileName, err)
				}
				if !strings.HasSuffix(moved[0], ".corrupt-"+strconv.FormatInt(odoWall.Unix(), 10)) {
					t.Errorf("quarantine name %q does not end with the unix time %d", moved[0], odoWall.Unix())
				}
			case tc.content == nil:
				// wiersz 8: brak pliku nie tworzy zadnego pliku
				if names := odoDirNames(t, dir); len(names) != 0 {
					t.Errorf("a missing state created files: %v", names)
				}
			default:
				if len(moved) != 0 {
					t.Errorf("a valid file was quarantined: %v", moved)
				}
			}
		})
	}
}

func ptr(s string) *string { return &s }

// Nie ma katalogu stanu: to tez brak stanu (FAILED), nie crash i nie tworzenie katalogu.
func TestOdometerLoadMissingStateDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "no", "such", "dir")
	o := odoNew(t, dir, odoClock())
	odoWantStatus(t, o, odoFailed, "no odometer state, import required")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the state dir was created (stat err %v)", err)
	}
}

// Dwa uszkodzone pliki w tej samej sekundzie: zaden poprzedni nie jest nadpisany.
func TestOdometerQuarantineNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	clk := odoClock()
	odoWrite(t, dir, "first garbage")
	odoNew(t, dir, clk)
	odoWrite(t, dir, "second garbage")
	odoNew(t, dir, clk) // ten sam czas scienny

	moved := odoQuarantined(t, dir)
	if len(moved) != 2 {
		t.Fatalf("quarantined = %v, want 2 distinct files", moved)
	}
	var contents []string
	for _, m := range moved {
		b, _ := os.ReadFile(m)
		contents = append(contents, string(b))
	}
	slices.Sort(contents)
	if !slices.Equal(contents, []string{"first garbage", "second garbage"}) {
		t.Errorf("quarantined contents = %q, want both originals", contents)
	}
}

// --- nigdy zapisu przy waznym stanie, ktorego nie ma (wiersz 8) ---

func TestOdometerInvalidStateNeverWritesFile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content *string
	}{{"missing", nil}, {"corrupt", ptr("garbage")}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.content != nil {
				odoWrite(t, dir, *tc.content)
			}
			before := odoDirNames(t, dir)
			o := odoNew(t, dir, odoClock())
			afterLoad := odoDirNames(t, dir) // po wczytaniu: co najwyzej plik .corrupt-*

			outs := odoDrive(o, 0, 120_000, 60) // 2 min * 60 km/h = 2 km, daleko ponad progi
			outs = append(outs, o.OnTick(odoBase+130_000*odoMs)...)
			o.Shutdown()

			if got := o.core.TotalKm(); got < 1.9 {
				t.Errorf("total = %v, want ~2 km integrated from 0", got)
			}
			if names := odoDirNames(t, dir); !slices.Equal(names, afterLoad) {
				t.Errorf("files changed while the state was invalid: %v -> %v (before load %v)", afterLoad, names, before)
			}
			if got := o.Stats()["persists"] + o.Stats()["persist_errors"]; got != 0 {
				t.Errorf("persist attempts = %d, want 0", got)
			}
			for _, ov := range odoOdometers(outs) {
				if ov.GetValid() {
					t.Fatalf("published valid=true with no valid state: %v", ov)
				}
			}
			odoWantStatus(t, o, odoFailed, map[bool]string{true: "no odometer state, import required", false: "odometer state corrupted"}[tc.content == nil])
		})
	}
}

// --- zapis (wiersz 7 na poziomie powloki) ---

func TestOdometerPersistWritesAtomically(t *testing.T) {
	dir := t.TempDir()
	odoWrite(t, dir, `{"format":1,"total_km":100,"written_unix_ns":1}`)
	clk := odoClock()
	o := odoNew(t, dir, clk)

	// 9.9 s * 36 km/h = 0.099 km: jeszcze bez zapisu
	if outs := odoDrive(o, 0, 9900, 36); len(outs) != 0 {
		t.Fatalf("outputs before the threshold: %v", outs)
	}
	if j := odoRead(t, dir); *j.TotalKm != 100 || j.WrittenUnixNs != 1 {
		t.Fatalf("file changed before the threshold: %+v", j)
	}

	clk.Advance(5 * time.Second) // czas scienny w pliku
	outs := odoDrive(o, 10_000, 10_200, 36)
	odos := odoOdometers(outs)
	if len(odos) != 1 {
		t.Fatalf("got %d Odometer outputs at the threshold, want 1 right after the persist", len(odos))
	}
	j := odoRead(t, dir)
	// plik niesie przebieg z chwili zapisu (pozniejsze probki moga juz byc dalej), tak samo Odometer
	if j.Format != 1 || *j.TotalKm != odos[0].GetTotalKm() || *j.TotalKm < 100.1-1e-9 || *j.TotalKm > o.core.TotalKm() {
		t.Errorf("file = %+v, want format 1 and total_km = the published %v (>= 100.1)", j, odos[0].GetTotalKm())
	}
	if j.WrittenUnixNs != clk.Now().UnixNano() {
		t.Errorf("written_unix_ns = %d, want %d", j.WrittenUnixNs, clk.Now().UnixNano())
	}
	if odos[0].GetPersistedKm() != *j.TotalKm || odos[0].GetTotalKm() != *j.TotalKm || !odos[0].GetValid() {
		t.Errorf("Odometer after persist = %v, file total %v", odos[0], *j.TotalKm)
	}
	if names := odoDirNames(t, dir); !slices.Equal(names, []string{odometerFileName}) {
		t.Errorf("files = %v, want only %s (no .tmp left)", names, odometerFileName)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, odometerFileName))
	if !strings.HasPrefix(string(raw), `{"format":1,"total_km":`) || !strings.Contains(string(raw), `"written_unix_ns":`) {
		t.Errorf("file text %q does not follow the documented format", raw)
	}
	odoWantStatus(t, o, odoOK, "")
	if o.Stats()["persists"] != 1 {
		t.Errorf("persists = %d, want 1", o.Stats()["persists"])
	}
}

// +0.05 km i 60 s: zapis z ticka (rdzen odmierza czas z nowMono, wiec tick wystarcza).
func TestOdometerPersistsAfterMaxIntervalOnTick(t *testing.T) {
	dir := t.TempDir()
	odoWrite(t, dir, `{"format":1,"total_km":100,"written_unix_ns":1}`)
	o := odoNew(t, dir, odoClock())
	odoDrive(o, 0, 5000, 36) // +0.05 km
	if outs := o.OnTick(odoBase + 59_000*odoMs); len(odoOdometers(outs)) > 1 || *odoRead(t, dir).TotalKm != 100 {
		t.Fatalf("written too early")
	}
	o.OnTick(odoBase + 60_000*odoMs)
	if got := *odoRead(t, dir).TotalKm; math.Abs(got-100.05) > 1e-9 {
		t.Errorf("file total_km = %v after 60 s, want 100.05", got)
	}
}

// Blad zapisu: wartosc zostaje w RAM, DEGRADED "persist failed", persist_errors, ponowienie
// co 5 s; po naprawie katalogu zapis sie udaje i stan wraca do OK.
func TestOdometerPersistFailureDegradesAndRetries(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "state")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	odoWrite(t, dir, `{"format":1,"total_km":100,"written_unix_ns":1}`)
	o := odoNew(t, dir, odoClock())
	if err := os.RemoveAll(dir); err != nil { // zapis nie ma gdzie isc
		t.Fatal(err)
	}

	var failedAt int64
	for at := int64(0); at <= 12_000; at += 100 {
		o.OnSpeed(odoSpeed(at, 36), odoBase+at*odoMs)
		if o.Stats()["persist_errors"] == 1 {
			failedAt = odoBase + at*odoMs
			break
		}
	}
	if failedAt == 0 {
		t.Fatal("no persist attempt after 0.1 km")
	}
	odoWantStatus(t, o, odoDegraded, "persist failed")
	inRAM := o.core.TotalKm()

	o.OnTick(failedAt + 4999*odoMs)
	if got := o.Stats()["persist_errors"]; got != 1 {
		t.Errorf("persist_errors = %d after 4.999 s, want 1 (retry every 5 s)", got)
	}
	o.OnTick(failedAt + 5000*odoMs)
	if got := o.Stats()["persist_errors"]; got != 2 {
		t.Errorf("persist_errors = %d after 5 s, want 2", got)
	}
	odoWantStatus(t, o, odoDegraded, "persist failed")
	if o.core.TotalKm() != inRAM || o.core.PersistedKm() != 100 {
		t.Errorf("total/persisted = %v / %v, want the value kept in RAM %v / 100", o.core.TotalKm(), o.core.PersistedKm(), inRAM)
	}

	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	outs := o.OnTick(failedAt + 10_000*odoMs)
	if got := odoOdometers(outs); len(got) != 1 || got[0].GetPersistedKm() != inRAM {
		t.Errorf("Odometer after the recovered persist = %v, want persisted_km %v", got, inRAM)
	}
	odoWantStatus(t, o, odoOK, "")
	if got := *odoRead(t, dir).TotalKm; got != inRAM {
		t.Errorf("file total_km = %v, want %v", got, inRAM)
	}
}

// --- SIGTERM (wiersz 13) ---

func TestOdometerShutdownFlushesUnpersistedDistance(t *testing.T) {
	dir := t.TempDir()
	odoWrite(t, dir, `{"format":1,"total_km":100,"written_unix_ns":1}`)
	clk := odoClock()
	o := odoNew(t, dir, clk)

	odoDrive(o, 0, 3000, 36) // 3 s * 36 km/h = 0.03 km
	if got := *odoRead(t, dir).TotalKm; got != 100 {
		t.Fatalf("0.03 km was written before shutdown: %v", got)
	}
	clk.Advance(time.Minute)
	o.Shutdown()
	j := odoRead(t, dir)
	if math.Abs(*j.TotalKm-100.03) > 1e-9 {
		t.Errorf("file total_km = %v after shutdown, want 100.03", *j.TotalKm)
	}
	if j.WrittenUnixNs != clk.Now().UnixNano() {
		t.Errorf("written_unix_ns = %d, want %d", j.WrittenUnixNs, clk.Now().UnixNano())
	}
}

func TestOdometerShutdownWithNothingUnpersistedLeavesTheFile(t *testing.T) {
	dir := t.TempDir()
	odoWrite(t, dir, `{"format":1,"total_km":100,"written_unix_ns":1}`)
	o := odoNew(t, dir, odoClock())
	before, _ := os.ReadFile(filepath.Join(dir, odometerFileName))
	o.Shutdown()
	after, _ := os.ReadFile(filepath.Join(dir, odometerFileName))
	if !bytes.Equal(before, after) {
		t.Errorf("file rewritten with nothing to write: %q -> %q", before, after)
	}
}

// Flush przy zamknieciu ignoruje RetryInterval (to ostatnia szansa), ale blad zapisu nie panikuje.
func TestOdometerShutdownWriteFailureDoesNotPanic(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "state")
	os.Mkdir(dir, 0o755)
	odoWrite(t, dir, `{"format":1,"total_km":100,"written_unix_ns":1}`)
	o := odoNew(t, dir, odoClock())
	odoDrive(o, 0, 3000, 36)
	os.RemoveAll(dir)
	o.Shutdown()
	odoWantStatus(t, o, odoDegraded, "persist failed")
}

func TestOdometerStatsKeys(t *testing.T) {
	o := odoNew(t, t.TempDir(), odoClock())
	for _, k := range []string{"samples", "gaps_skipped", "persists", "persist_errors"} {
		if _, ok := o.Stats()[k]; !ok {
			t.Errorf("Stats() has no %q: %v", k, o.Stats())
		}
	}
}

// --- tryby administracyjne (wiersze 11, 12) ---

// odoAdmin uruchamia proces w trybie testowym z podanymi argumentami (katalog stanu zawsze
// podany: domyslny to prawdziwy /var/lib/perla/state).
func odoAdmin(t *testing.T, dir string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	all := append([]string{"-state-dir", dir}, args...)
	code = runMain(all, &out, &errb, []shell.CoreFactory{odometerFactory})
	return code, out.String(), errb.String()
}

func odoLegacyFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mileage.txt")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// Wiersz 11: import "12345.6789\n" -> plik z 12345.6789, old/new na stdout, kod 0.
func TestOdometerImportLegacy(t *testing.T) {
	dir := t.TempDir()
	code, out, errOut := odoAdmin(t, dir, "--odometer-import-legacy", odoLegacyFile(t, "12345.6789\n"))
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, errOut)
	}
	j := odoRead(t, dir)
	if j.Format != 1 || *j.TotalKm != 12345.6789 || j.WrittenUnixNs <= 0 {
		t.Errorf("file = %+v, want format 1 and total_km 12345.6789", j)
	}
	if !strings.Contains(out, "old: none") || !strings.Contains(out, "new: 12345.6789 km") {
		t.Errorf("stdout %q does not show old/new", out)
	}
	if names := odoDirNames(t, dir); !slices.Equal(names, []string{odometerFileName}) {
		t.Errorf("files = %v", names)
	}
	// wynik jest wczytywalny przez usluge
	o := odoNew(t, dir, odoClock())
	if !o.core.Valid() || o.core.TotalKm() != 12345.6789 {
		t.Errorf("service load: valid=%v total=%v", o.core.Valid(), o.core.TotalKm())
	}
}

func TestOdometerImportLegacyReplacesAndReportsOld(t *testing.T) {
	dir := t.TempDir()
	odoWrite(t, dir, `{"format":1,"total_km":50.25,"written_unix_ns":1}`)
	code, out, errOut := odoAdmin(t, dir, "-odometer-import-legacy", odoLegacyFile(t, "2.3011\n"))
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, errOut)
	}
	if !strings.Contains(out, "old: 50.25 km") || !strings.Contains(out, "new: 2.3011 km") {
		t.Errorf("stdout %q", out)
	}
	if got := *odoRead(t, dir).TotalKm; got != 2.3011 {
		t.Errorf("total_km = %v, want 2.3011", got)
	}
}

// Wiersz 12: pusty plik / smieci / liczba spoza zakresu -> kod != 0 i zaden plik nie powstaje.
func TestOdometerImportLegacyInvalidInput(t *testing.T) {
	for _, content := range []string{"", "  \n", "abc", "12 34", "-5", "1e7", "1000000", "nan", "inf", "0x1p3x"} {
		t.Run(strings.TrimSpace(content), func(t *testing.T) {
			dir := t.TempDir()
			code, out, errOut := odoAdmin(t, dir, "--odometer-import-legacy", odoLegacyFile(t, content))
			if code == 0 {
				t.Fatalf("exit code 0 for legacy content %q", content)
			}
			if names := odoDirNames(t, dir); len(names) != 0 {
				t.Errorf("files written for invalid input: %v", names)
			}
			if errOut == "" || out != "" {
				t.Errorf("stdout %q stderr %q: expected an error on stderr only", out, errOut)
			}
		})
	}
}

func TestOdometerImportLegacyMissingFileExitsNonZero(t *testing.T) {
	dir := t.TempDir()
	code, _, errOut := odoAdmin(t, dir, "--odometer-import-legacy", filepath.Join(t.TempDir(), "nope.txt"))
	if code == 0 || len(odoDirNames(t, dir)) != 0 {
		t.Errorf("exit code %d, files %v (stderr %q)", code, odoDirNames(t, dir), errOut)
	}
}

// Niepoprawne dane nie ruszaja istniejacego pliku.
func TestOdometerAdminInvalidInputKeepsExistingFile(t *testing.T) {
	dir := t.TempDir()
	const orig = `{"format":1,"total_km":77.5,"written_unix_ns":1}`
	odoWrite(t, dir, orig)
	if code, _, _ := odoAdmin(t, dir, "--odometer-import-legacy", odoLegacyFile(t, "abc")); code == 0 {
		t.Error("import of garbage succeeded")
	}
	if code, _, _ := odoAdmin(t, dir, "--odometer-set-total-km", "-3"); code == 0 {
		t.Error("set of a negative value succeeded")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, odometerFileName)); string(b) != orig {
		t.Errorf("file changed to %q", b)
	}
}

func TestOdometerSetTotalKm(t *testing.T) {
	dir := t.TempDir()
	odoWrite(t, dir, `{"format":1,"total_km":10,"written_unix_ns":1}`)
	code, out, errOut := odoAdmin(t, dir, "--odometer-set-total-km", "250.5")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, errOut)
	}
	if got := *odoRead(t, dir).TotalKm; got != 250.5 {
		t.Errorf("total_km = %v, want 250.5", got)
	}
	if !strings.Contains(out, "old: 10 km") || !strings.Contains(out, "new: 250.5 km") {
		t.Errorf("stdout %q", out)
	}
}

func TestOdometerSetTotalKmInvalid(t *testing.T) {
	for _, v := range []string{"abc", "", "-1", "nan", "inf", "-inf", "1000000", "2e6"} {
		t.Run(v, func(t *testing.T) {
			dir := t.TempDir()
			code, _, _ := odoAdmin(t, dir, "--odometer-set-total-km="+v)
			if code == 0 || len(odoDirNames(t, dir)) != 0 {
				t.Errorf("exit code %d, files %v", code, odoDirNames(t, dir))
			}
		})
	}
	// granica pochodzi z -odometer-max-plausible-km
	dir := t.TempDir()
	if code, _, _ := odoAdmin(t, dir, "--odometer-max-plausible-km", "500", "--odometer-set-total-km", "600"); code == 0 || len(odoDirNames(t, dir)) != 0 {
		t.Errorf("600 km accepted with -odometer-max-plausible-km 500 (code %d)", code)
	}
	if code, _, _ := odoAdmin(t, dir, "--odometer-max-plausible-km", "500", "--odometer-set-total-km", "499.9"); code != 0 {
		t.Errorf("499.9 km rejected with -odometer-max-plausible-km 500 (code %d)", code)
	}
}

// Uszkodzony plik nie jest nadpisywany po cichu: trafia do .corrupt-*, a stan jest naprawiony.
func TestOdometerSetTotalKmFixesCorruptFile(t *testing.T) {
	dir := t.TempDir()
	odoWrite(t, dir, "garbage")
	code, out, errOut := odoAdmin(t, dir, "--odometer-set-total-km", "42")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, errOut)
	}
	if got := *odoRead(t, dir).TotalKm; got != 42 {
		t.Errorf("total_km = %v", got)
	}
	moved := odoQuarantined(t, dir)
	if len(moved) != 1 {
		t.Fatalf("quarantined = %v", moved)
	}
	if b, _ := os.ReadFile(moved[0]); string(b) != "garbage" {
		t.Errorf("quarantined content %q", b)
	}
	if !strings.Contains(out, "old: invalid") || !strings.Contains(out, "new: 42 km") {
		t.Errorf("stdout %q", out)
	}
}

func TestOdometerSetTotalKmCreatesStateDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if code, _, errOut := odoAdmin(t, dir, "--odometer-set-total-km", "1"); code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, errOut)
	}
	if got := *odoRead(t, dir).TotalKm; got != 1 {
		t.Errorf("total_km = %v", got)
	}
}

func TestOdometerShow(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		dir := t.TempDir()
		odoWrite(t, dir, `{"format":1,"total_km":1234.5,"written_unix_ns":1780315200000000000}`)
		code, out, _ := odoAdmin(t, dir, "--odometer-show")
		if code != 0 || !strings.Contains(out, "valid: yes") || !strings.Contains(out, "total_km: 1234.5") ||
			!strings.Contains(out, `"written_unix_ns":1780315200000000000`) || !strings.Contains(out, "2026-06-01T12:00:00Z") {
			t.Errorf("code %d, stdout %q", code, out)
		}
	})
	t.Run("missing", func(t *testing.T) {
		dir := t.TempDir()
		code, out, _ := odoAdmin(t, dir, "--odometer-show")
		if code != 0 || !strings.Contains(out, "valid: no") || len(odoDirNames(t, dir)) != 0 {
			t.Errorf("code %d, stdout %q, files %v", code, out, odoDirNames(t, dir))
		}
	})
	t.Run("corrupt is shown and left in place", func(t *testing.T) {
		dir := t.TempDir()
		odoWrite(t, dir, "garbage")
		code, out, _ := odoAdmin(t, dir, "--odometer-show")
		if code != 0 || !strings.Contains(out, "valid: no") || !strings.Contains(out, "garbage") {
			t.Errorf("code %d, stdout %q", code, out)
		}
		if names := odoDirNames(t, dir); !slices.Equal(names, []string{odometerFileName}) {
			t.Errorf("show changed the directory: %v", names)
		}
	})
}

func TestOdometerOnlyOneAdminModeAtATime(t *testing.T) {
	dir := t.TempDir()
	code, _, errOut := odoAdmin(t, dir, "--odometer-set-total-km", "5", "--odometer-show")
	if code != 2 || len(odoDirNames(t, dir)) != 0 || !strings.Contains(errOut, "only one") {
		t.Errorf("code %d, files %v, stderr %q", code, odoDirNames(t, dir), errOut)
	}
}

func TestOdometerShowFalseIsNotAMode(t *testing.T) {
	adm := newOdometerAdmin(&bytes.Buffer{}, odoClock())
	if _, err := shell.ParseConfig([]string{"-odometer-show=false"}, &bytes.Buffer{}, []shell.CoreFactory{adm.register}); err != nil {
		t.Fatal(err)
	}
	if got := adm.requested(); len(got) != 0 {
		t.Errorf("requested = %v, want none", got)
	}
}

// --- rejestracja i flagi ---

func TestOdometerFlagValidationExitsWithCode2(t *testing.T) {
	for _, args := range [][]string{
		{"-odometer-persist-min-delta-km", "0"},
		{"-odometer-persist-max-interval", "0s"},
		{"-odometer-max-integration-gap", "-1s"},
		{"-odometer-max-plausible-km", "-5"},
		{"-odometer-publish-interval", "0s"},
	} {
		var out, errb bytes.Buffer
		all := append([]string{"-state-dir", t.TempDir()}, args...)
		if code := runMain(all, &out, &errb, coreFactories); code != 2 {
			t.Errorf("%v: exit code = %d, want 2 (stderr %q)", args, code, errb.String())
		} else if !strings.Contains(errb.String(), args[0]) {
			t.Errorf("%v: stderr %q does not name the flag", args, errb.String())
		}
	}
}

// Rdzen jest zarejestrowany w ustalonej kolejnosci (po battery, przed faults) i buduje sie z
// domyslnymi flagami; panel administracyjny nie dodaje rdzenia.
func TestOdometerIsRegisteredInOrder(t *testing.T) {
	var stderr bytes.Buffer
	adm := newOdometerAdmin(&bytes.Buffer{}, odoClock())
	cfg, err := shell.ParseConfig([]string{"-state-dir", t.TempDir()}, &stderr, append(slices.Clone(coreFactories), adm.register))
	if err != nil {
		t.Fatalf("ParseConfig: %v (%s)", err, stderr.String())
	}
	cfg.Builders = cfg.Builders[:len(cfg.Builders)-1]
	cores, err := cfg.BuildCores(shell.NewEnv(cfg))
	if err != nil {
		t.Fatalf("BuildCores: %v", err)
	}
	var names []string
	for _, c := range cores {
		names = append(names, c.Name())
	}
	idx := func(n string) int { return slices.Index(names, n) }
	if idx("odometer") < 0 || idx("battery") < 0 || idx("odometer") < idx("battery") ||
		(idx("faults") >= 0 && idx("odometer") > idx("faults")) {
		t.Errorf("core order %v: want battery, odometer, faults", names)
	}
	var od core.Core = cores[idx("odometer")]
	if _, ok := od.(core.SpeedConsumer); !ok {
		t.Error("the registered odometer is not a SpeedConsumer")
	}
	if _, ok := od.(core.StatusSource); !ok {
		t.Error("the registered odometer is not a StatusSource")
	}
	if _, ok := od.(core.Shutdowner); !ok {
		t.Error("the registered odometer is not a Shutdowner")
	}
}

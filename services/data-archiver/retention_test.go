package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

// Teraz w testach retencji; plik z okna konczacego sie przed 2026-11-06 12:00 jest "stary".
var retentionNow = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

// fakeParquet tworzy plik archiwum o nazwie <rodzaj>_<od>_<do>.parquet i podanym rozmiarze.
func fakeParquet(t *testing.T, archiveDir, kind, from, to string, size int) string {
	t.Helper()
	dir := filepath.Join(archiveDir, kind)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, kind+"_"+from+"_"+to+".parquet")
	if err := os.WriteFile(path, bytes.Repeat([]byte{'x'}, size), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// diskFake udaje partycje o rozmiarze total, na ktorej poza plikami Parquet archiwum zajeto jeszcze
// otherUsed. Wolne miejsce liczy od nowa przy kazdym wywolaniu, wiec reaguje na usuniecia.
type diskFake struct {
	archiveDir string
	total      uint64
	otherUsed  uint64
	calls      int
}

func (d *diskFake) statfs(string) (free, total uint64, err error) {
	d.calls++
	var used uint64
	matches, _ := filepath.Glob(filepath.Join(d.archiveDir, "*", "*.parquet"))
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil {
			used += uint64(info.Size())
		}
	}
	return d.total - d.otherUsed - used, d.total, nil
}

func fixedNow() time.Time { return retentionNow }

// 6: 10 % wolnego, prog 15 %, 5 plikow -> usuwane najstarsze, az prog zostanie osiagniety.
func TestRetentionDeletesOldestUntilFreeSpaceThresholdMet(t *testing.T) {
	archiveDir := t.TempDir()
	// Utworzone w losowej kolejnosci, z odwroconymi mtime (najnowsze dane = najstarszy mtime),
	// zeby kolejnosc wg <od> z nazwy nie zgadzala sie ani z nazwa pliku w katalogu, ani z mtime.
	names := []struct{ kind, from, to string }{
		{"signals", "20261103-0000", "20261103-0359"},
		{"signals", "20261101-0000", "20261101-0359"},
		{"raw", "20261105-0000", "20261105-0359"},
		{"raw", "20261102-0000", "20261102-0359"},
		{"signals", "20261104-0000", "20261104-0359"},
	}
	paths := map[string]string{}
	for i, n := range names {
		p := fakeParquet(t, archiveDir, n.kind, n.from, n.to, 20)
		mt := retentionNow.Add(-time.Duration(10-i) * time.Hour)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
		paths[n.from] = p
	}
	// CSV w archiwum nigdy nie jest usuwany, choc jest najstarszy.
	csvPath := filepath.Join(archiveDir, "raw", "raw_20250101-0000.csv")
	if err := os.WriteFile(csvPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1000 B partycji, 800 B zajete przez cos innego, 5*20 B Parquet: wolne 100 B = 10 %.
	disk := &diskFake{archiveDir: archiveDir, total: 1000, otherUsed: 800}
	res, err := enforceRetention(archiveDir, retention{minFreePct: 15, statfs: disk.statfs, now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}

	// Po 2 usunieciach wolne 140 B = 14 % (za malo), po 3 -> 160 B = 16 %.
	if res.deleted != 3 || res.exhausted {
		t.Fatalf("result = %+v, want 3 deleted, not exhausted", res)
	}
	for _, from := range []string{"20261101-0000", "20261102-0000", "20261103-0000"} {
		if exists(paths[from]) {
			t.Errorf("file from %s should be deleted (oldest by <from>)", from)
		}
	}
	for _, from := range []string{"20261104-0000", "20261105-0000"} {
		if !exists(paths[from]) {
			t.Errorf("file from %s was deleted, but the threshold was already met", from)
		}
	}
	if !exists(csvPath) {
		t.Error("CSV file was deleted by retention")
	}
}

// Limit rozmiaru archiwum dziala jak prog wolnego miejsca; 0 = bez limitu.
func TestRetentionMaxArchiveSizeCap(t *testing.T) {
	archiveDir := t.TempDir()
	var paths []string
	for _, d := range []string{"20261101", "20261102", "20261103", "20261104", "20261105"} {
		paths = append(paths, fakeParquet(t, archiveDir, "signals", d+"-0000", d+"-0359", 20))
	}

	// Brak progu wolnego miejsca: statfs nie moze byc potrzebny.
	statfs := func(string) (uint64, uint64, error) { return 0, 0, errors.New("statfs must not be called") }
	res, err := enforceRetention(archiveDir, retention{maxArchiveBytes: 50, statfs: statfs, now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	// 100 B > 50 B: po 2 usunieciach 60 B (nadal za duzo), po 3 -> 40 B.
	if res.deleted != 3 || res.exhausted {
		t.Fatalf("result = %+v, want 3 deleted, not exhausted", res)
	}
	for i, p := range paths {
		if want := i >= 3; exists(p) != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(p), exists(p), want)
		}
	}
}

func TestRetentionDisabledDeletesNothing(t *testing.T) {
	archiveDir := t.TempDir()
	p := fakeParquet(t, archiveDir, "raw", "20260101-0000", "20260101-0359", 20)

	res, err := enforceRetention(archiveDir, retention{statfs: func(string) (uint64, uint64, error) { return 0, 100, nil }, now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if res != (retentionResult{}) || !exists(p) {
		t.Fatalf("result = %+v, exists = %v, want nothing done", res, exists(p))
	}
}

// 7: tylko pliki mlodsze niz 24 h -> nic nie jest usuwane, raportowane DEGRADED.
func TestRetentionKeepsLast24HoursAndReportsDegraded(t *testing.T) {
	archiveDir, logs := t.TempDir(), t.TempDir() // logs puste: nowy Parquet z przebiegu nie miesza sie do stanu
	recent := []string{
		fakeParquet(t, archiveDir, "signals", "20261106-1300", "20261106-1659", 20), // <do> 19 h temu
		fakeParquet(t, archiveDir, "signals", "20261107-0800", "20261107-1159", 20),
		fakeParquet(t, archiveDir, "raw", "20261106-1300", "20261106-1659", 20),
		// Zaczyna sie ponad 24 h temu, ale siega w ostatnie 24 h: tez chroniony.
		fakeParquet(t, archiveDir, "raw", "20261105-0000", "20261107-0059", 20),
	}
	disk := &diskFake{archiveDir: archiveDir, total: 1000, otherUsed: 900} // ok. 2 % wolnego
	ret := retention{minFreePct: 15, statfs: disk.statfs, now: fixedNow}

	res, err := enforceRetention(archiveDir, ret)
	if err != nil {
		t.Fatal(err)
	}
	if res.deleted != 0 || !res.exhausted {
		t.Fatalf("result = %+v, want nothing deleted and exhausted", res)
	}
	for _, p := range recent {
		if !exists(p) {
			t.Errorf("%s deleted, but it covers the last 24 h", filepath.Base(p))
		}
	}

	// Ten sam stan przez caly przebieg archiwizatora: raport DEGRADED z dokladnym powodem.
	runRes, err := run(logs, archiveDir, ret)
	if err != nil {
		t.Fatal(err)
	}
	if !runRes.retentionExhausted || runRes.deletedForRetention != 0 {
		t.Fatalf("run() = %+v, want retentionExhausted and no deletions", runRes)
	}
	rep := status.New("data-archiver", "test", status.Options{})
	log := &stateLog{}
	reportRun(rep, log.set, runRes, nil, time.Second)
	if log.state != healthGrpc.HealthState_HEALTH_STATE_DEGRADED || log.reason != "disk low, retention exhausted" {
		t.Fatalf("state = %v %q, want DEGRADED \"disk low, retention exhausted\"", log.state, log.reason)
	}
	if got := rep.Counter("deleted_for_retention").Load(); got != 0 {
		t.Errorf("deleted_for_retention = %d, want 0", got)
	}
}

// Stare pliki sa usuwane, ale gdy to nie wystarcza (reszta chroniona), raport to DEGRADED
// z licznikiem usunietych.
func TestRetentionPartiallyEffectiveStillDegraded(t *testing.T) {
	archiveDir := t.TempDir()
	old := fakeParquet(t, archiveDir, "signals", "20261101-0000", "20261101-0359", 20)
	recent := fakeParquet(t, archiveDir, "signals", "20261107-0800", "20261107-1159", 20)
	disk := &diskFake{archiveDir: archiveDir, total: 1000, otherUsed: 920} // wolne 40 B = 4 %, po usunieciu 6 %

	res, err := enforceRetention(archiveDir, retention{minFreePct: 15, statfs: disk.statfs, now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if res.deleted != 1 || !res.exhausted {
		t.Fatalf("result = %+v, want 1 deleted and exhausted", res)
	}
	if exists(old) || !exists(recent) {
		t.Errorf("old exists = %v, recent exists = %v, want false/true", exists(old), exists(recent))
	}
}

func TestRunReportsDeletedForRetentionCounter(t *testing.T) {
	logs, archiveDir := t.TempDir(), t.TempDir()
	for _, d := range []string{"20261101", "20261102", "20261103"} {
		fakeParquet(t, archiveDir, "signals", d+"-0000", d+"-0359", 20)
	}
	disk := &diskFake{archiveDir: archiveDir, total: 1000, otherUsed: 850} // wolne 90 B = 9 %, po 1 usunieciu 11 %, po 3 -> 15 %
	ret := retention{minFreePct: 15, statfs: disk.statfs, now: fixedNow}

	res, err := run(logs, archiveDir, ret)
	if err != nil {
		t.Fatal(err)
	}
	if res.deletedForRetention != 3 || res.retentionExhausted {
		t.Fatalf("run() = %+v, want 3 deleted, not exhausted", res)
	}
	rep := status.New("data-archiver", "test", status.Options{})
	log := &stateLog{}
	reportRun(rep, log.set, res, nil, time.Second)
	if log.state != healthGrpc.HealthState_HEALTH_STATE_OK {
		t.Errorf("state = %v %q, want OK", log.state, log.reason)
	}
	if got := rep.Counter("deleted_for_retention").Load(); got != 3 {
		t.Errorf("deleted_for_retention = %d, want 3", got)
	}
}

func TestRetentionStatfsErrorIsReturned(t *testing.T) {
	archiveDir := t.TempDir()
	p := fakeParquet(t, archiveDir, "raw", "20261101-0000", "20261101-0359", 20)
	boom := errors.New("boom")

	_, err := enforceRetention(archiveDir, retention{minFreePct: 15, statfs: func(string) (uint64, uint64, error) { return 0, 0, boom }, now: fixedNow})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want statfs error", err)
	}
	if !exists(p) {
		t.Error("file deleted although free space could not be read")
	}
}

func TestRetentionIgnoresUnrecognisedNames(t *testing.T) {
	archiveDir := t.TempDir()
	dir := filepath.Join(archiveDir, "raw")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	odd := filepath.Join(dir, "notes.parquet")
	if err := os.WriteFile(odd, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	disk := &diskFake{archiveDir: archiveDir, total: 100, otherUsed: 99}

	res, err := enforceRetention(archiveDir, retention{minFreePct: 15, statfs: disk.statfs, now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if res.deleted != 0 || !res.exhausted || !exists(odd) {
		t.Fatalf("result = %+v, exists = %v, want the unrecognised file kept and exhausted", res, exists(odd))
	}
}

func TestParseParquetName(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ok       bool
		from, to string
	}{
		{"signals_20261102-0800_20261102-1159.parquet", true, "20261102-0800", "20261102-1159"},
		{"raw_20261102-0800_20261102-1159_2.parquet", true, "20261102-0800", "20261102-1159"},
		{"raw_20261102-0800.parquet", false, "", ""},
		{"raw_20261102-0800_20261102-1159.csv", false, "", ""},
		{"other_20261102-0800_20261102-1159.parquet", false, "", ""},
		{"raw_20261302-0800_20261302-1159.parquet", false, "", ""}, // miesiac 13
	} {
		from, to, ok := parseParquetName(tc.name)
		if ok != tc.ok {
			t.Errorf("%s: ok = %v, want %v", tc.name, ok, tc.ok)
			continue
		}
		if ok && (datafiles.NameTime(from) != tc.from || datafiles.NameTime(to) != tc.to) {
			t.Errorf("%s: from/to = %s/%s, want %s/%s", tc.name, datafiles.NameTime(from), datafiles.NameTime(to), tc.from, tc.to)
		}
	}
}

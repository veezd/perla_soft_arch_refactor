package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"

	"github.com/parquet-go/parquet-go"
)

// ts zwraca timestamp w formacie CSV, sekundy 08:00:<sec> dnia 2026-11-02.
func ts(sec int) string {
	return time.Date(2026, 11, 2, 8, 0, sec, 123456000, time.UTC).Format(datafiles.TimeLayout)
}

func rawLine(sec int) string { return ts(sec) + ",0x41,2A00" }

func sigLine(sec int, name string) string { return ts(sec) + ",0x41,F," + name + ",1,V," }

func readParquet[T any](t *testing.T, path string) []T {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := parquet.Read[T](f, st.Size())
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return rows
}

func parquetFiles(t *testing.T, archiveDir string, kind datafiles.Kind) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(kind.Dir(archiveDir), "*.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// leftovers zwraca nazwy plikow pomocniczych (.tmp, journal, kubelki) w katalogu rodzaju archiwum.
func leftovers(t *testing.T, archiveDir string, kind datafiles.Kind) []string {
	t.Helper()
	entries, err := os.ReadDir(kind.Dir(archiveDir))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".parquet" {
			names = append(names, e.Name())
		}
	}
	return names
}

func csvFiles(t *testing.T, logsDir string, kind datafiles.Kind) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(kind.Dir(logsDir), "*"+datafiles.CSVExt))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// 1: dwa zamkniete CSV z przeplatanymi timestampami -> jeden Parquet na rodzaj, posortowany.
func TestArchiveMergesInterleavedCSVsIntoOneSortedParquetPerKind(t *testing.T) {
	logs, archiveDir := t.TempDir(), t.TempDir()
	writeCSV(t, logs, datafiles.Raw, "raw_20261102-0800.csv", rawLine(1), rawLine(3), rawLine(5))
	writeCSV(t, logs, datafiles.Raw, "raw_20261102-0900.csv", rawLine(2), rawLine(4))
	writeCSV(t, logs, datafiles.Signals, "signals_20261102-0800.csv", sigLine(1, "A"), sigLine(1, "B"), sigLine(4, "A"))
	writeCSV(t, logs, datafiles.Signals, "signals_20261102-0900.csv", sigLine(2, "A"), sigLine(3, "A"))

	res, err := run(logs, archiveDir, retention{})
	if err != nil {
		t.Fatal(err)
	}
	if want := (runResult{files: 4, rows: 10, parquetWritten: 2}); res != want {
		t.Fatalf("run() = %+v, want %+v", res, want)
	}

	rawFiles := parquetFiles(t, archiveDir, datafiles.Raw)
	if len(rawFiles) != 1 {
		t.Fatalf("raw parquet files = %v, want exactly one", rawFiles)
	}
	raw := readParquet[rawRow](t, rawFiles[0])
	if len(raw) != 5 {
		t.Fatalf("raw rows = %d, want 5", len(raw))
	}
	if !slices.IsSortedFunc(raw, func(a, b rawRow) int { return int(a.Timestamp - b.Timestamp) }) {
		t.Errorf("raw rows not sorted by timestamp: %+v", raw)
	}

	sigFiles := parquetFiles(t, archiveDir, datafiles.Signals)
	if len(sigFiles) != 1 {
		t.Fatalf("signals parquet files = %v, want exactly one", sigFiles)
	}
	sig := readParquet[signalRow](t, sigFiles[0])
	if len(sig) != 5 {
		t.Fatalf("signals rows = %d, want 5", len(sig))
	}
	if !slices.IsSortedFunc(sig, func(a, b signalRow) int { return int(a.Timestamp - b.Timestamp) }) {
		t.Errorf("signals rows not sorted by timestamp: %+v", sig)
	}
	// Sygnaly jednej ramki zachowuja kolejnosc z CSV.
	if sig[0].SignalName != "A" || sig[1].SignalName != "B" {
		t.Errorf("signals of one frame reordered: %q then %q, want A then B", sig[0].SignalName, sig[1].SignalName)
	}

	for _, kind := range datafiles.Kinds {
		if left := csvFiles(t, logs, kind); len(left) != 0 {
			t.Errorf("%s CSVs not deleted: %v", kind.Name, left)
		}
		if left := leftovers(t, archiveDir, kind); len(left) != 0 {
			t.Errorf("%s leftover files: %v", kind.Name, left)
		}
	}
}

// writeInterrupted odtwarza stan po awarii w trakcie commitu: Parquet gotowy i opisany
// w journalu, CSV jeszcze nie usuniete. renamed=true oznacza awarie juz po zmianie nazwy .tmp.
func writeInterrupted(t *testing.T, logs, archiveDir string, renamed bool) {
	t.Helper()
	outDir := datafiles.Raw.Dir(archiveDir)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	csvs := csvFiles(t, logs, datafiles.Raw)
	tmp := filepath.Join(outDir, ".raw.parquet.tmp")
	stats, err := writeParquet(rawFormat, csvs, tmp, outDir)
	if err != nil {
		t.Fatal(err)
	}
	final := freeParquetName(outDir, "raw", stats.minTs, stats.maxTs)
	j := journal{Tmp: filepath.Base(tmp), Final: filepath.Base(final), CSVs: csvs}
	if err := writeJournal(outDir, j); err != nil {
		t.Fatal(err)
	}
	if renamed {
		if err := os.Rename(tmp, final); err != nil {
			t.Fatal(err)
		}
	}
}

// 2: awaria po zapisie Parquet (journal zostal), przed usunieciem CSV -> nastepny przebieg
// konczy operacje, bez drugiego Parquet.
func TestRunFinishesInterruptedCommitWithoutDuplicateParquet(t *testing.T) {
	for _, tc := range []struct {
		name    string
		renamed bool
	}{
		{"crash after rename", true},
		{"crash before rename, journal written", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs, archiveDir := t.TempDir(), t.TempDir()
			writeCSV(t, logs, datafiles.Raw, "raw_20261102-0800.csv", rawLine(1), rawLine(3))
			writeCSV(t, logs, datafiles.Raw, "raw_20261102-0900.csv", rawLine(2))
			writeInterrupted(t, logs, archiveDir, tc.renamed)

			res, err := run(logs, archiveDir, retention{})
			if err != nil {
				t.Fatal(err)
			}
			if res.rows != 0 || res.parquetWritten != 0 {
				t.Errorf("run() = %+v, want no new Parquet (the interrupted one is only finished)", res)
			}

			if left := csvFiles(t, logs, datafiles.Raw); len(left) != 0 {
				t.Errorf("CSVs not deleted: %v", left)
			}
			files := parquetFiles(t, archiveDir, datafiles.Raw)
			if len(files) != 1 {
				t.Fatalf("parquet files = %v, want exactly one", files)
			}
			if rows := readParquet[rawRow](t, files[0]); len(rows) != 3 {
				t.Errorf("rows = %d, want 3", len(rows))
			}
			if left := leftovers(t, archiveDir, datafiles.Raw); len(left) != 0 {
				t.Errorf("leftover files (journal/tmp): %v", left)
			}
		})
	}
}

// 3: awaria przed zmiana nazwy (zostal .tmp, bez journalu) -> .tmp znika, praca jest wykonana od nowa.
func TestRunRedoesWorkAfterCrashBeforeRename(t *testing.T) {
	logs, archiveDir := t.TempDir(), t.TempDir()
	writeCSV(t, logs, datafiles.Raw, "raw_20261102-0800.csv", rawLine(1), rawLine(3))
	writeCSV(t, logs, datafiles.Raw, "raw_20261102-0900.csv", rawLine(2))

	outDir := datafiles.Raw.Dir(archiveDir)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(outDir, ".raw.parquet.tmp")
	if err := os.WriteFile(tmp, []byte("PAR1 half-written"), 0o644); err != nil {
		t.Fatal(err)
	}
	bucket := filepath.Join(outDir, ".bucket-123.csv")
	if err := os.WriteFile(bucket, []byte("junk\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := run(logs, archiveDir, retention{})
	if err != nil {
		t.Fatal(err)
	}
	if res.rows != 3 || res.parquetWritten != 1 {
		t.Fatalf("run() = %+v, want 3 rows in 1 Parquet", res)
	}

	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf(".tmp still there (err=%v)", err)
	}
	if _, err := os.Stat(bucket); !os.IsNotExist(err) {
		t.Errorf("bucket leftover still there (err=%v)", err)
	}
	files := parquetFiles(t, archiveDir, datafiles.Raw)
	if len(files) != 1 {
		t.Fatalf("parquet files = %v, want exactly one", files)
	}
	if rows := readParquet[rawRow](t, files[0]); len(rows) != 3 {
		t.Errorf("rows = %d, want 3", len(rows))
	}
	if left := csvFiles(t, logs, datafiles.Raw); len(left) != 0 {
		t.Errorf("CSVs not deleted: %v", left)
	}
}

// 4: uszkodzone wiersze sa pomijane i liczone, reszta trafia do archiwum.
func TestMalformedRowsAreSkippedCountedAndTheRestArchived(t *testing.T) {
	logs := t.TempDir()
	bad := []string{
		"not-a-time,0x41,2A00",      // zly timestamp
		ts(2) + ",zz,2A00",          // zle id
		ts(3) + ",0x41,2A0",         // nieparzysta liczba cyfr hex
		ts(4) + ",0x41",             // za malo pol
		ts(5) + ",0x41,2A00,extra",  // za duzo pol
		"2026-11-02T08:00:06.12345", // ucieta linia (jedno pole)
	}
	rows := []string{rawLine(1)}
	rows = append(rows, bad...)
	rows = append(rows, rawLine(9))
	writeCSV(t, logs, datafiles.Raw, "raw_20261102-0800.csv", rows...)

	csvs := csvFiles(t, logs, datafiles.Raw)
	outDir := t.TempDir()
	stats, err := writeParquet(rawFormat, csvs, filepath.Join(outDir, "out.parquet"), outDir)
	if err != nil {
		t.Fatal(err)
	}
	if stats.rows != 2 || stats.skipped != int64(len(bad)) {
		t.Fatalf("stats rows=%d skipped=%d, want rows=2 skipped=%d", stats.rows, stats.skipped, len(bad))
	}

	archiveDir := t.TempDir()
	res, err := run(logs, archiveDir, retention{})
	if err != nil {
		t.Fatal(err)
	}
	if res.rows != 2 {
		t.Fatalf("run() = %+v, want 2 rows archived", res)
	}
	files := parquetFiles(t, archiveDir, datafiles.Raw)
	if len(files) != 1 {
		t.Fatalf("parquet files = %v, want exactly one", files)
	}
	got := readParquet[rawRow](t, files[0])
	if len(got) != 2 || got[0].Timestamp >= got[1].Timestamp {
		t.Errorf("rows = %+v, want the 2 good rows in order", got)
	}
	if left := csvFiles(t, logs, datafiles.Raw); len(left) != 0 {
		t.Errorf("CSV not deleted: %v", left)
	}
}

// 5: blokade trzyma inny proces -> drugi przebieg konczy sie bez bledu (exit 0) i nic nie robi.
func TestRunWithLockHeldDoesNoWork(t *testing.T) {
	logs, archiveDir := t.TempDir(), t.TempDir()
	writeCSV(t, logs, datafiles.Raw, "raw_20261102-0800.csv", rawLine(1))
	unlock, err := lock(archiveDir)
	if err != nil || unlock == nil {
		t.Fatalf("lock = %v, %v", unlock != nil, err)
	}
	defer unlock()

	// Retencja tez nie moze dzialac bez blokady: wolne miejsce zawsze "za male", a pliki stare.
	ret := retention{
		minFreePct: 15,
		statfs:     func(string) (uint64, uint64, error) { return 1, 100, nil },
		now:        func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) },
	}
	old := fakeParquet(t, archiveDir, "raw", "20261001-0000", "20261001-0359", 10)

	res, err := run(logs, archiveDir, ret)
	if err != nil {
		t.Fatalf("run() error = %v, want nil (exit 0)", err)
	}
	if !res.skipped || res.files != 0 || res.rows != 0 || res.deletedForRetention != 0 {
		t.Fatalf("run() = %+v, want skipped with no work", res)
	}
	if left := csvFiles(t, logs, datafiles.Raw); len(left) != 1 {
		t.Errorf("CSVs = %v, want the one CSV untouched", left)
	}
	if _, err := os.Stat(old); err != nil {
		t.Errorf("archive file touched while lock held: %v", err)
	}
	if got := parquetFiles(t, archiveDir, datafiles.Raw); len(got) != 1 {
		t.Errorf("parquet files = %v, want only the pre-existing one", got)
	}
}

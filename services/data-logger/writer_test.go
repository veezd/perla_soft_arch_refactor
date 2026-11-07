package main

import (
	"context"
	"encoding/csv"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"google.golang.org/protobuf/types/known/timestamppb"
)

// t0 to staly "teraz" testow: w srodku okresu godzinnego, wiec nazwy plikow sa przewidywalne.
var t0 = time.Date(2026, 11, 2, 8, 15, 0, 0, time.UTC)

func testFrame(id uint32, ts time.Time, signals ...string) *canGrpc.Frame {
	f := &canGrpc.Frame{Id: id, Name: "F", RawData: []byte{1, 2}, Timestamp: timestamppb.New(ts)}
	for _, s := range signals {
		f.Signals = append(f.Signals, &canGrpc.Signal{Name: s, Value: 1.5, Unit: "V"})
	}
	return f
}

// newTestWriter tworzy pusty katalog danych z podkatalogiem rodzaju i zwraca writer oraz root.
func newTestWriter(t *testing.T, kind datafiles.Kind, interval time.Duration, maxSize int64) (*rotatingCSV, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(kind.Dir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	return newRotatingCSV(root, kind, interval, maxSize), root
}

// dirNames zwraca posortowane nazwy wpisow katalogu (os.ReadDir sortuje po nazwie).
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string // nil dla pustego katalogu, tak jak puste want w expectFiles
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func readRows(t *testing.T, path string) [][]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("%s is not valid CSV: %v", path, err)
	}
	return rows
}

func expectFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	slices.Sort(want) // dirNames jest posortowane, wiec want tez; kolejnosc podana w tescie nie ma znaczenia
	if got := dirNames(t, dir); !reflect.DeepEqual(got, want) {
		t.Fatalf("files in %s = %v, want %v", dir, got, want)
	}
}

func expectRows(t *testing.T, path string, want ...[]string) {
	t.Helper()
	if got := readRows(t, path); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows of %s = %v, want %v", filepath.Base(path), got, want)
	}
}

func mustWriteFrame(t *testing.T, l *logger, f *canGrpc.Frame, now time.Time) {
	t.Helper()
	var rec []string
	if err := l.writeFrame(f, now, &rec); err != nil {
		t.Fatal(err)
	}
}

func mustClose(t *testing.T, ws ...*rotatingCSV) {
	t.Helper()
	for _, w := range ws {
		if err := w.close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWriteThreeFramesAndCloseLeavesOneCompleteFilePerKind(t *testing.T) {
	l, _, _ := newTestLogger(t, 8)
	ts := []time.Time{t0, t0.Add(time.Second), t0.Add(2 * time.Second)}
	mustWriteFrame(t, l, testFrame(0x41, ts[0], "A", "B"), t0)
	mustWriteFrame(t, l, testFrame(0x18FF50E5, ts[1], "C"), t0)
	mustWriteFrame(t, l, testFrame(0x42, ts[2]), t0) // ramka bez sygnalow: tylko wiersz raw
	mustClose(t, l.raw, l.signals)

	rawDir, sigDir := datafiles.Raw.Dir(l.cfg.dir), datafiles.Signals.Dir(l.cfg.dir)
	expectFiles(t, rawDir, "raw_20261102-0800.csv")
	expectFiles(t, sigDir, "signals_20261102-0800.csv")

	expectRows(t, filepath.Join(rawDir, "raw_20261102-0800.csv"),
		datafiles.Raw.Header,
		[]string{datafiles.FormatTime(ts[0]), "0x41", "0102"},
		[]string{datafiles.FormatTime(ts[1]), "0x18FF50E5", "0102"},
		[]string{datafiles.FormatTime(ts[2]), "0x42", "0102"},
	)
	expectRows(t, filepath.Join(sigDir, "signals_20261102-0800.csv"),
		datafiles.Signals.Header,
		[]string{datafiles.FormatTime(ts[0]), "0x41", "F", "A", "1.5", "V", ""},
		[]string{datafiles.FormatTime(ts[0]), "0x41", "F", "B", "1.5", "V", ""},
		[]string{datafiles.FormatTime(ts[1]), "0x18FF50E5", "F", "C", "1.5", "V", ""},
	)
}

func TestNoFileIsCreatedWithoutRows(t *testing.T) {
	w, root := newTestWriter(t, datafiles.Raw, time.Hour, 1<<20)
	if err := w.rotateIfDue(t0); err != nil {
		t.Fatal(err)
	}
	if err := w.sync(); err != nil {
		t.Fatal(err)
	}
	mustClose(t, w)
	expectFiles(t, datafiles.Raw.Dir(root))
}

func TestRotatesWhenTheRotationPeriodEnds(t *testing.T) {
	l, rep, _ := newTestLogger(t, 8)
	l.raw.interval, l.signals.interval = time.Minute, time.Minute
	inPeriod := time.Date(2026, 11, 2, 0, 59, 10, 0, time.UTC)
	last := time.Date(2026, 11, 2, 0, 59, 59, 0, time.UTC)
	next := time.Date(2026, 11, 2, 1, 0, 1, 0, time.UTC)

	mustWriteFrame(t, l, testFrame(0x41, inPeriod, "A"), inPeriod)
	mustWriteFrame(t, l, testFrame(0x42, last, "A"), last)
	mustWriteFrame(t, l, testFrame(0x43, next, "A"), next)

	for _, k := range datafiles.Kinds {
		// pierwszy okres zamkniety (.csv), drugi jeszcze w zapisie
		expectFiles(t, k.Dir(l.cfg.dir), k.Name+"_20261102-0059.csv", k.Name+"_20261102-0100.csv.part")
	}
	if got := rep.Counter("rotations").Load(); got != 2 {
		t.Fatalf("rotations = %d, want 2 (one per kind)", got)
	}
	mustClose(t, l.raw, l.signals)
	for _, k := range datafiles.Kinds {
		expectFiles(t, k.Dir(l.cfg.dir), k.Name+"_20261102-0059.csv", k.Name+"_20261102-0100.csv")
	}

	rawDir := datafiles.Raw.Dir(l.cfg.dir)
	expectRows(t, filepath.Join(rawDir, "raw_20261102-0059.csv"),
		datafiles.Raw.Header,
		[]string{datafiles.FormatTime(inPeriod), "0x41", "0102"},
		[]string{datafiles.FormatTime(last), "0x42", "0102"},
	)
	expectRows(t, filepath.Join(rawDir, "raw_20261102-0100.csv"),
		datafiles.Raw.Header,
		[]string{datafiles.FormatTime(next), "0x43", "0102"},
	)
}

func TestRotateIfDueClosesFileWithoutNewRows(t *testing.T) {
	w, root := newTestWriter(t, datafiles.Raw, time.Minute, 1<<20)
	dir := datafiles.Raw.Dir(root)
	if err := w.write(time.Date(2026, 11, 2, 0, 59, 59, 0, time.UTC), []string{"ts", "0x1", "00"}); err != nil {
		t.Fatal(err)
	}
	if err := w.rotateIfDue(time.Date(2026, 11, 2, 0, 59, 59, 900_000_000, time.UTC)); err != nil {
		t.Fatal(err)
	}
	expectFiles(t, dir, "raw_20261102-0059.csv.part")

	if err := w.rotateIfDue(time.Date(2026, 11, 2, 1, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	expectFiles(t, dir, "raw_20261102-0059.csv")
}

func TestRotatesBySizeAndNumbersFilesInTheSamePeriod(t *testing.T) {
	w, root := newTestWriter(t, datafiles.Raw, time.Hour, 1) // po naglowku limit jest juz przekroczony
	dir := datafiles.Raw.Dir(root)
	rows := [][]string{{"ts1", "0x1", "01"}, {"ts2", "0x2", "02"}, {"ts3", "0x3", "03"}}
	for _, r := range rows {
		if err := w.write(t0, r); err != nil {
			t.Fatal(err)
		}
	}
	expectFiles(t, dir, "raw_20261102-0800.csv", "raw_20261102-0800_1.csv", "raw_20261102-0800_2.csv.part")
	mustClose(t, w)
	expectFiles(t, dir, "raw_20261102-0800.csv", "raw_20261102-0800_1.csv", "raw_20261102-0800_2.csv")
	for i, name := range []string{"raw_20261102-0800.csv", "raw_20261102-0800_1.csv", "raw_20261102-0800_2.csv"} {
		expectRows(t, filepath.Join(dir, name), datafiles.Raw.Header, rows[i])
	}
}

func TestNoSizeRotationBelowTheLimit(t *testing.T) {
	w, root := newTestWriter(t, datafiles.Raw, time.Hour, 1<<20)
	for i := range 3 {
		if err := w.write(t0, []string{"ts", "0x" + strconv.Itoa(i), "00"}); err != nil {
			t.Fatal(err)
		}
	}
	mustClose(t, w)
	expectFiles(t, datafiles.Raw.Dir(root), "raw_20261102-0800.csv")
}

func TestNewWriterInTheSamePeriodAfterRestartGetsNextSuffix(t *testing.T) {
	w, root := newTestWriter(t, datafiles.Raw, time.Hour, 1<<20)
	if err := w.write(t0, []string{"ts1", "0x1", "01"}); err != nil {
		t.Fatal(err)
	}
	mustClose(t, w)

	again := newRotatingCSV(root, datafiles.Raw, time.Hour, 1<<20)
	if err := again.write(t0.Add(time.Minute), []string{"ts2", "0x2", "02"}); err != nil {
		t.Fatal(err)
	}
	mustClose(t, again)
	expectFiles(t, datafiles.Raw.Dir(root), "raw_20261102-0800.csv", "raw_20261102-0800_1.csv")
}

// Wiersze czekaja w buforze do fsync, a fsync nie jest wolany, gdy nic nie czeka.
func TestSyncFlushesBufferedRowsAndSkipsCleanFile(t *testing.T) {
	w, root := newTestWriter(t, datafiles.Raw, time.Hour, 1<<20)
	syncs := 0
	w.onSync = func() { syncs++ }
	part := filepath.Join(datafiles.Raw.Dir(root), "raw_20261102-0800.csv.part")

	if err := w.write(t0, []string{"ts1", "0x1", "01"}); err != nil {
		t.Fatal(err)
	}
	if syncs != 1 {
		t.Fatalf("syncs after open = %d, want 1 (header)", syncs)
	}
	expectRows(t, part, datafiles.Raw.Header) // wiersz jeszcze w buforze

	if err := w.sync(); err != nil {
		t.Fatal(err)
	}
	if syncs != 2 {
		t.Fatalf("syncs = %d, want 2", syncs)
	}
	expectRows(t, part, datafiles.Raw.Header, []string{"ts1", "0x1", "01"})

	if err := w.sync(); err != nil {
		t.Fatal(err)
	}
	if syncs != 2 {
		t.Fatalf("syncs = %d, want still 2 for a clean file", syncs)
	}
	mustClose(t, w)
}

// Po uplywie fsync-interval petla sama wypycha bufor i robi fsync (bez zamykania pliku).
func TestLoopSyncsRowsToDiskWhenFsyncIntervalElapses(t *testing.T) {
	l, rep, _ := newTestLogger(t, 8) // fsyncInterval 20 ms
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- l.loop(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	l.onResponse(&canGrpc.SubscribeResponse{Frame: testFrame(0x41, t0)}) // bez sygnalow: tylko log raw

	// 1 fsync to naglowek przy otwarciu pliku, 2. to fsync wiersza po uplywie interwalu
	deadline := time.Now().Add(2 * time.Second)
	for rep.Counter("fsyncs").Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("fsyncs = %d after 2 s, want >= 2", rep.Counter("fsyncs").Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	parts, err := filepath.Glob(filepath.Join(datafiles.Raw.Dir(l.cfg.dir), "*"+datafiles.PartExt))
	if err != nil || len(parts) != 1 {
		t.Fatalf("part files = %v, %v, want exactly one open file", parts, err)
	}
	expectRows(t, parts[0], datafiles.Raw.Header, []string{datafiles.FormatTime(t0), "0x41", "0102"})
}

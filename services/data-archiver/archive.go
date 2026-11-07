package main

import (
	"cmp"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress/zstd"
)

const (
	// Szerokosc kubelka czasu przy sortowaniu. W pamieci jest naraz tylko jeden kubelek:
	// ~110 tys. wierszy sygnalow przy obecnym ruchu, ~550 tys. przy pelnym obciazeniu magistrali.
	bucketWidth  = time.Minute
	rowsPerGroup = 256 << 10
	writeBatch   = 4096

	journalName   = ".journal.json"
	bucketPattern = ".bucket-*"
)

// journal zapisywany miedzy zakonczeniem pliku .tmp a usunieciem CSV. Jesli archiwizator
// padnie w tym miejscu, nastepne uruchomienie dokonczy operacje zamiast zarchiwizowac
// te same CSV drugi raz.
type journal struct {
	Tmp   string   `json:"tmp"`
	Final string   `json:"final"`
	CSVs  []string `json:"csvs"`
}

// runResult to to, co przebieg zarchiwizowal (raportowane jako liczniki w status reporterze).
type runResult struct {
	files          int64 // pliki CSV zuzyte (zarchiwizowane albo puste i usuniete)
	rows           int64 // wiersze zapisane do Parquet
	parquetWritten int64 // pliki Parquet
	skipped        bool  // inny archiwizator trzymal blokade, nic nie zrobiono

	deletedForRetention int64 // pliki Parquet usuniete przez retencje miejsca
	retentionExhausted  bool  // retencja nie zwolnila dosc miejsca (DEGRADED)
}

func (r *runResult) add(o runResult) {
	r.files += o.files
	r.rows += o.rows
	r.parquetWritten += o.parquetWritten
	r.deletedForRetention += o.deletedForRetention
}

// archive scala wszystkie zamkniete pliki CSV danego rodzaju w jeden posortowany po czasie
// plik Parquet <archiveDir>/<kind>/<kind>_<od>_<do>.parquet, a potem usuwa te CSV.
func archive[T any](format rowFormat[T], logsDir, archiveDir string) (runResult, error) {
	kind := format.kind
	outDir := kind.Dir(archiveDir)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return runResult{}, err
	}
	if err := recoverJournal(outDir); err != nil {
		return runResult{}, fmt.Errorf("recover journal: %w", err)
	}
	cleanTemp(outDir)

	csvs, err := filepath.Glob(filepath.Join(kind.Dir(logsDir), "*"+datafiles.CSVExt))
	if err != nil {
		return runResult{}, err
	}
	slices.Sort(csvs)
	if len(csvs) == 0 {
		slog.Info("nothing to archive", "kind", kind.Name)
		return runResult{}, nil
	}

	started := time.Now()
	tmp := filepath.Join(outDir, "."+kind.Name+".parquet.tmp")
	stats, err := writeParquet(format, csvs, tmp, outDir)
	if err != nil {
		os.Remove(tmp)
		return runResult{}, err
	}

	if stats.rows == 0 {
		os.Remove(tmp)
		slog.Info("no rows in CSV files, removing them", "kind", kind.Name, "files", len(csvs))
		if err := removeAll(csvs); err != nil {
			return runResult{}, err
		}
		return runResult{files: int64(len(csvs))}, nil
	}

	final := freeParquetName(outDir, kind.Name, stats.minTs, stats.maxTs)
	j := journal{Tmp: filepath.Base(tmp), Final: filepath.Base(final), CSVs: csvs}
	if err := writeJournal(outDir, j); err != nil {
		os.Remove(tmp)
		return runResult{}, err
	}
	if err := commit(outDir, j); err != nil {
		return runResult{}, err
	}
	slog.Info("archived", "kind", kind.Name, "file", final, "csv_files", len(csvs), "rows", stats.rows,
		"skipped_rows", stats.skipped, "took", time.Since(started).Round(time.Millisecond))
	return runResult{files: int64(len(csvs)), rows: stats.rows, parquetWritten: 1}, nil
}

type convertStats struct {
	rows, skipped int64
	minTs, maxTs  time.Time
}

// writeParquet sortuje wiersze wszystkich CSV po czasie i zapisuje je do tmp. Sortowanie
// zewnetrzne w dwoch przebiegach, zeby pamiec nie rosla z rozmiarem okna:
//  1. wiersze z CSV trafiaja do tymczasowych plikow-kubelkow wedlug minuty timestampu,
//  2. kubelki sa po kolei wczytywane, sortowane (stabilnie, wiec sygnaly jednej ramki
//     zostaja w kolejnosci z CSV) i dopisywane do Parquet.
func writeParquet[T any](format rowFormat[T], csvs []string, tmp, outDir string) (convertStats, error) {
	var stats convertStats
	buckets := newBucketSet(outDir)
	defer buckets.removeAll()

	var minUs, maxUs int64
	for _, path := range csvs {
		err := readCSV(path, format.kind, func(rec []string) error {
			_, ts, err := format.parse(rec)
			if err != nil {
				return errRow{err}
			}
			if stats.rows == 0 || ts < minUs {
				minUs = ts
			}
			if stats.rows == 0 || ts > maxUs {
				maxUs = ts
			}
			stats.rows++
			return buckets.add(ts, rec)
		}, &stats.skipped)
		if err != nil {
			return stats, fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := buckets.closeFiles(); err != nil {
		return stats, err
	}
	if stats.rows == 0 {
		return stats, nil
	}

	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return stats, err
	}
	defer f.Close()
	w := parquet.NewGenericWriter[T](f,
		parquet.Compression(&zstd.Codec{}),
		parquet.MaxRowsPerRowGroup(rowsPerGroup),
		parquet.SortingWriterConfig(parquet.SortingColumns(parquet.Ascending("timestamp"))),
	)

	type keyed struct {
		ts  int64
		row T
	}
	var rows []keyed
	batch := make([]T, 0, writeBatch)
	for _, key := range buckets.keys() {
		rows = rows[:0]
		err := readCSV(buckets.path(key), format.kind, func(rec []string) error {
			row, ts, err := format.parse(rec)
			if err != nil {
				return errRow{err}
			}
			rows = append(rows, keyed{ts: ts, row: row})
			return nil
		}, new(int64))
		if err != nil {
			return stats, err
		}
		slices.SortStableFunc(rows, func(a, b keyed) int { return cmp.Compare(a.ts, b.ts) })

		for i := 0; i < len(rows); i += writeBatch {
			batch = batch[:0]
			for _, r := range rows[i:min(i+writeBatch, len(rows))] {
				batch = append(batch, r.row)
			}
			if _, err := w.Write(batch); err != nil {
				return stats, fmt.Errorf("write parquet: %w", err)
			}
		}
		os.Remove(buckets.path(key))
	}
	clear(rows) // zwalnia referencje do wierszy ostatniego kubelka
	if err := w.Close(); err != nil {
		return stats, fmt.Errorf("write parquet: %w", err)
	}
	if err := f.Sync(); err != nil {
		return stats, err
	}
	stats.minTs, stats.maxTs = time.UnixMicro(minUs), time.UnixMicro(maxUs)
	return stats, nil
}

// errRow oznacza blad pojedynczego wiersza: wiersz jest pomijany, a nie przerywa archiwizacji.
type errRow struct{ err error }

func (e errRow) Error() string { return e.err.Error() }

// readCSV wola fn dla kazdego wiersza danych. Wiersze uszkodzone (np. uciety ostatni wiersz po
// awarii, zla liczba pol, niepoprawna wartosc) sa pomijane i liczone w skipped.
func readCSV(path string, kind datafiles.Kind, fn func(rec []string) error, skipped *int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.FieldsPerRecord = len(kind.Header)
	r.ReuseRecord = true

	first := true
	var fileSkipped int64
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if first {
			first = false
			if err == nil && slices.Equal(rec, kind.Header) {
				continue
			}
		}
		if err == nil {
			err = fn(rec)
		}
		if err == nil {
			continue
		}
		var perr *csv.ParseError // takze zla liczba pol (csv.ErrFieldCount)
		if !errors.As(err, &perr) && !isRowError(err) {
			return err
		}
		fileSkipped++
		if fileSkipped <= 5 {
			line, _ := r.FieldPos(0)
			slog.Warn("skipping malformed row", "file", path, "line", line, "err", err)
		}
	}
	if fileSkipped > 5 {
		slog.Warn("skipped malformed rows", "file", path, "count", fileSkipped)
	}
	*skipped += fileSkipped
	return nil
}

func isRowError(err error) bool {
	var re errRow
	return errors.As(err, &re)
}

func freeParquetName(dir, kind string, from, to time.Time) string {
	base := filepath.Join(dir, fmt.Sprintf("%s_%s_%s", kind, datafiles.NameTime(from), datafiles.NameTime(to)))
	name := base + ".parquet"
	for n := 1; exists(name); n++ {
		name = fmt.Sprintf("%s_%d.parquet", base, n)
	}
	return name
}

func writeJournal(dir string, j journal) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, journalName)
	tmp := path + ".tmp"
	if err := writeFileSync(tmp, data); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return datafiles.SyncDir(dir)
}

// commit przenosi gotowy .tmp pod docelowa nazwe, usuwa zarchiwizowane CSV i na koncu journal.
// Kazdy krok jest idempotentny, wiec mozna go powtorzyc po awarii.
func commit(dir string, j journal) error {
	tmp, final := filepath.Join(dir, j.Tmp), filepath.Join(dir, j.Final)
	if exists(tmp) {
		if err := os.Rename(tmp, final); err != nil {
			return err
		}
		if err := datafiles.SyncDir(dir); err != nil {
			return err
		}
	}
	if !exists(final) {
		return fmt.Errorf("archive %s missing, keeping CSV files", final)
	}
	if err := removeAll(j.CSVs); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, journalName)); err != nil {
		return err
	}
	return datafiles.SyncDir(dir)
}

// recoverJournal dokancza przerwany commit. Journal powstaje dopiero po zapisaniu i fsyncu .tmp,
// wiec .tmp wskazany w journalu jest kompletny.
func recoverJournal(dir string) error {
	path := filepath.Join(dir, journalName)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var j journal
	if err := json.Unmarshal(data, &j); err != nil {
		slog.Warn("removing unreadable journal", "file", path, "err", err)
		return os.Remove(path)
	}
	if !exists(filepath.Join(dir, j.Tmp)) && !exists(filepath.Join(dir, j.Final)) {
		slog.Warn("journal points to missing archive, CSV files will be archived again", "file", path)
		return os.Remove(path)
	}
	slog.Warn("finishing interrupted archive run", "file", j.Final, "csv_files", len(j.CSVs))
	return commit(dir, j)
}

// cleanTemp usuwa pliki tymczasowe sortowania zostawione przez przerwany proces.
func cleanTemp(dir string) {
	leftovers, _ := filepath.Glob(filepath.Join(dir, bucketPattern))
	for _, p := range leftovers {
		os.Remove(p)
	}
}

func removeAll(paths []string) error {
	dirs := map[string]bool{}
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		dirs[filepath.Dir(p)] = true
	}
	for d := range dirs {
		if err := datafiles.SyncDir(d); err != nil {
			return err
		}
	}
	return nil
}

func writeFileSync(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

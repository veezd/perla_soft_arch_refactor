package main

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"

	"golang.org/x/sys/unix"
)

const (
	// Pliki Parquet z ostatnich 24 h nigdy nie sa usuwane przez retencje.
	retentionKeep = 24 * time.Hour

	// Powod DEGRADED, gdy retencja nie zwolnila dosc miejsca (stala tresc, testy i health-monitor).
	reasonRetentionExhausted = "disk low, retention exhausted"
)

// retention to polityka miejsca na dysku archiwum razem z zaleznosciami podmienianymi w testach
// (nil = prawdziwe). Zerowa wartosc polityki (oba limity 0) nic nie usuwa.
type retention struct {
	minFreePct      float64 // usuwaj, dopoki wolne miejsce na partycji archiwum < tyle procent; 0 = bez progu
	maxArchiveBytes int64   // usuwaj, dopoki rozmiar plikow Parquet > tyle bajtow; 0 = bez limitu

	statfs func(dir string) (free, total uint64, err error) // domyslnie unix.Statfs
	now    func() time.Time                                 // domyslnie time.Now
}

func (r retention) enabled() bool { return r.minFreePct > 0 || r.maxArchiveBytes > 0 }

func (r retention) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func (r retention) diskFree(dir string) (freePct float64, err error) {
	statfs := r.statfs
	if statfs == nil {
		statfs = unixStatfs
	}
	free, total, err := statfs(dir)
	if err != nil {
		return 0, err
	}
	if total == 0 {
		return 100, nil // brak informacji o rozmiarze (np. pseudo-system plikow): nie ruszamy danych
	}
	return float64(free) / float64(total) * 100, nil
}

// unixStatfs zwraca wolne miejsce dostepne dla zwyklego uzytkownika (jak df) i rozmiar partycji.
func unixStatfs(dir string) (free, total uint64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize)
	return uint64(st.Bavail) * bsize, uint64(st.Blocks) * bsize, nil
}

// retentionResult to wynik jednego przebiegu retencji.
type retentionResult struct {
	deleted   int64 // usuniete pliki Parquet
	exhausted bool  // limity nadal przekroczone, a nie ma juz czego usunac
}

// parquetFile to plik archiwum z czasami odczytanymi z nazwy <rodzaj>_<od>_<do>[_n].parquet.
type parquetFile struct {
	path     string
	size     int64
	from, to time.Time
}

var parquetNameRe = regexp.MustCompile(`^(?:raw|signals)_(\d{8}-\d{4})_(\d{8}-\d{4})(?:_\d+)?\.parquet$`)

// parseParquetName zwraca czasy <od> i <do> z nazwy pliku Parquet (UTC, z dokladnoscia do minuty).
func parseParquetName(name string) (from, to time.Time, ok bool) {
	m := parquetNameRe.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, time.Time{}, false
	}
	from, err1 := time.Parse(datafiles.NameTimeLayout, m[1])
	to, err2 := time.Parse(datafiles.NameTimeLayout, m[2])
	if err1 != nil || err2 != nil {
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}

// listParquet zwraca pliki Parquet obu rodzajow (nierozpoznane nazwy sa pomijane) oraz laczny
// rozmiar wszystkich plikow *.parquet w archiwum.
func listParquet(archiveDir string) (files []parquetFile, totalSize int64, err error) {
	for _, kind := range datafiles.Kinds {
		dir := kind.Dir(archiveDir)
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		for _, e := range entries {
			if e.IsDir() || filepath.Ext(e.Name()) != ".parquet" {
				continue
			}
			info, err := e.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, 0, err
			}
			totalSize += info.Size()
			from, to, ok := parseParquetName(e.Name())
			if !ok {
				slog.Warn("retention ignores unrecognised file", "file", filepath.Join(dir, e.Name()))
				continue
			}
			files = append(files, parquetFile{path: filepath.Join(dir, e.Name()), size: info.Size(), from: from, to: to})
		}
	}
	// Od najstarszego wg <od>; przy remisie (raw i signals tego samego okna) po sciezce, zeby kolejnosc byla stala.
	slices.SortFunc(files, func(a, b parquetFile) int {
		return cmp.Or(a.from.Compare(b.from), cmp.Compare(a.path, b.path))
	})
	return files, totalSize, nil
}

// enforceRetention usuwa najstarsze pliki Parquet (wg <od> z nazwy, razem raw i signals),
// dopoki wolne miejsce < minFreePct albo rozmiar archiwum > maxArchiveBytes. Nie rusza plikow
// CSV (nie ma ich w archiwum) ani plikow obejmujacych ostatnie 24 h. Gdy to nie wystarcza,
// zwraca exhausted. Po kazdym usunieciu robi fsync katalogu.
func enforceRetention(archiveDir string, r retention) (retentionResult, error) {
	var res retentionResult
	if !r.enabled() {
		return res, nil
	}
	files, size, err := listParquet(archiveDir)
	if err != nil {
		return res, err
	}

	// Wolne miejsce czytamy za kazdym razem od nowa: statfs po unlink pokazuje juz zwolnione bloki.
	tooFull := func() (bool, error) {
		if r.maxArchiveBytes > 0 && size > r.maxArchiveBytes {
			return true, nil
		}
		if r.minFreePct > 0 {
			pct, err := r.diskFree(archiveDir)
			if err != nil {
				return false, fmt.Errorf("statfs %s: %w", archiveDir, err)
			}
			return pct < r.minFreePct, nil
		}
		return false, nil
	}

	cutoff := r.clock().Add(-retentionKeep)
	for _, f := range files {
		full, err := tooFull()
		if err != nil {
			return res, err
		}
		if !full {
			return res, nil
		}
		// Plik jest chroniony, jesli jego okno siega w ostatnie 24 h (<do> jest z dokladnoscia do minuty).
		if f.to.Add(time.Minute).After(cutoff) {
			continue
		}
		if err := os.Remove(f.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return res, err
		}
		if err := datafiles.SyncDir(filepath.Dir(f.path)); err != nil {
			return res, err
		}
		size -= f.size
		res.deleted++
		slog.Warn("retention deleted archive file", "file", f.path, "bytes", f.size)
	}

	full, err := tooFull()
	if err != nil {
		return res, err
	}
	if full {
		res.exhausted = true
		slog.Error("retention exhausted: disk still low, nothing left to delete", "archive_dir", archiveDir)
	}
	return res, nil
}

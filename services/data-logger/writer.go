package main

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"
)

const writeBufferSize = 64 << 10

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// rotatingCSV dopisuje wiersze do <dir>/<kind>_<YYYYMMDD-HHMM>[_n].csv.part i zamyka plik
// (zmiana nazwy na .csv) na granicy okresu rotacji albo po przekroczeniu maxSize.
// Plik jest otwierany dopiero przy pierwszym wierszu, wiec gdy nie ma danych (np. can-bridge
// lezy) nie powstaja puste pliki. Uzywany z jednej goroutine.
type rotatingCSV struct {
	dir      string
	kind     datafiles.Kind
	interval time.Duration
	maxSize  int64

	f      *os.File
	path   string // sciezka .part otwartego pliku
	period time.Time
	count  *countingWriter
	buf    *bufio.Writer
	cw     *csv.Writer
	dirty  bool // sa wiersze nie utrwalone przez fsync

	// opcjonalne, wolane z tej samej goroutine: po udanym fsync i po zamknieciu pliku
	// z powodu konca okresu albo limitu rozmiaru (nie przy zamykaniu uslugi)
	onSync, onRotate func()
}

func newRotatingCSV(root string, kind datafiles.Kind, interval time.Duration, maxSize int64) *rotatingCSV {
	return &rotatingCSV{dir: kind.Dir(root), kind: kind, interval: interval, maxSize: maxSize}
}

// periodOf zwraca poczatek okresu rotacji, okresy sa wyrownane do UTC (np. pelne godziny).
func (w *rotatingCSV) periodOf(now time.Time) time.Time {
	return now.UTC().Truncate(w.interval)
}

func (w *rotatingCSV) write(now time.Time, record []string) error {
	if w.f != nil && (!w.periodOf(now).Equal(w.period) || w.count.n >= w.maxSize) {
		if err := w.rotate(); err != nil {
			return err
		}
	}
	if w.f == nil {
		if err := w.open(now); err != nil {
			return err
		}
	}
	if err := w.cw.Write(record); err != nil {
		return fmt.Errorf("write %s: %w", w.path, err)
	}
	w.dirty = true
	return nil
}

// rotateIfDue zamyka plik po koncu okresu takze wtedy, gdy nie przychodza nowe wiersze,
// zeby archiwizator mogl go zabrac.
func (w *rotatingCSV) rotateIfDue(now time.Time) error {
	if w.f != nil && !w.periodOf(now).Equal(w.period) {
		return w.rotate()
	}
	return nil
}

// rotate zamyka plik z powodu rotacji (koniec okresu albo limit rozmiaru).
func (w *rotatingCSV) rotate() error {
	if err := w.close(); err != nil {
		return err
	}
	if w.onRotate != nil {
		w.onRotate()
	}
	return nil
}

// sync wypycha bufor do pliku i robi fsync.
func (w *rotatingCSV) sync() error {
	if w.f == nil || !w.dirty {
		return nil
	}
	w.cw.Flush()
	if err := w.cw.Error(); err != nil {
		return fmt.Errorf("flush %s: %w", w.path, err)
	}
	if err := w.f.Sync(); err != nil {
		return fmt.Errorf("fsync %s: %w", w.path, err)
	}
	w.dirty = false
	if w.onSync != nil {
		w.onSync()
	}
	return nil
}

func (w *rotatingCSV) open(now time.Time) error {
	period := w.periodOf(now)
	path, err := w.freeName(period)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	w.f, w.path, w.period = f, path, period
	w.count = &countingWriter{w: f}
	w.buf = bufio.NewWriterSize(w.count, writeBufferSize)
	w.cw = csv.NewWriter(w.buf) // csv uzywa w.buf bezposrednio, bez drugiego bufora

	if err := w.cw.Write(w.kind.Header); err != nil {
		return fmt.Errorf("write header %s: %w", path, err)
	}
	w.dirty = true
	if err := w.sync(); err != nil {
		return err
	}
	if err := datafiles.SyncDir(w.dir); err != nil {
		return fmt.Errorf("fsync dir %s: %w", w.dir, err)
	}
	slog.Info("opened log file", "file", path)
	return nil
}

// freeName zwraca pierwsza wolna nazwe dla okresu: <kind>_<czas>.csv.part, potem _1, _2...
// (po restarcie albo po przekroczeniu rozmiaru w tym samym okresie).
func (w *rotatingCSV) freeName(period time.Time) (string, error) {
	base := filepath.Join(w.dir, w.kind.Name+"_"+datafiles.NameTime(period))
	for n := range 10000 {
		name := base
		if n > 0 {
			name = fmt.Sprintf("%s_%d", base, n)
		}
		name += datafiles.CSVExt
		if exists(name) || exists(name+datafiles.PartExt) {
			continue
		}
		return name + datafiles.PartExt, nil
	}
	return "", fmt.Errorf("no free file name for %s", base)
}

// close utrwala i zamyka plik, potem zmienia nazwe z .csv.part na .csv.
func (w *rotatingCSV) close() error {
	if w.f == nil {
		return nil
	}
	syncErr := w.sync()
	closeErr := w.f.Close()
	path := w.path
	w.f, w.path, w.count, w.buf, w.cw = nil, "", nil, nil, nil
	if err := errors.Join(syncErr, closeErr); err != nil {
		return err
	}
	if err := finalize(path); err != nil {
		return err
	}
	slog.Info("closed log file", "file", path[:len(path)-len(datafiles.PartExt)])
	return nil
}

// finalize zmienia nazwe .csv.part na .csv i utrwala katalog.
func finalize(partPath string) error {
	final := partPath[:len(partPath)-len(datafiles.PartExt)]
	if err := os.Rename(partPath, final); err != nil {
		return fmt.Errorf("rename %s: %w", partPath, err)
	}
	if err := datafiles.SyncDir(filepath.Dir(final)); err != nil {
		return fmt.Errorf("fsync dir %s: %w", filepath.Dir(final), err)
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

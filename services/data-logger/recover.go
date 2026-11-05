package main

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"
)

const recoverChunk = 64 << 10

// recoverParts domyka pliki .csv.part zostawione przez przerwany proces (crash uslugi,
// utrata zasilania). Ucina niepelny ostatni wiersz (i ewentualne bajty zerowe na koncu),
// a plik z samym naglowkiem albo bez zadnego pelnego wiersza usuwa.
func recoverParts(dir string) error {
	parts, err := filepath.Glob(filepath.Join(dir, "*"+datafiles.CSVExt+datafiles.PartExt))
	if err != nil {
		return err
	}
	for _, path := range parts {
		if err := recoverPart(path); err != nil {
			return fmt.Errorf("recover %s: %w", path, err)
		}
	}
	return nil
}

func recoverPart(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	end, err := lastNewline(f, info.Size())
	if err != nil {
		return err
	}
	headerEnd, err := firstNewline(f, min(info.Size(), recoverChunk))
	if err != nil {
		return err
	}

	if end < 0 || end == headerEnd {
		// brak pelnego wiersza danych
		f.Close()
		if err := os.Remove(path); err != nil {
			return err
		}
		slog.Warn("removed unfinished log file without data", "file", path)
		return datafiles.SyncDir(filepath.Dir(path))
	}

	if cut := info.Size() - (end + 1); cut > 0 {
		if err := f.Truncate(end + 1); err != nil {
			return err
		}
		slog.Warn("truncated partial last row of unfinished log file", "file", path, "bytes_cut", cut)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	f.Close()
	if err := finalize(path); err != nil {
		return err
	}
	slog.Info("recovered unfinished log file", "file", path[:len(path)-len(datafiles.PartExt)])
	return nil
}

// firstNewline zwraca pozycje pierwszego '\n' (koniec naglowka) w pierwszych size bajtach albo -1.
func firstNewline(f *os.File, size int64) (int64, error) {
	buf := make([]byte, size)
	if _, err := f.ReadAt(buf, 0); err != nil && err != io.EOF {
		return 0, err
	}
	return int64(bytes.IndexByte(buf, '\n')), nil
}

// lastNewline zwraca pozycje ostatniego '\n' w pierwszych size bajtach pliku albo -1.
func lastNewline(f *os.File, size int64) (int64, error) {
	buf := make([]byte, recoverChunk)
	for end := size; end > 0; {
		start := max(end-recoverChunk, 0)
		chunk := buf[:end-start]
		if _, err := f.ReadAt(chunk, start); err != nil && err != io.EOF {
			return 0, err
		}
		if i := bytes.LastIndexByte(chunk, '\n'); i >= 0 {
			return start + int64(i), nil
		}
		end = start
	}
	return -1, nil
}

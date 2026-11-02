package main

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Limit otwartych plikow kubelkow. Dane przychodza prawie po kolei, wiec zwykle otwarty jest
// jeden-dwa kubelki; po przekroczeniu limitu wszystkie sa zamykane i otwierane ponownie
// w trybie dopisywania.
const maxOpenBuckets = 256

type bucketFile struct {
	f  *os.File
	cw *csv.Writer
}

// bucketSet rozdziela wiersze CSV do plikow <dir>/.bucket-<n>.csv, gdzie n to numer
// minuty timestampu (bucketWidth). Pliki sa tymczasowe, nie wymagaja fsync.
type bucketSet struct {
	dir   string
	open  map[int64]*bucketFile
	known map[int64]struct{}
}

func newBucketSet(dir string) *bucketSet {
	return &bucketSet{dir: dir, open: map[int64]*bucketFile{}, known: map[int64]struct{}{}}
}

func (b *bucketSet) path(key int64) string {
	return filepath.Join(b.dir, strings.Replace(bucketPattern, "*", fmt.Sprint(key), 1)+".csv")
}

func (b *bucketSet) add(tsMicros int64, rec []string) error {
	key := floorDiv(tsMicros, bucketWidth.Microseconds())
	bf, ok := b.open[key]
	if !ok {
		if len(b.open) >= maxOpenBuckets {
			if err := b.closeFiles(); err != nil {
				return err
			}
		}
		f, err := os.OpenFile(b.path(key), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		bf = &bucketFile{f: f, cw: csv.NewWriter(bufio.NewWriterSize(f, 64<<10))}
		b.open[key] = bf
		b.known[key] = struct{}{}
	}
	return bf.cw.Write(rec)
}

func (b *bucketSet) closeFiles() error {
	var errs []error
	for key, bf := range b.open {
		bf.cw.Flush()
		errs = append(errs, bf.cw.Error(), bf.f.Close())
		delete(b.open, key)
	}
	return errors.Join(errs...)
}

// keys zwraca numery kubelkow rosnaco (chronologicznie).
func (b *bucketSet) keys() []int64 {
	return slices.Sorted(maps.Keys(b.known))
}

func (b *bucketSet) removeAll() {
	b.closeFiles()
	for key := range b.known {
		os.Remove(b.path(key))
	}
}

// floorDiv dzieli z zaokragleniem w dol takze dla ujemnych timestampow (przed 1970).
func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

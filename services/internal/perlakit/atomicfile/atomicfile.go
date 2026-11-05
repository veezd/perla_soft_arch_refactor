// Package atomicfile zapisuje pliki atomowo: tmp w tym samym katalogu, fsync, rename,
// fsync katalogu. Po utracie zasilania plik ma stara albo nowa tresc, nigdy polowiczna.
package atomicfile

import (
	"fmt"
	"os"
	"path/filepath"
)

// Write zapisuje data do path z uprawnieniami perm. Plik tymczasowy to path+".tmp";
// pozostalosc po crashu jest usuwana przy nastepnym Write (Read jej nie widzi).
func Write(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove stale %s: %w", tmp, err)
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("create %s: %w", tmp, err)
	}
	fail := func(step string, err error) error {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("%s %s: %w", step, tmp, err)
	}
	// umask moze zawezic perm przy tworzeniu, a kontrakt to dokladnie perm
	if err := f.Chmod(perm); err != nil {
		return fail("chmod", err)
	}
	if _, err := f.Write(data); err != nil {
		return fail("write", err)
	}
	if err := f.Sync(); err != nil {
		return fail("fsync", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("close %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return syncDir(filepath.Dir(path))
}

// Read zwraca zawartosc pliku zapisanego przez Write.
func Read(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open dir %s: %w", dir, err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("fsync dir %s: %w", dir, err)
	}
	return nil
}

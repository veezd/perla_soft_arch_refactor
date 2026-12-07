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

	// Jeżeli wystąpi inny błąd niż *PathError (nie ma takiego pliku) wyrzuca błąd.
	if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("atomic write: clearing temp file from previous run: %s: %w", tmp, err)
	}

	// Tworzy plik zgodnie z flagami: write-only, utwórz plik tylko gdy nie istnieje
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("atomic write: create file %s: %w", tmp, err)
	}

	fail := func(step string, err error) error {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("atomic write: %s %s: %w", step, tmp, err)
	}

	// umask może nadpisać uprawnienia pliku przy tworzeniu, nadpisuje je permissions podanymi jako argument.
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

// Read zwraca zawartosc pliku lub błąd zgodnie z os package.
func Read(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// syncDir fsyncuje katalog, żeby po awarii zasilania utrwalona była sama
// zmiana nazwy pliku po rename (dirent). Nie synchronizuje zawartości
// plików w katalogu — to osobna operacja: fsync pliku przed rename.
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

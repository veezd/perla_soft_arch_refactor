// Package datafiles opisuje format plikow CSV wspolny dla data-logger (zapis)
// i data-archiver (odczyt): katalogi, naglowki, nazwy plikow i format pol.
package datafiles

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

/*
Rzeczy do zrobienia : stestować ręcznie działanie liba + dowiedziec się więcej o SyncDir.
*/
const (
	// RFC 3339, UTC, YYYY-MM-DDTHH:MM:SS[ułamki sekund]Z/+/-[strefa czasowa].
	// Zawsze 6 cyfr po przecinku (mikrosekundy), np. 2026-11-02T08:15:00.123456Z.
	// Zamiast Z może pojawić się +/- jako przesunięcie od UTC.
	TimeLayout = "2006-01-02T15:04:05.000000Z07:00"

	// Czas w nazwach plikow, z dokladnoscia do minuty, np. 20261102-0800.
	NameTimeLayout = "2006-01-02_15-04"

	CSVExt = ".csv"

	// Plik w trakcie zapisu ma nazwe <nazwa>.csv.part, po zamknieciu dostaje nazwe <nazwa>.csv.
	// Archiwizator czyta wylacznie pliki .csv.
	PartExt = ".part"
)

// Kind to rodzaj logu: osobny podkatalog, prefiks nazw plikow i naglowek CSV.
type Kind struct {
	Name   string
	Header []string
}

var (
	// Log surowych ramek : 2026-11-02T08:15:00.123456Z 0x12 FF991100
	Raw = Kind{Name: "raw", Header: []string{"timestamp", "id", "data"}}

	// Log zdekodowanej ramki :
	// TimestampX frameNameX sigName1 sigVal1 unit1 label1.
	// TimestampX frameNameX sigName2 sigVal2 unit2 label2.
	Decoded = Kind{Name: "signal", Header: []string{"timestamp", "frame_name", "signal_name", "value", "unit", "label"}}

	Kinds = []Kind{Raw, Decoded}
)

// Dir zwraca katalog plikow danego rodzaju w katalogu root.
// Argument root to bezwzględna scieżka w systemie pod którą mają się znaleźć katalogi "Raw" i "Decoded".
func (k Kind) Dir(root string) string {
	return filepath.Join(root, k.Name)
}

// FormatTime zwraca podany czas time.Time jako ciąg znaków (string).
func FormatTime(t time.Time) string {
	return t.UTC().Format(TimeLayout)
}

// ParseTime zwraca typ time.Time sparsowany z dobrze sformatowanego ciągu znaków podanego jako argument (RFC3339).
func ParseTime(s string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, s)
}

// NameTime formatuje czas do nazwy pliku (UTC, minuty).
func NameTime(t time.Time) string {
	return t.UTC().Format(NameTimeLayout)
}

// FormatID zamienia decymalne ID na ciąg znaków w formacie HEX 0xFF.
func FormatID(id uint32) string {
	return fmt.Sprintf("0x%X", id)
}

// ParseID parsuje ID z ciągu znaków.
func ParseID(s string) (uint32, error) {
	id, err := strconv.ParseUint(s, 0, 32)
	return uint32(id), err
}

// SyncDir utrwala wpisy katalogu (utworzenie, zmiana nazwy, usuniecie pliku), bez tego
// po utracie zasilania plik moze zniknac albo wrocic pod stara nazwa.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

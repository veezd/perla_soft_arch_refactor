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

const (
	// RFC 3339, UTC, zawsze 6 cyfr po przecinku (mikrosekundy), np. 2026-11-02T08:15:00.123456Z.
	TimeLayout = "2006-01-02T15:04:05.000000Z07:00"

	// Czas w nazwach plikow, z dokladnoscia do minuty, np. 20261102-0800.
	NameTimeLayout = "20060102-1504"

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
	// Surowe ramki: timestamp,id,data (id hex np. 0x18FF50E5, data hex np. 0102A0FF).
	Raw = Kind{Name: "raw", Header: []string{"timestamp", "id", "data"}}

	// Zdekodowane sygnaly, jeden wiersz na sygnal ramki (wszystkie sygnaly ramki maja jej timestamp).
	Signals = Kind{Name: "signals", Header: []string{"timestamp", "frame_id", "frame_name", "signal_name", "value", "unit", "label"}}

	Kinds = []Kind{Raw, Signals}
)

// Dir zwraca katalog plikow danego rodzaju w katalogu root.
func (k Kind) Dir(root string) string {
	return filepath.Join(root, k.Name)
}

func FormatTime(t time.Time) string {
	return t.UTC().Format(TimeLayout)
}

func ParseTime(s string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, s)
}

// NameTime formatuje czas do nazwy pliku (UTC, minuty).
func NameTime(t time.Time) string {
	return t.UTC().Format(NameTimeLayout)
}

func FormatID(id uint32) string {
	return fmt.Sprintf("0x%X", id)
}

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

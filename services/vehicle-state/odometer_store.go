package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/atomicfile"
)

// Plik przebiegu: <state-dir>/odometer.json, {"format":1,"total_km":<float>,"written_unix_ns":<int>}.
// Zapis idzie przez perlakit/atomicfile (tmp + fsync + rename + fsync katalogu), wiec po
// utracie zasilania plik ma stara albo nowa tresc, nigdy polowiczna. To jest wejscie-wyjscie
// odometru: lezy w pakiecie main, a nie w core/odometer (rdzen jest czysty, G8).

const (
	odometerFileName   = "odometer.json"
	odometerFormat     = 1
	odometerFilePerm   = 0o644
	odometerMaxFileLen = 4096 // plik jest maly; wiekszy to na pewno nie nasz plik
)

// Powody stanu FAILED (stale teksty: kazda zmiana wymusza natychmiastowa wysylke do health-monitor).
const (
	reasonNoOdometerState = "no odometer state, import required"
	reasonOdometerCorrupt = "odometer state corrupted"
	reasonOdometerUnread  = "odometer state unreadable"
	reasonPersistFailed   = "persist failed"
)

// stateStatus to wynik wczytania pliku przebiegu.
type stateStatus int

const (
	stateValid      stateStatus = iota // plik poprawny, km i written sa wazne
	stateMissing                       // pliku nie ma
	stateCorrupt                       // plik jest, ale nie jest poprawnym stanem (detail mowi czemu)
	stateUnreadable                    // plik nie dal sie odczytac (np. uprawnienia, blad I/O)
)

// loadedState to wynik readState.
type loadedState struct {
	status  stateStatus
	km      float64 // tylko przy stateValid
	written int64   // written_unix_ns, tylko przy stateValid
	detail  string  // dla stateCorrupt/stateUnreadable: co jest nie tak
	raw     []byte  // surowa tresc pliku (do trybu --odometer-show), gdy da sie ja odczytac
	err     error   // dla stateUnreadable
}

// failedReason zwraca stale tekst powodu FAILED dla stanu, ktory nie jest poprawny.
func (l loadedState) failedReason() string {
	switch l.status {
	case stateMissing:
		return reasonNoOdometerState
	case stateCorrupt:
		return reasonOdometerCorrupt
	case stateUnreadable:
		return reasonOdometerUnread
	}
	return ""
}

// odometerFileJSON to tresc pliku. Pole total_km jest wskaznikiem, zeby brak pola nie
// zamienial sie po cichu w 0 km.
type odometerFileJSON struct {
	Format        int      `json:"format"`
	TotalKm       *float64 `json:"total_km"`
	WrittenUnixNs int64    `json:"written_unix_ns"`
}

// inRange: 0 <= km < maxKm (NaN nie przechodzi).
func inRange(km, maxKm float64) bool { return km >= 0 && km < maxKm }

// odometerPath zwraca sciezke pliku przebiegu w katalogu stanu.
func odometerPath(stateDir string) string { return filepath.Join(stateDir, odometerFileName) }

// readState wczytuje i waliduje plik: poprawny JSON, format == 1, total_km obecne i
// 0 <= total_km < maxKm. Nie zmienia niczego na dysku.
func readState(path string, maxKm float64) loadedState {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return loadedState{status: stateMissing}
	}
	if err != nil {
		return loadedState{status: stateUnreadable, detail: err.Error(), err: err}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, odometerMaxFileLen+1))
	if err != nil {
		return loadedState{status: stateUnreadable, detail: err.Error(), err: err}
	}
	l := loadedState{status: stateCorrupt, raw: raw}
	if len(raw) > odometerMaxFileLen {
		l.detail = "file too large"
		return l
	}
	var j odometerFileJSON
	if err := json.Unmarshal(raw, &j); err != nil {
		l.detail = "invalid JSON: " + err.Error()
		return l
	}
	switch {
	case j.Format != odometerFormat:
		l.detail = fmt.Sprintf("unsupported format %d", j.Format)
	case j.TotalKm == nil:
		l.detail = "total_km missing"
	case !inRange(*j.TotalKm, maxKm):
		l.detail = fmt.Sprintf("total_km %v outside 0..%v", *j.TotalKm, maxKm)
	default:
		l.status, l.km, l.written = stateValid, *j.TotalKm, j.WrittenUnixNs
	}
	return l
}

// writeState zapisuje przebieg atomowo. Wolajacy odpowiada za to, ze km jest poprawne
// (0 <= km < max): writeState odrzuca tylko to, czego nie da sie zapisac w JSON.
func writeState(path string, km float64, now time.Time) error {
	if math.IsNaN(km) || math.IsInf(km, 0) {
		return fmt.Errorf("refusing to write odometer %v", km)
	}
	data, err := json.Marshal(odometerFileJSON{Format: odometerFormat, TotalKm: &km, WrittenUnixNs: now.UnixNano()})
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), odometerFilePerm)
}

// quarantine zmienia nazwe uszkodzonego pliku na <path>.corrupt-<unix> (przy kolizji nazwy
// dopisuje -2, -3, ...), zeby nigdy go po cichu nie nadpisac. Zwraca nowa sciezke.
func quarantine(path string, now time.Time) (string, error) {
	base := fmt.Sprintf("%s.corrupt-%d", path, now.Unix())
	dst := base
	for i := 2; ; i++ {
		if _, err := os.Lstat(dst); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return "", err
		}
		dst = base + "-" + strconv.Itoa(i)
	}
	if err := os.Rename(path, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// parseLegacyMileage czyta liczbe z mileage.txt starego rpi_utilities (np. "12345.6789\n"):
// jedna liczba, 0 <= km < maxKm. Pusty plik, smieci, NaN/Inf i wartosc spoza zakresu to blad.
func parseLegacyMileage(content string, maxKm float64) (float64, error) {
	s := strings.TrimSpace(content)
	if s == "" {
		return 0, errors.New("legacy mileage file is empty")
	}
	km, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("legacy mileage %q is not a number", truncate(s, 40))
	}
	if !inRange(km, maxKm) {
		return 0, fmt.Errorf("legacy mileage %v km is outside 0..%v", km, maxKm)
	}
	return km, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

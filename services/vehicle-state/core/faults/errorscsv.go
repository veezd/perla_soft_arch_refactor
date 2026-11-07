package faults

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// nameKey to klucz tabeli nazw: nazwa ramki albo wezla (bez sufiksu) i kod usterki.
type nameKey struct {
	frame string
	code  uint32
}

// Names to tabela nazw usterek z errors.csv: (nazwa ramki albo wezla, kod) -> nazwa. Nil to
// pusta tabela (plik jest opcjonalny). Po zbudowaniu rdzen tylko ja czyta.
type Names map[nameKey]string

// Add dodaje wpis; wymaga niepustej mapy (Names{}).
func (n Names) Add(frame string, code uint32, name string) {
	n[nameKey{frame, code}] = name
}

// lookup szuka najpierw po pelnej nazwie ramki, potem po wezle.
func (n Names) lookup(frame, node string, code uint32) (string, bool) {
	if name, ok := n[nameKey{frame, code}]; ok {
		return name, true
	}
	name, ok := n[nameKey{node, code}]
	return name, ok
}

// ParseErrorsCSV czyta errors.csv o naglowku frame_name,code,name (kod dziesietnie albo 0x...,
// pierwsza kolumna to nazwa ramki, np. MPPT_NODE, albo wezla, np. EngineLeft_STATIC; nazwa
// w cudzyslowie moze zawierac przecinki). Czysta funkcja na io.Reader: otwarcie pliku robi
// powloka. Pusty plik daje pusta tabele. Zly naglowek to blad (ksztalt pliku jest inny niz
// oczekiwany, wiec nie zgadujemy); zly wiersz jest pomijany i liczony w skipped. Przy
// powtorzonym kluczu wygrywa pozniejszy wiersz.
func ParseErrorsCSV(r io.Reader) (names Names, skipped int, err error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1 // wiersze o zlej liczbie kolumn pomijamy sami
	cr.TrimLeadingSpace = true
	names = Names{}
	header := true
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return names, skipped, nil
		}
		if err != nil {
			var pe *csv.ParseError
			if header || !errors.As(err, &pe) {
				return nil, 0, fmt.Errorf("errors.csv: %w", err)
			}
			skipped++
			continue
		}
		if header {
			header = false
			if len(rec) > 0 {
				rec[0] = strings.TrimPrefix(rec[0], "\ufeff")
			}
			if !isHeader(rec) {
				return nil, 0, fmt.Errorf("errors.csv: header must be frame_name,code,name, got %q", strings.Join(rec, ","))
			}
			continue
		}
		if len(rec) < 3 {
			skipped++
			continue
		}
		frame, name := strings.TrimSpace(rec[0]), strings.TrimSpace(rec[2])
		code, ok := parseCode(strings.TrimSpace(rec[1]))
		if frame == "" || name == "" || !ok {
			skipped++
			continue
		}
		names.Add(frame, code, name)
	}
}

func isHeader(rec []string) bool {
	if len(rec) < 3 {
		return false
	}
	for i, want := range []string{"frame_name", "code", "name"} {
		if !strings.EqualFold(strings.TrimSpace(rec[i]), want) {
			return false
		}
	}
	return true
}

// parseCode czyta kod dziesietnie albo szesnastkowo z prefiksem 0x. Bez prefiksu zawsze
// dziesietnie (010 to 10, nie osemkowe).
func parseCode(s string) (uint32, bool) {
	base := 10
	if len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X") {
		s, base = s[2:], 16
	}
	v, err := strconv.ParseUint(s, base, 32)
	return uint32(v), err == nil
}

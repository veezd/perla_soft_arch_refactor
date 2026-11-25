// Package candb udostepnia wszystkim serwisom opis DBC (nazwy ramek i sygnalow, ID, tabele VAL_)
// wygenerowany przez cantool do podpakietu gen/ (scripts/generate.sh). Nazwy ramek z flag
// serwisow zamieniane sa tu na ID przy starcie; nieznana nazwa to blad startu.
package candb

import (
	"slices"
	"strings"
	"sync"

	"go.einride.tech/can/pkg/descriptor"

	candbgen "github.com/Eko-Energia/Perla-main/services/internal/candb/gen"
)

/*
Pomysl na poprawe: dodac opcje tworzenia databaseow sygnalow z tylko interesujacych dany program sygnalow (mniejszy obiekt bedzie).
*/

var (
	/*
		sync.OnceValue służy do leniwej inicjalizacji database, struktury która min. zawiera slice'y wskaźników na
		"messages" i  "nodes" wygenerowanych z pliku dbc.
	*/
	database = sync.OnceValue(func() *descriptor.Database {
		return candbgen.Messages().Database()
	})
	/*
		byName to mapa, w której kluczami są nazwy wiadomości jako string a wartości deskryptory tejże wiadomości.
		Deskryptory to struktury które zawierają wszystkie dane o konkretnej wiadomości które można wywnioskować z dbc.
	*/
	byName = sync.OnceValue(func() map[string]*descriptor.Message {
		db := database()
		idx := make(map[string]*descriptor.Message, len(db.Messages))
		for _, m := range db.Messages {
			idx[m.Name] = m
		}
		return idx
	})
)

// Database zwraca opis calego DBC. Wspólny dla jednego procesu (serwisu), nie można modyfikować.
func Database() *descriptor.Database { return database() }

// MessageByName zwraca deskryptor ramki pasującej do argumentu. Gdy nie ma ramki o danej nazwie w database ok = false.
func MessageByName(name string) (*descriptor.Message, bool) {
	m, ok := byName()[name]
	return m, ok
}

// IDByName zwraca ID ramki o nazwie z DBC. Gdy nie ma ramki o ID w database ok = false.
func IDByName(name string) (uint32, bool) {
	m, ok := MessageByName(name)
	if !ok {
		return 0, false
	}
	return m.ID, true
}

// HasSignal mowi, czy ramka message ma sygnal signal.
func HasSignal(message, signal string) bool {
	return findSignal(message, signal) != nil
}

// IDsWithSuffix zwraca posortowane ID ramek, ktorych nazwa konczy sie ktoryms z sufiksow
// (np. "_NODE", "_EMCY"). Bez sufiksow zwraca nil.
func IDsWithSuffix(suffixes ...string) []uint32 {
	var ids []uint32
	for _, m := range database().Messages {
		for _, s := range suffixes {
			if strings.HasSuffix(m.Name, s) {
				ids = append(ids, m.ID)
				break
			}
		}
	}
	slices.Sort(ids)
	return ids
}

// ValueTable zwraca wpisy VAL_ sygnalu (wartosc -> opis) albo nil, gdy sygnalu lub tabeli nie ma.
// Używane gdy sygnał ma enumeracyjne wartości.
func ValueTable(message, signal string) map[int64]string {
	s := findSignal(message, signal)
	if s == nil || len(s.ValueDescriptions) == 0 {
		return nil
	}
	table := make(map[int64]string, len(s.ValueDescriptions))
	for _, vd := range s.ValueDescriptions {
		table[vd.Value] = vd.Description
	}
	return table
}

// findSignal sprawdza czy wiadomość ma podany sygnał
func findSignal(message, signal string) *descriptor.Signal {
	m, ok := MessageByName(message)
	if !ok {
		return nil
	}
	for _, s := range m.Signals {
		if s.Name == signal {
			return s
		}
	}
	return nil
}

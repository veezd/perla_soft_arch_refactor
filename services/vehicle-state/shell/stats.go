package shell

import (
	"log/slog"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// statsInterval to okres odczytu Stats() rdzeni (wspolny z okresem raportu statusu).
const statsInterval = time.Second

// statsSource to rdzen z rola StatsSource.
type statsSource struct {
	name string
	src  core.StatsSource
}

// statEntry to licznik statusu razem z ostatnia widziana wartoscia ze Stats() rdzenia.
type statEntry struct {
	ctr    *status.Counter
	last   uint64
	warned bool // spadek wartosci zalogowany (raz na licznik)
}

// statsPublisher przenosi liczniki rdzeni (core.StatsSource) do perlakit/status jako
// <core.Name()>_<klucz>. status.Counter ma tylko Add, wiec trzymamy ostatnia wartosc
// kazdego licznika i dodajemy przyrost. Uzywany wylacznie z goroutyny petli (rdzenie nie sa
// bezpieczne dla wielu goroutyn), wiec bez blokad.
type statsPublisher struct {
	sources []statsSource
	entries map[string]*statEntry
	counter func(name string) *status.Counter
	every   int64 // ns
	next    int64 // Mono() nastepnego odczytu
}

// newStatsPublisher zbiera rdzenie ze StatsSource i od razu publikuje ich liczniki (start).
// Pierwszy kolejny odczyt nastapi po statsInterval od now.
func newStatsPublisher(cores []core.Core, rep Reporter, now int64) *statsPublisher {
	p := &statsPublisher{
		entries: make(map[string]*statEntry),
		counter: rep.Counter,
		every:   int64(statsInterval),
		next:    now + int64(statsInterval),
	}
	for _, c := range cores {
		if s, ok := c.(core.StatsSource); ok {
			p.sources = append(p.sources, statsSource{name: c.Name(), src: s})
		}
	}
	p.sync()
	return p
}

// tick odczytuje liczniki, gdy minal statsInterval od poprzedniego odczytu.
func (p *statsPublisher) tick(now int64) {
	if len(p.sources) == 0 || now < p.next {
		return
	}
	p.next = now + p.every
	p.sync()
}

// sync czyta Stats() kazdego rdzenia i dolicza przyrosty do licznikow statusu. Spadek wartosci
// (rdzen zresetowal licznik) nie cofa licznika statusu: logujemy raz i synchronizujemy
// ostatnia wartosc, zeby kolejne przyrosty liczyly sie od nowej bazy.
func (p *statsPublisher) sync() {
	for _, s := range p.sources {
		for key, v := range s.src.Stats() {
			name := s.name + "_" + key
			e, ok := p.entries[name]
			if !ok {
				e = &statEntry{ctr: p.counter(name)}
				p.entries[name] = e
			}
			switch {
			case v > e.last:
				e.ctr.Add(v - e.last)
			case v < e.last && !e.warned:
				e.warned = true
				slog.Warn("core counter decreased, resyncing", "counter", name, "was", e.last, "now", v)
			}
			e.last = v
		}
	}
}

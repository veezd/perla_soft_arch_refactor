// Package clock daje wstrzykiwalny zegar: czas scienny (dla ludzi i logow) oraz
// monotoniczny (dla odstepow, swiezosci i calkowania).
package clock

import (
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Clock to zrodlo czasu uslugi. Mono() to CLOCK_MONOTONIC w ns, wspolny dla wszystkich
// procesow od startu systemu, wiec porownywalny z received_mono_ns z can-bridge.
// Mono() > 0 zawsze, bo 0 oznacza "brak danych" (patrz freshness).
type Clock interface {
	Now() time.Time
	Mono() int64
}

type realClock struct{}

// Real zwraca zegar systemowy.
func Real() Clock { return realClock{} }

func (realClock) Now() time.Time { return time.Now() }

func (realClock) Mono() int64 {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		// CLOCK_MONOTONIC istnieje na kazdym Linuksie, ale nie zwracamy 0 ("brak danych").
		return 1
	}
	return ts.Nano()
}

// Manual to zegar sterowany z testow. Zerowa wartosc jest gotowa do uzycia
// (czas scienny zero, Mono 0 do pierwszego Set/Advance).
type Manual struct {
	mu   sync.Mutex
	wall time.Time
	mono int64
}

// Set ustawia oba odczyty.
func (m *Manual) Set(wall time.Time, mono int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.wall, m.mono = wall, mono
}

// Advance przesuwa oba odczyty o d.
func (m *Manual) Advance(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.wall = m.wall.Add(d)
	m.mono += int64(d)
}

func (m *Manual) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.wall
}

func (m *Manual) Mono() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mono
}

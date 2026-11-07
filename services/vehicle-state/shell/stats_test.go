package shell

import (
	"bytes"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// statsCore to rdzen-atrapa ze StatsSource; test zmienia stats miedzy tickami.
type statsCore struct {
	name  string
	stats map[string]uint64
}

func (c *statsCore) Name() string             { return c.name }
func (c *statsCore) Stats() map[string]uint64 { return maps.Clone(c.stats) }
func (c *statsCore) set(kv map[string]uint64) { c.stats = kv }

// namesReporter zapisuje nazwy licznikow, o ktore poproszono Reportera.
type namesReporter struct {
	*recReporter
	names []string
}

func (r *namesReporter) Counter(name string) *status.Counter {
	r.names = append(r.names, name)
	return r.recReporter.Counter(name)
}

// tickAfter przesuwa zegar o d i podaje petli tick.
func (l *testLoop) tickAfter(d time.Duration) {
	l.clk.Advance(d)
	l.onTick()
}

func (l *testLoop) counter(name string) uint64 { return l.rep.Counter(name).Load() }

// Liczniki sa publikowane od razu przy starcie (rdzen mogl cos policzyc przed petla) pod
// nazwa <Name()>_<klucz>.
func TestStatsPublishedAtStartup(t *testing.T) {
	c := &statsCore{name: "speed", stats: map[string]uint64{"bad_frames": 3, "published": 0}}
	l := newTestLoop(t, c)
	if got := l.counter("speed_bad_frames"); got != 3 {
		t.Errorf("speed_bad_frames = %d, want 3", got)
	}
	if got := l.counter("speed_published"); got != 0 {
		t.Errorf("speed_published = %d, want 0", got)
	}
}

// Wartosc ze Stats() trafia do statusu po ticku, ale najwyzej raz na sekunde.
func TestStatsPublishedOncePerSecond(t *testing.T) {
	c := &statsCore{name: "battery", stats: map[string]uint64{"bad_soc": 0}}
	l := newTestLoop(t, c)

	c.set(map[string]uint64{"bad_soc": 4})
	l.tickAfter(25 * time.Millisecond)
	l.tickAfter(900 * time.Millisecond) // 925 ms od startu
	if got := l.counter("battery_bad_soc"); got != 0 {
		t.Errorf("battery_bad_soc = %d before 1 s, want 0", got)
	}
	l.tickAfter(75 * time.Millisecond) // 1 s
	if got := l.counter("battery_bad_soc"); got != 4 {
		t.Errorf("battery_bad_soc = %d after 1 s, want 4", got)
	}

	// kolejny odczyt dopiero sekunde po poprzednim
	c.set(map[string]uint64{"bad_soc": 6})
	l.tickAfter(500 * time.Millisecond)
	if got := l.counter("battery_bad_soc"); got != 4 {
		t.Errorf("battery_bad_soc = %d 0.5 s after the last read, want 4", got)
	}
	l.tickAfter(500 * time.Millisecond)
	if got := l.counter("battery_bad_soc"); got != 6 {
		t.Errorf("battery_bad_soc = %d, want 6", got)
	}
}

// Do licznika statusu trafiaja przyrosty: powtorny odczyt tej samej wartosci niczego nie
// dodaje, a rdzenie sa rozdzielone prefiksem nazwy.
func TestStatsDeltaAccounting(t *testing.T) {
	a := &statsCore{name: "speed", stats: map[string]uint64{"frames_left": 2, "bad_frames": 0}}
	b := &statsCore{name: "faults", stats: map[string]uint64{"raised": 1}}
	l := newTestLoop(t, a, b)

	for _, step := range []struct {
		a, b map[string]uint64
		want map[string]uint64
	}{
		{map[string]uint64{"frames_left": 2, "bad_frames": 0}, map[string]uint64{"raised": 1},
			map[string]uint64{"speed_frames_left": 2, "speed_bad_frames": 0, "faults_raised": 1}},
		{map[string]uint64{"frames_left": 5, "bad_frames": 1}, map[string]uint64{"raised": 1},
			map[string]uint64{"speed_frames_left": 5, "speed_bad_frames": 1, "faults_raised": 1}},
		{map[string]uint64{"frames_left": 9, "bad_frames": 1}, map[string]uint64{"raised": 3},
			map[string]uint64{"speed_frames_left": 9, "speed_bad_frames": 1, "faults_raised": 3}},
	} {
		a.set(step.a)
		b.set(step.b)
		l.tickAfter(time.Second)
		for name, want := range step.want {
			if got := l.counter(name); got != want {
				t.Errorf("%s = %d, want %d", name, got, want)
			}
		}
	}
}

// Klucz, ktory pojawia sie dopiero po starcie, tez dostaje licznik (przyrost liczony od 0).
func TestStatsNewKeyAppearsLater(t *testing.T) {
	c := &statsCore{name: "faults", stats: map[string]uint64{"raised": 1}}
	l := newTestLoop(t, c)

	c.set(map[string]uint64{"raised": 1, "evicted": 2})
	l.tickAfter(time.Second)
	if got := l.counter("faults_evicted"); got != 2 {
		t.Errorf("faults_evicted = %d, want 2", got)
	}
	c.set(map[string]uint64{"raised": 1, "evicted": 3})
	l.tickAfter(time.Second)
	if got := l.counter("faults_evicted"); got != 3 {
		t.Errorf("faults_evicted = %d, want 3", got)
	}
}

// Spadek wartosci nie cofa licznika (nigdy nie ujemny przyrost), loguje jedno ostrzezenie na
// licznik i synchronizuje ostatnia wartosc: dalsze przyrosty liczy od nowej bazy.
func TestStatsDecreaseResyncs(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	c := &statsCore{name: "speed", stats: map[string]uint64{"bad_frames": 5}}
	l := newTestLoop(t, c)
	if got := l.counter("speed_bad_frames"); got != 5 {
		t.Fatalf("speed_bad_frames = %d at start, want 5", got)
	}

	c.set(map[string]uint64{"bad_frames": 2}) // rdzen "zresetowal" licznik
	l.tickAfter(time.Second)
	if got := l.counter("speed_bad_frames"); got != 5 {
		t.Errorf("speed_bad_frames = %d after a decrease, want 5 (unchanged)", got)
	}
	c.set(map[string]uint64{"bad_frames": 4}) // +2 od nowej bazy
	l.tickAfter(time.Second)
	if got := l.counter("speed_bad_frames"); got != 7 {
		t.Errorf("speed_bad_frames = %d after resync, want 7", got)
	}
	c.set(map[string]uint64{"bad_frames": 1}) // drugi spadek tego samego licznika
	l.tickAfter(time.Second)

	if n := strings.Count(logs.String(), "core counter decreased"); n != 1 {
		t.Errorf("decrease warnings = %d, want 1 (once per counter); log:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "speed_bad_frames") {
		t.Errorf("warning does not name the counter:\n%s", logs.String())
	}
}

// Rdzenie bez StatsSource sa pomijane: powloka nie prosi dla nich o zadne liczniki.
func TestStatsIgnoresCoresWithoutStatsSource(t *testing.T) {
	var _ core.StatsSource = (*statsCore)(nil)
	plain := &frameCore{name: "plain", frames: []string{leftMotorFrame}}
	ticker := &tickCore{name: "ticker", onTick: func(int64) []core.Output { return nil }}
	withStats := &statsCore{name: "speed", stats: map[string]uint64{"bad_frames": 1}}

	rep := &namesReporter{recReporter: newRecReporter()}
	p := newStatsPublisher([]core.Core{plain, ticker, withStats}, rep, testMono)
	p.tick(testMono + int64(2*time.Second))

	if want := []string{"speed_bad_frames"}; !slices.Equal(rep.names, want) {
		t.Errorf("counters requested = %v, want %v", rep.names, want)
	}

	// bez zadnego StatsSource tick niczego nie robi
	rep2 := &namesReporter{recReporter: newRecReporter()}
	p2 := newStatsPublisher([]core.Core{plain, ticker}, rep2, testMono)
	p2.tick(testMono + int64(5*time.Second))
	if len(rep2.names) != 0 {
		t.Errorf("counters requested for cores without StatsSource: %v", rep2.names)
	}
}

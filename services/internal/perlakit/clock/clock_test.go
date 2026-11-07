package clock

import (
	"testing"
	"time"
)

func TestManualSetAndAdvance(t *testing.T) {
	var m Manual
	wall := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	m.Set(wall, 1_000)
	if !m.Now().Equal(wall) || m.Mono() != 1_000 {
		t.Fatalf("po Set: now=%v mono=%d", m.Now(), m.Mono())
	}
	m.Advance(250 * time.Millisecond)
	if !m.Now().Equal(wall.Add(250*time.Millisecond)) || m.Mono() != 1_000+250_000_000 {
		t.Fatalf("po Advance: now=%v mono=%d", m.Now(), m.Mono())
	}
}

func TestRealMonoIsMonotonicAndPositive(t *testing.T) {
	c := Real()
	a := c.Mono()
	time.Sleep(2 * time.Millisecond)
	b := c.Mono()
	if a <= 0 || b-a < int64(time.Millisecond) {
		t.Fatalf("mono a=%d b=%d", a, b)
	}
	if d := time.Since(c.Now()); d < 0 || d > time.Second {
		t.Fatalf("Now() odbiega od zegara scianowego o %v", d)
	}
}

package sdnotify

import "testing"

func TestProgressAliveOnlyWhenBeatSinceLastQuestion(t *testing.T) {
	var p Progress
	if p.Alive() {
		t.Fatal("Alive() before any Beat = true, want false")
	}
	p.Beat()
	if !p.Alive() {
		t.Fatal("Alive() after Beat = false, want true")
	}
	if p.Alive() {
		t.Fatal("second Alive() without a new Beat = true, want false (loop stalled)")
	}
	p.Beat()
	p.Beat()
	if !p.Alive() {
		t.Fatal("Alive() after more Beats = false, want true")
	}
}

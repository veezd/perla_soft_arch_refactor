package shell

import (
	"slices"
	"testing"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// Kolejka ramek jest ograniczona i gubi najstarsza, liczac to w dropped_frames (G9).
func TestDropQueueDropsOldestAndCounts(t *testing.T) {
	rep := status.New("test", "test", status.Options{})
	dropped := rep.Counter("dropped_frames")
	q := newDropQueue[int](3, dropped)

	for i := 1; i <= 5; i++ {
		q.push(i)
	}

	var got []int
	for len(q.ch) > 0 {
		got = append(got, <-q.ch)
	}
	if !slices.Equal(got, []int{3, 4, 5}) {
		t.Errorf("queue holds %v, want the newest [3 4 5]", got)
	}
	if dropped.Load() != 2 {
		t.Errorf("dropped_frames = %d, want 2", dropped.Load())
	}
}

func TestDropQueueWithoutCounter(t *testing.T) {
	q := newDropQueue[int](1, nil)
	q.push(1)
	q.push(2) // nie moze sie zawiesic ani spanikowac bez licznika
	if got := <-q.ch; got != 2 {
		t.Errorf("got %d, want 2", got)
	}
}

// Rdzen bez FrameCore nie wnosi ID, powtorzone nazwy daja jedno ID, wynik jest posortowany.
func TestResolveInputsSortedUnique(t *testing.T) {
	a := &frameCore{name: "a", frames: []string{"EngineRight_STATIC_TPDO1", leftMotorFrame}}
	b := &frameCore{name: "b", frames: []string{leftMotorFrame}}
	in, err := resolveInputs([]core.Core{a, b, &tickCore{name: "t"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.IsSorted(in.ids) || len(in.ids) != 2 || !slices.Contains(in.ids, 422) {
		t.Errorf("ids = %v", in.ids)
	}
	if in.perCore[2] != nil {
		t.Errorf("tick-only core got frame IDs %v", in.perCore[2])
	}
}

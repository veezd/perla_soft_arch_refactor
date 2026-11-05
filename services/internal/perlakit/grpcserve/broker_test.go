package grpcserve

import (
	"sync"
	"testing"
	"time"
)

// recv czeka na jedna wartosc albo konczy test po timeout.
func recv[V any](t *testing.T, ch <-chan V) V {
	t.Helper()
	select {
	case v, ok := <-ch:
		if !ok {
			t.Fatal("channel closed")
		}
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for value")
		panic("unreachable")
	}
}

// expectNone sprawdza, ze przez krotka chwile nic nie przychodzi.
func expectNone[V any](t *testing.T, ch <-chan V) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("unexpected value %v", v)
	case <-time.After(50 * time.Millisecond):
	}
}

// drain czyta, az przez 100 ms nic nie przyjdzie, i zwraca wszystko co odebral.
func drain[V any](ch <-chan V) []V {
	var got []V
	for {
		select {
		case v, ok := <-ch:
			if !ok {
				return got
			}
			got = append(got, v)
		case <-time.After(100 * time.Millisecond):
			return got
		}
	}
}

func TestSubscribeWithKeysGetsOnlyThoseKeys(t *testing.T) {
	b := NewBroker[string, int](BrokerOptions[string]{})
	b.Publish("A", 1)
	b.Publish("B", 2)

	ch, cancel := b.Subscribe([]string{"A"})
	defer cancel()

	if got := recv(t, ch); got != 1 {
		t.Errorf("got %d, want 1", got)
	}
	expectNone(t, ch)

	b.Publish("B", 3) // nie subskrybowany
	b.Publish("A", 4)
	if got := recv(t, ch); got != 4 {
		t.Errorf("live got %d, want 4", got)
	}
	expectNone(t, ch)
}

func TestSubscribeAllGetsCachedThenLive(t *testing.T) {
	b := NewBroker[string, int](BrokerOptions[string]{})
	b.Publish("A", 1)
	b.Publish("B", 2)

	ch, cancel := b.Subscribe(nil)
	defer cancel()

	got := map[int]bool{recv(t, ch): true, recv(t, ch): true}
	if !got[1] || !got[2] {
		t.Errorf("snapshot = %v, want values 1 and 2", got)
	}
	b.Publish("C", 3)
	if v := recv(t, ch); v != 3 {
		t.Errorf("live got %d, want 3", v)
	}
}

func TestSubscribeEmptySliceMeansAll(t *testing.T) {
	b := NewBroker[string, int](BrokerOptions[string]{})
	b.Publish("A", 1)
	ch, cancel := b.Subscribe([]string{})
	defer cancel()
	if got := recv(t, ch); got != 1 {
		t.Errorf("got %d, want 1", got)
	}
}

func TestCachedKeyCoalescesForSlowSubscriber(t *testing.T) {
	b := NewBroker[string, int](BrokerOptions[string]{Buffer: 2})
	ch, cancel := b.Subscribe([]string{"A"})
	defer cancel()

	done := make(chan struct{})
	go func() {
		for i := 1; i <= 10; i++ {
			b.Publish("A", i)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on a slow subscriber")
	}

	got := drain(ch)
	if len(got) == 0 || got[len(got)-1] != 10 {
		t.Fatalf("received %v, want last value 10", got)
	}
	for i := 1; i < len(got); i++ {
		if got[i] <= got[i-1] {
			t.Errorf("values out of order: %v", got)
		}
	}
	if len(got) >= 10 {
		t.Errorf("received %d values, expected coalescing to drop some: %v", len(got), got)
	}
	if b.Dropped() != 0 {
		t.Errorf("Dropped() = %d, coalesced cached values are not drops", b.Dropped())
	}
}

func TestCoalescingKeepsLatestOfEveryKey(t *testing.T) {
	type kv struct {
		key string
		n   int
	}
	b := NewBroker[string, kv](BrokerOptions[string]{Buffer: 1})
	ch, cancel := b.Subscribe(nil)
	defer cancel()

	for i := 1; i <= 20; i++ {
		b.Publish("A", kv{"A", i})
		b.Publish("B", kv{"B", i})
		b.Publish("C", kv{"C", i})
	}
	last := map[string]int{}
	for _, v := range drain(ch) {
		if v.n <= last[v.key] {
			t.Errorf("key %s went backwards: %d after %d", v.key, v.n, last[v.key])
		}
		last[v.key] = v.n
	}
	for _, k := range []string{"A", "B", "C"} {
		if last[k] != 20 {
			t.Errorf("last value of %s = %d, want 20 (full %v)", k, last[k], last)
		}
	}
}

func TestEventsAreDroppedAndCountedWhenBufferFull(t *testing.T) {
	b := NewBroker[string, int](BrokerOptions[string]{
		Buffer: 1,
		Cached: func(k string) bool { return k != "E" },
	})
	ch, cancel := b.Subscribe([]string{"E"})
	defer cancel()

	b.Publish("E", 1)
	b.Publish("E", 2)
	b.Publish("E", 3)

	if got := recv(t, ch); got != 1 {
		t.Errorf("got %d, want the first event 1", got)
	}
	expectNone(t, ch)
	if got := b.Dropped(); got != 2 {
		t.Errorf("Dropped() = %d, want 2", got)
	}
}

func TestEventsAreNotCached(t *testing.T) {
	b := NewBroker[string, int](BrokerOptions[string]{Cached: func(k string) bool { return k != "E" }})
	b.Publish("E", 1)
	b.Publish("A", 2)
	ch, cancel := b.Subscribe(nil)
	defer cancel()
	if got := recv(t, ch); got != 2 {
		t.Errorf("got %d, want cached 2", got)
	}
	expectNone(t, ch)
}

// Wartosc z cache nigdy nie moze przyjsc po nowszej wartosci live tego samego klucza.
func TestCachedValueNeverArrivesAfterNewerLive(t *testing.T) {
	b := NewBroker[string, int](BrokerOptions[string]{Buffer: 4})
	stop := make(chan struct{})
	var pub sync.WaitGroup
	pub.Add(1)
	go func() {
		defer pub.Done()
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
				b.Publish("A", i)
			}
		}
	}()

	var subs sync.WaitGroup
	for range 8 {
		subs.Add(1)
		go func() {
			defer subs.Done()
			for range 50 {
				ch, cancel := b.Subscribe([]string{"A"})
				prev := 0
				deadline := time.After(2 * time.Millisecond)
			read:
				for {
					select {
					case v := <-ch:
						if v <= prev {
							t.Errorf("value %d arrived after %d", v, prev)
							cancel()
							return
						}
						prev = v
					case <-deadline:
						break read
					}
				}
				cancel()
			}
		}()
	}
	subs.Wait()
	close(stop)
	pub.Wait()
}

func TestCancelClosesChannelAndPublishKeepsWorking(t *testing.T) {
	b := NewBroker[string, int](BrokerOptions[string]{Buffer: 1})
	ch, cancel := b.Subscribe(nil)
	for i := range 5 { // wymusza backlog i pump
		b.Publish("A", i)
	}
	cancel()
	cancel() // idempotentne

	closed := false
	for range 10 {
		select {
		case _, ok := <-ch:
			if !ok {
				closed = true
			}
		case <-time.After(time.Second):
			t.Fatal("channel not closed after cancel")
		}
		if closed {
			break
		}
	}
	if !closed {
		t.Fatal("channel not closed after cancel")
	}
	b.Publish("A", 99) // bez paniki i bez blokady
}

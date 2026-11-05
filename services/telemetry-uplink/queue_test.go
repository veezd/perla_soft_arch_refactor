package main

import "testing"

func TestQueueIsFIFO(t *testing.T) {
	q := newBatchQueue(3)
	q.push([]byte("a"), 1)
	q.push([]byte("b"), 1)

	for _, want := range []string{"a", "b"} {
		b, ok := q.peek()
		if !ok || string(b.payload) != want {
			t.Fatalf("peek = %q, %v; want %q", b.payload, ok, want)
		}
		q.remove(b.seq)
	}
	if _, ok := q.peek(); ok {
		t.Fatal("queue should be empty")
	}
}

func TestFullQueueDropsOldest(t *testing.T) {
	q := newBatchQueue(2)
	if d := q.push([]byte("a"), 1); d != 0 {
		t.Fatalf("dropped = %d, want 0", d)
	}
	q.push([]byte("b"), 1)
	if d := q.push([]byte("c"), 1); d != 1 {
		t.Fatalf("dropped = %d, want 1", d)
	}
	if d := q.push([]byte("d"), 1); d != 2 {
		t.Fatalf("dropped = %d, want 2", d)
	}
	if q.len() != 2 {
		t.Fatalf("len = %d, want 2", q.len())
	}
	b, _ := q.peek()
	if string(b.payload) != "c" {
		t.Fatalf("head = %q, want \"c\"", b.payload)
	}
}

// Paczka w trakcie wysylania moze zostac wyrzucona przez push, potwierdzenie
// nie moze wtedy usunac nastepnej, jeszcze niewyslanej paczki.
func TestRemoveOfDroppedBatchKeepsSuccessor(t *testing.T) {
	q := newBatchQueue(1)
	q.push([]byte("a"), 1)
	sending, _ := q.peek()
	q.push([]byte("b"), 1) // wyrzuca "a"

	q.remove(sending.seq)
	b, ok := q.peek()
	if !ok || string(b.payload) != "b" {
		t.Fatalf("peek = %q, %v; want \"b\"", b.payload, ok)
	}
}

func TestPushWakesPublisher(t *testing.T) {
	q := newBatchQueue(2)
	q.push([]byte("a"), 1)
	q.push([]byte("b"), 1) // drugi sygnal nie blokuje
	select {
	case <-q.notify:
	default:
		t.Fatal("push did not signal notify")
	}
}

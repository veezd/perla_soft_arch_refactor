package main

import "sync"

type batch struct {
	seq     uint64
	payload []byte
	frames  int
}

// batchQueue to ograniczona kolejka FIFO zakodowanych paczek czekajacych na wyslanie.
// Gdy jest pelna, najstarsza paczka jest wyrzucana: przy dlugiej niedostepnosci brokera
// pitstop dostaje najswiezsze dane, a pamiec nie rosnie.
type batchQueue struct {
	mu      sync.Mutex
	items   []batch
	max     int
	nextSeq uint64
	dropped uint64

	// sygnal (bez blokowania) dla publishera, ze cos sie zmienilo
	notify chan struct{}
}

func newBatchQueue(max int) *batchQueue {
	return &batchQueue{max: max, notify: make(chan struct{}, 1)}
}

// push dodaje paczke na koniec kolejki i zwraca laczna liczbe wyrzuconych dotad paczek,
// jesli tym razem jakas wyrzucono (inaczej 0).
func (q *batchQueue) push(payload []byte, frames int) uint64 {
	q.mu.Lock()
	var dropped uint64
	if len(q.items) >= q.max {
		q.items[0] = batch{} // zwalniamy payload dla GC
		q.items = q.items[1:]
		q.dropped++
		dropped = q.dropped
	}
	q.nextSeq++
	q.items = append(q.items, batch{seq: q.nextSeq, payload: payload, frames: frames})
	q.mu.Unlock()
	q.wake()
	return dropped
}

// peek zwraca najstarsza paczke bez usuwania jej z kolejki.
func (q *batchQueue) peek() (batch, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return batch{}, false
	}
	return q.items[0], true
}

// remove usuwa paczke seq, jesli wciaz jest na poczatku kolejki. Mogla juz zostac wyrzucona
// przez push w trakcie wysylania i wtedy nie wolno usunac jej nastepczyni.
func (q *batchQueue) remove(seq uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) > 0 && q.items[0].seq == seq {
		q.items[0] = batch{}
		q.items = q.items[1:]
	}
}

func (q *batchQueue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

func (q *batchQueue) wake() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

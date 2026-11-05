package grpcserve

import (
	"sync"
	"sync/atomic"
)

// defaultBuffer to pojemnosc kanalu subskrybenta, gdy BrokerOptions.Buffer == 0.
const defaultBuffer = 256

// BrokerOptions to ustawienia Broker.
type BrokerOptions[K comparable] struct {
	// Buffer to pojemnosc kanalu kazdego subskrybenta, domyslnie 256.
	Buffer int
	// Cached mowi, czy klucz ma cache ostatniej wartosci (stan). Klucze bez cache to
	// zdarzenia: nie sa powtarzane nowym subskrybentom i sa gubione, gdy bufor jest pelny.
	// nil oznacza, ze wszystkie klucze maja cache.
	Cached func(K) bool
}

type subscriber[K comparable, V any] struct {
	keys map[K]struct{} // nil = wszystkie klucze
	out  chan V
	done chan struct{}
	wg   sync.WaitGroup // goroutyna pump

	// Pola ponizej sa chronione przez Broker.mu.
	order   []K // kolejnosc kluczy czekajacych w backlogu (tylko klucze z cache)
	vals    map[K]V
	pumping bool
	closed  bool
}

// Broker to cache ostatniej wartosci kazdego klucza plus rozsylanie do subskrybentow.
// Nowy subskrybent dostaje najpierw wartosci z cache, potem zmiany na zywo. Wolny
// subskrybent nie blokuje Publish ani innych subskrybentow:
//   - klucz z cache: gdy kanal jest pelny, wartosci trafiaja do backlogu scalanego
//     per klucz (zostaje tylko najnowsza), a osobna goroutyna dosyla je do kanalu,
//   - klucz bez cache (zdarzenie): wartosc jest gubiona i liczona w Dropped().
//
// Cache, backlog i wysylka do kanalow sa pod jednym mutexem, dzieki temu wartosc z cache
// zawsze trafia do subskrybenta przed nowsza wartoscia live tego samego klucza
// (tak samo jak w brokerze can-bridge).
type Broker[K comparable, V any] struct {
	mu     sync.Mutex
	subs   map[*subscriber[K, V]]struct{}
	cache  map[K]V
	buffer int
	cached func(K) bool

	dropped atomic.Uint64
}

// NewBroker tworzy pusty Broker.
func NewBroker[K comparable, V any](opts BrokerOptions[K]) *Broker[K, V] {
	if opts.Buffer <= 0 {
		opts.Buffer = defaultBuffer
	}
	return &Broker[K, V]{
		subs:   make(map[*subscriber[K, V]]struct{}),
		cache:  make(map[K]V),
		buffer: opts.Buffer,
		cached: opts.Cached,
	}
}

func (b *Broker[K, V]) isCached(key K) bool { return b.cached == nil || b.cached(key) }

// Dropped zwraca liczbe zdarzen (kluczy bez cache) zgubionych przez pelne bufory.
func (b *Broker[K, V]) Dropped() uint64 { return b.dropped.Load() }

// Publish zapamietuje wartosc (dla kluczy z cache) i rozsyla ja do subskrybentow.
// Nie blokuje.
func (b *Broker[K, V]) Publish(key K, v V) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.isCached(key) {
		b.cache[key] = v
	}
	for s := range b.subs {
		if s.keys != nil {
			if _, ok := s.keys[key]; !ok {
				continue
			}
		}
		b.deliver(s, key, v)
	}
}

// Subscribe zwraca kanal wartosci dla podanych kluczy (puste keys = wszystkie, takze
// pozniej opublikowane) i funkcje konczaca subskrypcje, ktora zamyka kanal i wolno ja
// wolac wielokrotnie. Najpierw kanal dostaje wartosci z cache.
func (b *Broker[K, V]) Subscribe(keys []K) (<-chan V, func()) {
	s := &subscriber[K, V]{
		out:  make(chan V, b.buffer),
		done: make(chan struct{}),
		vals: make(map[K]V),
	}
	if len(keys) > 0 {
		s.keys = make(map[K]struct{}, len(keys))
		for _, k := range keys {
			s.keys[k] = struct{}{}
		}
	}

	b.mu.Lock()
	b.subs[s] = struct{}{}
	for k, v := range b.cache {
		if s.keys != nil {
			if _, ok := s.keys[k]; !ok {
				continue
			}
		}
		b.deliver(s, k, v)
	}
	b.mu.Unlock()

	cancel := sync.OnceFunc(func() {
		b.mu.Lock()
		s.closed = true
		delete(b.subs, s)
		close(s.done)
		b.mu.Unlock()
		// Po usunieciu z subs nic wiecej nie wysyla do out, pump konczy sie przez done.
		s.wg.Wait()
		close(s.out)
	})
	return s.out, cancel
}

// deliver wysyla jedna wartosc do subskrybenta. Wola sie z trzymanym b.mu.
func (b *Broker[K, V]) deliver(s *subscriber[K, V], key K, v V) {
	cached := b.isCached(key)
	if !s.pumping {
		select {
		case s.out <- v:
			return
		default:
		}
		if !cached {
			b.dropped.Add(1)
			return
		}
		s.enqueue(key, v)
		s.pumping = true
		s.wg.Add(1)
		go b.pump(s)
		return
	}
	// Backlog nie jest pusty: wartosci z cache ida za nim, zeby zachowac kolejnosc per klucz.
	if cached {
		s.enqueue(key, v)
		return
	}
	select {
	case s.out <- v:
	default:
		b.dropped.Add(1)
	}
}

// enqueue dopisuje wartosc do backlogu, scalajac z wczesniejsza wartoscia tego klucza.
func (s *subscriber[K, V]) enqueue(key K, v V) {
	if _, ok := s.vals[key]; !ok {
		s.order = append(s.order, key)
	}
	s.vals[key] = v
}

// pump przenosi backlog do kanalu, az sie oproznii. Wartosc wyjeta z backlogu jest
// jeszcze w drodze, a pumping zostaje true, wiec nowsze wartosci tego klucza trafiaja
// za nia do backlogu, nie bezposrednio do kanalu.
func (b *Broker[K, V]) pump(s *subscriber[K, V]) {
	defer s.wg.Done()
	for {
		b.mu.Lock()
		if s.closed || len(s.order) == 0 {
			s.pumping = false
			s.order = nil
			b.mu.Unlock()
			return
		}
		key := s.order[0]
		s.order = s.order[1:]
		v := s.vals[key]
		delete(s.vals, key)
		b.mu.Unlock()

		select {
		case s.out <- v:
		case <-s.done:
			return
		}
	}
}

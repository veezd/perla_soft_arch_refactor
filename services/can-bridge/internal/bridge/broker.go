package bridge

import (
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
)

// Bufor na ruch live. Przy 500 kbit/s magistrala daje do ~4000 ramek/s, wiec to
// kilkadziesiat ms zapasu na chwilowe przyciecie klienta.
const liveBuffer = 256

// sourceMask to zbior zrodel (RECEIVED/TRANSMITTED), ktore klient subskrybuje dla danego ID.
type sourceMask uint8

const (
	maskReceived sourceMask = 1 << iota
	maskTransmitted

	maskAll = maskReceived | maskTransmitted
)

func (m sourceMask) String() string {
	switch m {
	case maskReceived:
		return "received"
	case maskTransmitted:
		return "transmitted"
	case maskAll:
		return "received,transmitted"
	default:
		return "none"
	}
}

func maskOf(source canGrpc.FrameSource) sourceMask {
	switch source {
	case canGrpc.FrameSource_FRAME_SOURCE_RECEIVED:
		return maskReceived
	case canGrpc.FrameSource_FRAME_SOURCE_TRANSMITTED:
		return maskTransmitted
	default:
		return 0
	}
}

// sourcesMask zamienia liste zrodel z zadania na maske, pusta lista oznacza oba zrodla.
func sourcesMask(sources []canGrpc.FrameSource) sourceMask {
	var m sourceMask
	for _, s := range sources {
		m |= maskOf(s)
	}
	if m == 0 {
		return maskAll
	}
	return m
}

type subscriber struct {
	peer   string
	frames chan *canGrpc.SubscribeResponse
	ids    map[uint32]sourceMask // chronione przez broker.mu

	dropped atomic.Uint64
}

type cached struct {
	resp *canGrpc.SubscribeResponse
	seq  uint64 // kolejnosc publikacji, wieksza = swiezsza
}

// broker rozsyla zdekodowane ramki do subskrybentow i pamieta ostatnia ramke kazdego ID,
// osobno dla ramek odebranych z magistrali i nadanych z tego urzadzenia, zeby nowy
// subskrybent dostal ja od razu, bez czekania na kolejna ramke z magistrali.
// Kazdy klient ma wlasny bufor, wiec wolny klient nie blokuje odbioru z CAN ani innych
// klientow: gdy jego bufor jest pelny, ramki dla niego sa gubione.
//
// Cache, listy ID i wysylka do kanalow sa pod jednym mutexem, dzieki temu ramka z cache
// zawsze trafia do klienta przed nowsza ramka live tego samego ID.
type broker struct {
	mu          sync.Mutex
	subs        map[*subscriber]struct{}
	received    map[uint32]cached // nie wygasa, wiek ramki widac po jej timestamp
	transmitted map[uint32]cached
	seq         uint64

	all         []uint32            // wszystkie ID wiadomosci z DBC, rosnaco; tylko do odczytu
	known       map[uint32]struct{} // zbior all; tylko do odczytu, wiec czytany bez mu
	bufferSize  int
	droppedGone uint64 // ramki zgubione dla juz rozlaczonych subskrybentow, pod mu

	done      chan struct{}
	closeOnce sync.Once
}

// ids to wszystkie ID wiadomosci z DBC: tylko je mozna subskrybowac, a pusta lista ID
// w subscribe oznacza je wszystkie. Snapshot ma najwyzej jedna ramke na ID, wiec bufor
// klienta miesci pelny snapshot plus ruch live.
func newBroker(ids []uint32) *broker {
	all := slices.Sorted(slices.Values(ids))
	known := make(map[uint32]struct{}, len(all))
	for _, id := range all {
		known[id] = struct{}{}
	}
	return &broker{
		subs:        make(map[*subscriber]struct{}),
		received:    make(map[uint32]cached),
		transmitted: make(map[uint32]cached),
		all:         all,
		known:       known,
		bufferSize:  liveBuffer + len(all),
		done:        make(chan struct{}),
	}
}

// splitKnown dzieli ids na znane z DBC i nieznane, zachowujac kolejnosc. Wolana bez mu.
func (b *broker) splitKnown(ids []uint32) (known, unknown []uint32) {
	for _, id := range ids {
		if _, ok := b.known[id]; ok {
			known = append(known, id)
		} else {
			unknown = append(unknown, id)
		}
	}
	return known, unknown
}

func (b *broker) add(peer string) *subscriber {
	sub := &subscriber{
		peer:   peer,
		frames: make(chan *canGrpc.SubscribeResponse, b.bufferSize),
		ids:    make(map[uint32]sourceMask),
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs[sub] = struct{}{}
	return sub
}

func (b *broker) remove(sub *subscriber) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.subs[sub]; ok {
		b.droppedGone += sub.dropped.Load()
		delete(b.subs, sub)
	}
}

// brokerStats to migawka do status reportera.
type brokerStats struct {
	Subscribers int
	Dropped     uint64
}

// stats zwraca liczbe subskrybentow i laczna liczbe ramek zgubionych dla wolnych
// subskrybentow od startu (rosnaca, takze po ich rozlaczeniu).
func (b *broker) stats() brokerStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := brokerStats{Subscribers: len(b.subs), Dropped: b.droppedGone}
	for sub := range b.subs {
		s.Dropped += sub.dropped.Load()
	}
	return s
}

// subscribe ustawia zrodla dla ID (nadpisuje poprzednie) i od razu kolejkuje jedna,
// najswiezsza ramke z wybranych zrodel. Dziala tez dla ID juz subskrybowanych,
// wiec ponowne Add dziala jak odswiezenie. Puste ids = wszystkie wiadomosci z DBC.
// ID spoza DBC sa pomijane i zwracane w unknown (do ostrzezenia w logu).
func (b *broker) subscribe(sub *subscriber, ids []uint32, sources sourceMask) (unknown []uint32) {
	if len(ids) == 0 {
		ids = b.all
	} else {
		ids, unknown = b.splitKnown(ids)
	}
	var logs []dropLog
	b.mu.Lock()
	if _, ok := b.subs[sub]; !ok {
		// strumien juz zamkniety (goroutyna zadan moze jeszcze konczyc prace): nic nie robimy
		b.mu.Unlock()
		return unknown
	}
	for _, id := range ids {
		sub.ids[id] = sources
		if latest, ok := b.latest(id, sources); ok {
			if n := deliver(sub, latest.resp); n != 0 {
				logs = append(logs, dropLog{sub.peer, n})
			}
		}
	}
	b.mu.Unlock()
	logDrops(logs)
	return unknown
}

func (b *broker) latest(id uint32, sources sourceMask) (cached, bool) {
	var best cached
	if sources&maskReceived != 0 {
		if c, ok := b.received[id]; ok {
			best = c
		}
	}
	if sources&maskTransmitted != 0 {
		if c, ok := b.transmitted[id]; ok && c.seq > best.seq {
			best = c
		}
	}
	return best, best.resp != nil
}

// unsubscribe usuwa ID ze wszystkich zrodel. ID spoza DBC sa odfiltrowane przed wzieciem
// mu, zeby dluga lista od klienta nie zatrzymywala publikacji.
func (b *broker) unsubscribe(sub *subscriber, ids []uint32) {
	ids, _ = b.splitKnown(ids)
	if len(ids) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		delete(sub.ids, id)
	}
}

// publish nie blokuje. Ramka jest wspoldzielona miedzy subskrybentami i cache,
// wiec nie moze byc pozniej modyfikowana (gRPC tylko ja serializuje).
func (b *broker) publish(f *canGrpc.Frame, source canGrpc.FrameSource) {
	resp := &canGrpc.SubscribeResponse{Frame: f, Source: source}
	mask := maskOf(source)

	var logs []dropLog // alokowane tylko, gdy jest co zalogowac
	b.mu.Lock()
	b.seq++
	if mask == maskTransmitted {
		b.transmitted[f.GetId()] = cached{resp: resp, seq: b.seq}
	} else {
		b.received[f.GetId()] = cached{resp: resp, seq: b.seq}
	}
	for sub := range b.subs {
		if sub.ids[f.GetId()]&mask != 0 {
			if n := deliver(sub, resp); n != 0 {
				logs = append(logs, dropLog{sub.peer, n})
			}
		}
	}
	b.mu.Unlock()
	logDrops(logs)
}

// deliver wysyla ramke do kanalu klienta bez blokowania. Gdy kanal jest pelny, ramka jest
// gubiona i liczona; zwraca wtedy nowa sume zgubionych, jesli warto ja zalogowac
// (pierwsza i co 1000.), inaczej 0. Wolana pod b.mu, wiec sama nie loguje.
func deliver(sub *subscriber, resp *canGrpc.SubscribeResponse) (logDropped uint64) {
	select {
	case sub.frames <- resp:
		return 0
	default:
		if n := sub.dropped.Add(1); n == 1 || n%1000 == 0 {
			return n
		}
		return 0
	}
}

// dropLog to ostrzezenie o wolnym kliencie odlozone do zalogowania po zwolnieniu b.mu:
// zapis do journala moze blokowac, a pod mutexem zatrzymalby petle odbioru z CAN.
type dropLog struct {
	peer  string
	total uint64
}

func logDrops(logs []dropLog) {
	for _, l := range logs {
		slog.Warn("subscriber too slow, dropping frames", "peer", l.peer, "dropped_total", l.total)
	}
}

// close konczy wszystkie strumienie Subscribe, zeby GracefulStop mogl sie zakonczyc.
func (b *broker) close() {
	b.closeOnce.Do(func() { close(b.done) })
}

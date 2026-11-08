package bridge

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
)

// lockProbe to handler slog, ktory przy kazdym wpisie sprawdza, czy mutex brokera jest wolny.
type lockProbe struct {
	mu       *sync.Mutex
	messages []string
	freeLock []bool
}

func (p *lockProbe) Enabled(context.Context, slog.Level) bool { return true }
func (p *lockProbe) Handle(_ context.Context, r slog.Record) error {
	free := p.mu.TryLock()
	if free {
		p.mu.Unlock()
	}
	p.messages = append(p.messages, r.Message)
	p.freeLock = append(p.freeLock, free)
	return nil
}
func (p *lockProbe) WithAttrs([]slog.Attr) slog.Handler { return p }
func (p *lockProbe) WithGroup(string) slog.Handler      { return p }

// Zapis do journala moze blokowac, wiec ostrzezenie o wolnym kliencie nie moze byc
// logowane pod mutexem brokera (zatrzymaloby petle odbioru z CAN).
func TestSlowSubscriberWarningLoggedOutsideLock(t *testing.T) {
	b := newBroker([]uint32{0x100, 0x200})
	probe := &lockProbe{mu: &b.mu}
	prev := slog.Default()
	slog.SetDefault(slog.New(probe))
	t.Cleanup(func() { slog.SetDefault(prev) })

	slow := b.add("slow")
	b.subscribe(slow, []uint32{0x100}, maskAll)
	f := &canGrpc.Frame{Id: 0x100}
	for range cap(slow.frames) + 1 {
		b.publish(f, canGrpc.FrameSource_FRAME_SOURCE_RECEIVED)
	}

	if len(probe.messages) != 1 || probe.messages[0] != "subscriber too slow, dropping frames" {
		t.Fatalf("logged %q, want one slow-subscriber warning", probe.messages)
	}
	if !probe.freeLock[0] {
		t.Fatal("slow-subscriber warning was logged while broker.mu was held")
	}
}

// Testy semantyki subskrypcji wolaja broker bezposrednio: kolejnosc jest deterministyczna,
// bez gRPC i bez czekania na asynchroniczne przetworzenie zadania.

var testIDs = []uint32{0x10, 0x20, 0x30}

const (
	rcv = canGrpc.FrameSource_FRAME_SOURCE_RECEIVED
	trx = canGrpc.FrameSource_FRAME_SOURCE_TRANSMITTED
)

// frame to ramka oznaczona pierwszym bajtem RawData, zeby testy rozroznialy kolejne publikacje.
func frame(id uint32, mark byte) *canGrpc.Frame {
	return &canGrpc.Frame{Id: id, RawData: []byte{mark}}
}

// next zwraca ramke czekajaca w kanale klienta; brak ramki to blad testu.
func next(t *testing.T, sub *subscriber) *canGrpc.SubscribeResponse {
	t.Helper()
	select {
	case resp := <-sub.frames:
		return resp
	default:
		t.Fatal("no frame queued for subscriber")
		return nil
	}
}

func expectNext(t *testing.T, sub *subscriber, id uint32, mark byte, source canGrpc.FrameSource) {
	t.Helper()
	resp := next(t, sub)
	if resp.GetFrame().GetId() != id || resp.GetFrame().GetRawData()[0] != mark || resp.GetSource() != source {
		t.Fatalf("got 0x%X [%d] from %v, want 0x%X [%d] from %v",
			resp.GetFrame().GetId(), resp.GetFrame().GetRawData()[0], resp.GetSource(), id, mark, source)
	}
}

func none(t *testing.T, sub *subscriber) {
	t.Helper()
	select {
	case resp := <-sub.frames:
		t.Fatalf("unexpected frame 0x%X", resp.GetFrame().GetId())
	default:
	}
}

func TestBrokerSnapshotIsLatestPerID(t *testing.T) {
	b := newBroker(testIDs)
	b.publish(frame(0x10, 1), rcv)
	b.publish(frame(0x10, 2), rcv)
	b.publish(frame(0x20, 9), rcv)

	sub := b.add("a")
	b.subscribe(sub, []uint32{0x10}, maskAll)
	expectNext(t, sub, 0x10, 2, rcv)
	none(t, sub)

	b.publish(frame(0x20, 10), rcv) // niesubskrybowane
	b.publish(frame(0x10, 3), rcv)
	expectNext(t, sub, 0x10, 3, rcv)
	none(t, sub)
}

func TestBrokerSnapshotFreshestAcrossSources(t *testing.T) {
	b := newBroker(testIDs)
	b.publish(frame(0x10, 1), rcv)
	b.publish(frame(0x10, 2), trx)
	b.publish(frame(0x20, 3), trx)
	b.publish(frame(0x20, 4), rcv)

	sub := b.add("a")
	b.subscribe(sub, []uint32{0x10, 0x20}, maskAll)
	expectNext(t, sub, 0x10, 2, trx)
	expectNext(t, sub, 0x20, 4, rcv)
	none(t, sub) // starsza ramka z drugiego zrodla nie jest dosylana
}

func TestBrokerSourceFilterAndOverwrite(t *testing.T) {
	b := newBroker(testIDs)
	b.publish(frame(0x10, 1), rcv)
	b.publish(frame(0x10, 2), trx)

	sub := b.add("a")
	b.subscribe(sub, []uint32{0x10}, maskReceived)
	expectNext(t, sub, 0x10, 1, rcv)
	b.publish(frame(0x10, 3), trx)
	b.publish(frame(0x10, 4), rcv)
	expectNext(t, sub, 0x10, 4, rcv)
	none(t, sub)

	// ponowne subscribe nadpisuje zrodla i odsyla snapshot
	b.subscribe(sub, []uint32{0x10}, maskTransmitted)
	expectNext(t, sub, 0x10, 3, trx)
	b.publish(frame(0x10, 5), rcv)
	b.publish(frame(0x10, 6), trx)
	expectNext(t, sub, 0x10, 6, trx)
	none(t, sub)
}

func TestBrokerEmptyIDsMeansAll(t *testing.T) {
	b := newBroker(testIDs)
	b.publish(frame(0x10, 1), rcv)
	b.publish(frame(0x20, 2), rcv)

	sub := b.add("a")
	if unknown := b.subscribe(sub, nil, maskReceived); unknown != nil {
		t.Fatalf("unknown = %v, want none", unknown)
	}
	expectNext(t, sub, 0x10, 1, rcv)
	expectNext(t, sub, 0x20, 2, rcv)
	b.publish(frame(0x30, 3), rcv)
	expectNext(t, sub, 0x30, 3, rcv)
	b.publish(frame(0x30, 4), trx) // zrodlo odfiltrowane
	none(t, sub)
}

func TestBrokerUnknownIDsSkippedAndReturned(t *testing.T) {
	b := newBroker(testIDs)
	sub := b.add("a")
	unknown := b.subscribe(sub, []uint32{0x10, 0x7FF}, maskAll)
	if !slices.Equal(unknown, []uint32{0x7FF}) {
		t.Fatalf("unknown = %v, want [0x7FF]", unknown)
	}
	b.publish(frame(0x10, 1), rcv)
	expectNext(t, sub, 0x10, 1, rcv)
	if _, ok := sub.ids[0x7FF]; ok {
		t.Fatal("unknown id 0x7FF was subscribed")
	}
}

func TestBrokerRemove(t *testing.T) {
	b := newBroker(testIDs)
	sub := b.add("a")
	b.subscribe(sub, nil, maskAll)
	b.unsubscribe(sub, []uint32{0x20})
	b.publish(frame(0x20, 1), rcv)
	b.publish(frame(0x10, 2), rcv)
	expectNext(t, sub, 0x10, 2, rcv)
	none(t, sub)
}

func TestBrokerRemoveEmptyIsNoop(t *testing.T) {
	b := newBroker(testIDs)
	sub := b.add("a")
	b.subscribe(sub, []uint32{0x10}, maskAll)
	b.unsubscribe(sub, nil)
	b.publish(frame(0x10, 1), rcv)
	expectNext(t, sub, 0x10, 1, rcv)
}

func TestBrokerRemoveIgnoresUnknownIDs(t *testing.T) {
	b := newBroker(testIDs)
	sub := b.add("a")
	b.subscribe(sub, []uint32{0x10}, maskAll)
	huge := make([]uint32, 10000)
	for i := range huge {
		huge[i] = 0x1000 + uint32(i)
	}
	b.unsubscribe(sub, huge)
	b.publish(frame(0x10, 1), rcv)
	expectNext(t, sub, 0x10, 1, rcv)
	if len(sub.ids) != 1 {
		t.Fatalf("subscribed ids = %v, want only 0x10", sub.ids)
	}
}

func TestBrokerDroppedSumsAndSurvivesRemove(t *testing.T) {
	b := newBroker([]uint32{0x100, 0x200})
	slow := b.add("slow")
	b.subscribe(slow, []uint32{0x100}, maskAll)

	f := &canGrpc.Frame{Id: 0x100}
	const extra = 5
	for range cap(slow.frames) + extra {
		b.publish(f, rcv)
	}
	if got := b.stats().Dropped; got != extra {
		t.Fatalf("Dropped = %d, want %d", got, extra)
	}

	b.remove(slow)
	if got := b.stats(); got.Dropped != extra || got.Subscribers != 0 {
		t.Fatalf("after disconnect stats = %+v, want Dropped=%d Subscribers=0 (counter must not go backwards)", got, extra)
	}
}

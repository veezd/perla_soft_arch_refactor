// Package bridge to sciezka ramki CAN od magistrali do subskrybentow i z powrotem:
// odbior, klasyfikacja (RTR, nieznane ID, bledy dekodowania), dekodowanie, publikacja
// z cache ostatniej ramki, nadawanie przez Transmit, liczniki i sygnal zycia petli odbioru.
// Magistrala jest za szwem Bus: w produkcji canbus.Bus (SocketCAN), w testach
// bridgetest.Bus (w pamieci).
package bridge

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/canbus"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/codec"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/sdnotify"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"go.einride.tech/can"
)

// defaultTransmitTimeout to gorny limit czasu zapisu jednej ramki, gdy klient nie podal
// krotszego deadline'u (przy pelnej kolejce nadawczej, np. bus-off, zapis moglby blokowac).
const defaultTransmitTimeout = time.Second

// Bus to szew magistrali CAN.
type Bus interface {
	// Receive blokuje i wola handle dla kazdej ramki, a onIdle co najwyzej co ok. 1 s ciszy,
	// az do anulowania ctx (zwraca nil) albo bledu magistrali (zwraca blad).
	Receive(ctx context.Context, handle func(canbus.Received), onIdle func()) error
	// Transmit zapisuje ramke; bezpieczny dla wielu goroutine, respektuje deadline ctx.
	// Nadana ramka wraca przez Receive jako Local (loopback SocketCAN).
	Transmit(ctx context.Context, f can.Frame) error
	// KernelDropped to suma ramek zgubionych przed odczytem (np. pelny bufor gniazda).
	KernelDropped() uint64
}

// Options to ustawienia Bridge. Wartosci zerowe daja ustawienia produkcyjne.
type Options struct {
	Clock           clock.Clock   // nil = clock.Real()
	TransmitTimeout time.Duration // 0 = 1 s
}

// Stats to kumulatywna migawka liczb (sumy od startu, nigdy nie maleja; Subscribers to stan biezacy).
type Stats struct {
	FramesRx      uint64 // kazda ramka odczytana z magistrali, takze RTR i nadane z tego hosta
	DecodeErrors  uint64 // ramki znanego ID niezgodne z DBC (nieznane ID nie sa bledem)
	Transmitted   uint64 // ramki zapisane na magistrale przez Transmit
	Dropped       uint64 // ramki zgubione dla wolnych subskrybentow (takze juz rozlaczonych)
	KernelDropped uint64 // ramki zgubione przez kernel przed odczytem
	Subscribers   int    // aktywne subskrypcje
	LastFrameMono int64  // Clock.Mono() ostatniej odczytanej ramki; przed pierwsza: czas startu
}

// ErrInvalidFrame oznacza ramke Transmit odrzucona przy kodowaniu (nieznane ID lub sygnal,
// wartosc poza zakresem DBC). Sprawdzac przez errors.Is.
var ErrInvalidFrame = errors.New("invalid frame")

// invalidFrame zachowuje tekst bledu kodeka (trafia do klienta w INVALID_ARGUMENT).
type invalidFrame struct{ err error }

func (e invalidFrame) Error() string        { return e.err.Error() }
func (e invalidFrame) Unwrap() error        { return e.err }
func (e invalidFrame) Is(target error) bool { return target == ErrInvalidFrame }

// Bridge jest bezpieczny dla wielu goroutine. Run wolac raz.
type Bridge struct {
	codec     *codec.Codec
	bus       Bus
	clk       clock.Clock
	txTimeout time.Duration
	broker    *broker
	limiter   *logging.Limiter // ostrzezenia o bledach dekodowania: jedno na ID na okno limitera
	hb        sdnotify.Progress

	framesRx, decodeErrors, transmitted atomic.Uint64
	lastFrameMono                       atomic.Int64
}

func New(c *codec.Codec, bus Bus, opts Options) *Bridge {
	if opts.Clock == nil {
		opts.Clock = clock.Real()
	}
	if opts.TransmitTimeout <= 0 {
		opts.TransmitTimeout = defaultTransmitTimeout
	}
	b := &Bridge{
		codec:     c,
		bus:       bus,
		clk:       opts.Clock,
		txTimeout: opts.TransmitTimeout,
		broker:    newBroker(c.IDs()),
		limiter:   logging.NewLimiter(opts.Clock),
	}
	b.lastFrameMono.Store(opts.Clock.Mono()) // wiek przed pierwsza ramka liczony od startu
	return b
}

// Run czyta magistrale az do anulowania ctx (zwraca nil) albo bledu magistrali.
func (b *Bridge) Run(ctx context.Context) error {
	return b.bus.Receive(ctx, b.handle, b.hb.Beat)
}

// handle to regula ramki odczytanej z magistrali: liczenie, klasyfikacja, dekodowanie, publikacja.
func (b *Bridge) handle(r canbus.Received) {
	b.framesRx.Add(1)
	b.lastFrameMono.Store(b.clk.Mono())
	b.hb.Beat()
	if r.Frame.IsRemote {
		return // ramki RTR nie niosa sygnalow
	}
	decoded, err := b.codec.Decode(r.Frame, r.Wall, r.MonoNs)
	if err != nil {
		// ramki spoza DBC sa na magistrali normalne, nie zasmiecamy journala
		if !errors.Is(err, codec.ErrUnknownFrame) {
			b.decodeErrors.Add(1)
			// Zapis do journala jest synchroniczny w petli odbioru: wezel wysylajacy zla ramke
			// 100 razy/s nie moze zasypac journala ani spowalniac odbioru. Licznik rosnie zawsze.
			if ok, suppressed := b.limiter.Allow("decode:" + strconv.FormatUint(uint64(r.Frame.ID), 16)); ok {
				slog.Warn("failed to decode frame", "frame", r.Frame.String(), "err", err, "suppressed", suppressed)
			}
		}
		return
	}
	source := canGrpc.FrameSource_FRAME_SOURCE_RECEIVED
	if r.Local {
		source = canGrpc.FrameSource_FRAME_SOURCE_TRANSMITTED
	}
	b.broker.publish(decoded, source)
}

// Transmit koduje ramke wedlug DBC i zapisuje ja na magistrale w czasie najwyzej
// TransmitTimeout. Blad kodowania spelnia errors.Is(err, ErrInvalidFrame); inny blad
// to blad zapisu. Zwracana ramka CAN jest poprawna, gdy kodowanie sie udalo (do logow).
// Ramka nie jest publikowana tutaj: wraca przez loopback magistrali jako TRANSMITTED.
func (b *Bridge) Transmit(ctx context.Context, f *canGrpc.Frame) (can.Frame, error) {
	frame, err := b.codec.Encode(f)
	if err != nil {
		return can.Frame{}, invalidFrame{err}
	}
	ctx, cancel := context.WithTimeout(ctx, b.txTimeout)
	defer cancel()
	if err := b.bus.Transmit(ctx, frame); err != nil {
		return frame, err
	}
	b.transmitted.Add(1)
	return frame, nil
}

// Subscribe otwiera subskrypcje bez zadnych ID; ID dodaje Subscription.Add.
// peer sluzy tylko do logow. Subskrypcje trzeba zamknac przez Close.
func (b *Bridge) Subscribe(peer string) *Subscription {
	return &Subscription{broker: b.broker, sub: b.broker.add(peer)}
}

// Shutdown sygnalizuje koniec pracy przez Done (strumienie Subscribe powinny sie zakonczyc).
// Mozna wolac wielokrotnie.
func (b *Bridge) Shutdown() { b.broker.close() }

// Done jest zamykany przez Shutdown.
func (b *Bridge) Done() <-chan struct{} { return b.broker.done }

func (b *Bridge) Stats() Stats {
	bs := b.broker.stats()
	return Stats{
		FramesRx:      b.framesRx.Load(),
		DecodeErrors:  b.decodeErrors.Load(),
		Transmitted:   b.transmitted.Load(),
		Dropped:       bs.Dropped,
		KernelDropped: b.bus.KernelDropped(),
		Subscribers:   bs.Subscribers,
		LastFrameMono: b.lastFrameMono.Load(),
	}
}

// Alive to funkcja dla sdnotify.Watchdog: petla odbioru zrobila postep (ramka albo tick
// cichej magistrali) od ostatniego wywolania.
func (b *Bridge) Alive() bool { return b.hb.Alive() }

// Subscription to jeden klient: zbior ID i zrodel oraz kanal ramek. Ramki w kanale sa
// wspoldzielone z cache i innymi klientami, wiec nie wolno ich modyfikowac.
type Subscription struct {
	broker *broker
	sub    *subscriber
}

// Add ustawia zrodla dla ids (puste ids = wszystkie wiadomosci z DBC, puste sources = oba
// zrodla) i od razu kolejkuje najswiezsza znana ramke kazdego ID. Zwraca ID spoza DBC,
// ktore zostaly pominiete. Po Close nic nie robi.
func (s *Subscription) Add(ids []uint32, sources []canGrpc.FrameSource) (unknown []uint32) {
	return s.broker.subscribe(s.sub, ids, sourcesMask(sources))
}

// Remove usuwa ids ze wszystkich zrodel.
func (s *Subscription) Remove(ids []uint32) { s.broker.unsubscribe(s.sub, ids) }

// Frames to kanal ramek klienta. Gdy jest pelny, ramki dla tego klienta sa gubione.
func (s *Subscription) Frames() <-chan *canGrpc.SubscribeResponse { return s.sub.frames }

// Dropped to liczba ramek zgubionych dla tego klienta.
func (s *Subscription) Dropped() uint64 { return s.sub.dropped.Load() }

// Close konczy subskrypcje. Mozna wolac wielokrotnie.
func (s *Subscription) Close() { s.broker.remove(s.sub) }

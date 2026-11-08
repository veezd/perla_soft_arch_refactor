package bridge_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/bridge"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/bridge/bridgetest"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/canbus"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/codec"
	dbcGen "github.com/Eko-Energia/Perla-main/services/internal/candb/gen"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"go.einride.tech/can"
)

const (
	received    = canGrpc.FrameSource_FRAME_SOURCE_RECEIVED
	transmitted = canGrpc.FrameSource_FRAME_SOURCE_TRANSMITTED
	startMono   = int64(100 * time.Second)
)

type fixture struct {
	br  *bridge.Bridge
	bus *bridgetest.Bus
	clk *clock.Manual
}

// start buduje Bridge z magistrala w pamieci i recznym zegarem, Run dziala do konca testu.
func start(t *testing.T, opts bridge.Options) fixture {
	t.Helper()
	clk := &clock.Manual{}
	clk.Set(time.Unix(1000, 0), startMono)
	opts.Clock = clk
	bus := bridgetest.New()
	br := bridge.New(codec.New(dbcGen.Messages().Database()), bus, opts)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- br.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run() = %v, want nil after cancel", err)
		}
	})
	return fixture{br: br, bus: bus, clk: clk}
}

func accValFrame(t *testing.T) can.Frame {
	t.Helper()
	return dbcGen.NewSafeState_AccVal().SetAccVal_TrueVal(7.25).Frame()
}

// recv czeka na ramke subskrypcji (z limitem czasu, bo loopback Transmit jest asynchroniczny).
func recv(t *testing.T, sub *bridge.Subscription) *canGrpc.SubscribeResponse {
	t.Helper()
	select {
	case resp := <-sub.Frames():
		return resp
	case <-time.After(2 * time.Second):
		t.Fatal("no frame delivered")
		return nil
	}
}

func none(t *testing.T, sub *bridge.Subscription) {
	t.Helper()
	select {
	case resp := <-sub.Frames():
		t.Fatalf("unexpected frame %v", resp.GetFrame())
	default:
	}
}

func TestRunPublishesDecodedFrameAsReceived(t *testing.T) {
	fx := start(t, bridge.Options{})
	sub := fx.br.Subscribe("test")
	defer sub.Close()
	sub.Add(nil, nil)

	wall := time.Unix(1700000000, 42)
	fx.bus.Inject(canbus.Received{Frame: accValFrame(t), Wall: wall, MonoNs: 123456789})

	resp := recv(t, sub)
	f := resp.GetFrame()
	if f.GetName() != "SafeState_AccVal" || resp.GetSource() != received {
		t.Fatalf("got %s from %v, want SafeState_AccVal from RECEIVED", f.GetName(), resp.GetSource())
	}
	if f.GetReceivedMonoNs() != 123456789 || !f.GetTimestamp().AsTime().Equal(wall) {
		t.Fatalf("times = %d, %v; want 123456789, %v", f.GetReceivedMonoNs(), f.GetTimestamp().AsTime(), wall)
	}
}

// Ramka nadana z tego hosta (MSG_DONTROUTE) trafia do klientow jako TRANSMITTED.
func TestRunPublishesLocalFrameAsTransmitted(t *testing.T) {
	fx := start(t, bridge.Options{})
	sub := fx.br.Subscribe("test")
	defer sub.Close()
	sub.Add(nil, []canGrpc.FrameSource{transmitted})

	fx.bus.Inject(canbus.Received{Frame: accValFrame(t), Wall: time.Now(), MonoNs: 1})
	none(t, sub) // RECEIVED odfiltrowane
	fx.bus.Inject(canbus.Received{Frame: accValFrame(t), Wall: time.Now(), MonoNs: 2, Local: true})
	if resp := recv(t, sub); resp.GetSource() != transmitted {
		t.Fatalf("source = %v, want TRANSMITTED", resp.GetSource())
	}
}

func TestRunSkipsRTRButCountsIt(t *testing.T) {
	fx := start(t, bridge.Options{})
	sub := fx.br.Subscribe("test")
	defer sub.Close()
	sub.Add(nil, nil)

	id := dbcGen.Messages().SafeState_AccVal.ID
	fx.bus.Inject(canbus.Received{Frame: can.Frame{ID: id, IsRemote: true}, Wall: time.Now(), MonoNs: 1})
	none(t, sub)
	if s := fx.br.Stats(); s.FramesRx != 1 || s.DecodeErrors != 0 {
		t.Fatalf("stats = %+v, want FramesRx=1 DecodeErrors=0", s)
	}
}

func TestRunUnknownIDIsNotADecodeError(t *testing.T) {
	fx := start(t, bridge.Options{})
	fx.bus.Inject(canbus.Received{Frame: can.Frame{ID: 0x7FF, Length: 1}, Wall: time.Now(), MonoNs: 1})
	if s := fx.br.Stats(); s.FramesRx != 1 || s.DecodeErrors != 0 {
		t.Fatalf("stats = %+v, want FramesRx=1 DecodeErrors=0", s)
	}
}

// Kazda zla ramka jest liczona, nawet gdy jej ostrzezenie w logu jest wyciszone przez limiter.
func TestRunCountsDecodeErrors(t *testing.T) {
	fx := start(t, bridge.Options{})
	bad := accValFrame(t)
	bad.Length = 1
	for i := range 3 {
		fx.bus.Inject(canbus.Received{Frame: bad, Wall: time.Now(), MonoNs: int64(i + 1)})
	}
	if s := fx.br.Stats(); s.FramesRx != 3 || s.DecodeErrors != 3 {
		t.Fatalf("stats = %+v, want FramesRx=3 DecodeErrors=3", s)
	}
}

func TestRunTracksLastFrameAndHeartbeat(t *testing.T) {
	fx := start(t, bridge.Options{})
	if fx.br.Alive() {
		t.Fatal("Alive() before the receive loop did anything = true")
	}
	if got := fx.br.Stats().LastFrameMono; got != startMono {
		t.Fatalf("LastFrameMono before any frame = %d, want start %d", got, startMono)
	}

	fx.bus.Idle()
	if !fx.br.Alive() {
		t.Fatal("Alive() after an idle tick = false")
	}
	if fx.br.Alive() {
		t.Fatal("Alive() with no progress since the last check = true")
	}
	if got := fx.br.Stats().LastFrameMono; got != startMono {
		t.Fatalf("LastFrameMono after an idle tick = %d, want unchanged %d", got, startMono)
	}

	fx.clk.Advance(5 * time.Second)
	fx.bus.Inject(canbus.Received{Frame: accValFrame(t), Wall: time.Now(), MonoNs: 1})
	if !fx.br.Alive() {
		t.Fatal("Alive() after a frame = false")
	}
	if got, want := fx.br.Stats().LastFrameMono, fx.clk.Mono(); got != want {
		t.Fatalf("LastFrameMono = %d, want %d", got, want)
	}
}

func TestTransmitEncodesCountsAndLoopsBack(t *testing.T) {
	fx := start(t, bridge.Options{})
	sub := fx.br.Subscribe("test")
	defer sub.Close()
	sub.Add(nil, []canGrpc.FrameSource{transmitted})

	_, err := fx.br.Transmit(context.Background(), &canGrpc.Frame{
		Id:      dbcGen.Messages().SafeState_AccVal.ID,
		Signals: []*canGrpc.Signal{{Name: "AccVal_TrueVal", Value: 7.25}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := accValFrame(t)
	if got := fx.bus.Transmitted(); len(got) != 1 || got[0] != want {
		t.Fatalf("bus got %v, want [%v]", got, want)
	}
	if resp := recv(t, sub); resp.GetSource() != transmitted || resp.GetFrame().GetName() != "SafeState_AccVal" {
		t.Fatalf("looped back %v from %v, want SafeState_AccVal from TRANSMITTED", resp.GetFrame().GetName(), resp.GetSource())
	}
	if got := fx.br.Stats().Transmitted; got != 1 {
		t.Fatalf("Transmitted = %d, want 1", got)
	}
}

func TestTransmitRejectsInvalidFrame(t *testing.T) {
	fx := start(t, bridge.Options{})
	_, err := fx.br.Transmit(context.Background(), &canGrpc.Frame{Id: 0x7FF})
	if !errors.Is(err, bridge.ErrInvalidFrame) {
		t.Fatalf("err = %v, want ErrInvalidFrame", err)
	}
	if !errors.Is(err, codec.ErrUnknownFrame) {
		t.Fatalf("err = %v, want the codec cause to stay visible", err)
	}
	if got := fx.br.Stats().Transmitted; got != 0 {
		t.Fatalf("Transmitted = %d, want 0", got)
	}
	if len(fx.bus.Transmitted()) != 0 {
		t.Fatal("rejected frame reached the bus")
	}
}

func TestTransmitBusErrorNotCounted(t *testing.T) {
	fx := start(t, bridge.Options{})
	busErr := errors.New("bus off")
	fx.bus.SetTransmitError(busErr)
	f, err := fx.br.Transmit(context.Background(), &canGrpc.Frame{Id: dbcGen.Messages().SafeState_AccVal.ID})
	if !errors.Is(err, busErr) || errors.Is(err, bridge.ErrInvalidFrame) {
		t.Fatalf("err = %v, want the bus error (not ErrInvalidFrame)", err)
	}
	if f.ID != dbcGen.Messages().SafeState_AccVal.ID {
		t.Fatalf("returned frame 0x%X, want the encoded frame for logging", f.ID)
	}
	if got := fx.br.Stats().Transmitted; got != 0 {
		t.Fatalf("Transmitted = %d, want 0", got)
	}
}

// Zapis nie moze blokowac w nieskonczonosc (np. pelna kolejka nadawcza przy bus-off).
func TestTransmitTimesOut(t *testing.T) {
	fx := start(t, bridge.Options{TransmitTimeout: 10 * time.Millisecond})
	fx.bus.BlockTransmit(true)
	begin := time.Now()
	_, err := fx.br.Transmit(context.Background(), &canGrpc.Frame{Id: dbcGen.Messages().SafeState_AccVal.ID})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	if took := time.Since(begin); took > time.Second {
		t.Fatalf("Transmit took %v, want about the 10 ms timeout", took)
	}
}

func TestStatsKernelDroppedFromBus(t *testing.T) {
	fx := start(t, bridge.Options{})
	fx.bus.SetKernelDropped(42)
	if got := fx.br.Stats().KernelDropped; got != 42 {
		t.Fatalf("KernelDropped = %d, want 42", got)
	}
}

func TestStatsSubscribers(t *testing.T) {
	fx := start(t, bridge.Options{})
	sub := fx.br.Subscribe("test")
	if got := fx.br.Stats().Subscribers; got != 1 {
		t.Fatalf("Subscribers = %d, want 1", got)
	}
	sub.Close()
	sub.Close() // wielokrotne Close jest bezpieczne
	if got := fx.br.Stats().Subscribers; got != 0 {
		t.Fatalf("Subscribers after Close = %d, want 0", got)
	}
}

func TestShutdownClosesDone(t *testing.T) {
	fx := start(t, bridge.Options{})
	select {
	case <-fx.br.Done():
		t.Fatal("Done closed before Shutdown")
	default:
	}
	fx.br.Shutdown()
	fx.br.Shutdown() // wielokrotne Shutdown jest bezpieczne
	select {
	case <-fx.br.Done():
	case <-time.After(time.Second):
		t.Fatal("Done not closed after Shutdown")
	}
}

// Goroutyna zadan strumienia moze dostarczyc add juz po zamknieciu subskrypcji.
func TestSubscriptionAddAfterCloseIsNoop(t *testing.T) {
	fx := start(t, bridge.Options{})
	fx.bus.Inject(canbus.Received{Frame: accValFrame(t), Wall: time.Now(), MonoNs: 1})

	sub := fx.br.Subscribe("test")
	sub.Close()
	sub.Add(nil, nil)
	none(t, sub) // snapshot nie trafil do zamknietej subskrypcji
	fx.bus.Inject(canbus.Received{Frame: accValFrame(t), Wall: time.Now(), MonoNs: 2})
	none(t, sub)
}

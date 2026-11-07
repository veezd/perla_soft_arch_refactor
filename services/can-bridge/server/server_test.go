package server

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/codec"
	dbcGen "github.com/Eko-Energia/Perla-main/services/internal/candb/gen"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"go.einride.tech/can"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type fakeTransmitter struct {
	mu     sync.Mutex
	frames []can.Frame
}

func (t *fakeTransmitter) Transmit(_ context.Context, f can.Frame) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.frames = append(t.frames, f)
	return nil
}

func startServer(t *testing.T) (*CanBridgeServer, *fakeTransmitter, canGrpc.CanBridgeServiceClient) {
	t.Helper()
	tx := &fakeTransmitter{}
	bridge := NewServer(codec.New(dbcGen.Messages().Database()), tx)

	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	canGrpc.RegisterCanBridgeServiceServer(srv, bridge)
	go srv.Serve(lis)
	t.Cleanup(func() {
		bridge.Shutdown()
		srv.GracefulStop()
	})

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return bridge, tx, canGrpc.NewCanBridgeServiceClient(conn)
}

const (
	received    = canGrpc.FrameSource_FRAME_SOURCE_RECEIVED
	transmitted = canGrpc.FrameSource_FRAME_SOURCE_TRANSMITTED
)

// subscribe otwiera strumien i subskrybuje ids z obu zrodel.
func subscribe(t *testing.T, client canGrpc.CanBridgeServiceClient, ids ...uint32) canGrpc.CanBridgeService_SubscribeClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := client.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	add(t, stream, ids, nil)
	return stream
}

func add(t *testing.T, stream canGrpc.CanBridgeService_SubscribeClient, ids []uint32, sources []canGrpc.FrameSource) {
	t.Helper()
	send(t, stream, &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Add{
		Add: &canGrpc.Subscription{Ids: ids, Sources: sources},
	}})
}

func send(t *testing.T, stream canGrpc.CanBridgeService_SubscribeClient, req *canGrpc.SubscribeRequest) {
	t.Helper()
	if err := stream.Send(req); err != nil {
		t.Fatal(err)
	}
}

// Subskrypcja jest przetwarzana asynchronicznie, wiec test czeka az broker ja zobaczy.
func waitSubscribers(t *testing.T, bridge *CanBridgeServer, id uint32, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		bridge.broker.mu.Lock()
		n := 0
		for sub := range bridge.broker.subs {
			if _, ok := sub.ids[id]; ok {
				n++
			}
		}
		bridge.broker.mu.Unlock()
		if n == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d subscribers of 0x%X, want %d", n, id, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func recvID(t *testing.T, stream canGrpc.CanBridgeService_SubscribeClient) uint32 {
	t.Helper()
	resp, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetFrame().GetId()
}

func TestSubscribeFanOutAndFiltering(t *testing.T) {
	bridge, _, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	control := dbcGen.Messages().Dashboard_Control.ID

	// 0x7FF nie ma w DBC: ma byc pominiete, a poprawne ID z tego zadania zasubskrybowane
	a := subscribe(t, client, accVal, 0x7FF)
	b := subscribe(t, client, accVal, control)
	waitSubscribers(t, bridge, accVal, 2)
	waitSubscribers(t, bridge, control, 1)
	waitSubscribers(t, bridge, 0x7FF, 0)

	bridge.Publish(&canGrpc.Frame{Id: accVal}, received)
	if got := recvID(t, a); got != accVal {
		t.Fatalf("a got 0x%X, want 0x%X", got, accVal)
	}
	if got := recvID(t, b); got != accVal {
		t.Fatalf("b got 0x%X, want 0x%X", got, accVal)
	}

	send(t, b, &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Remove{Remove: &canGrpc.FrameIds{Ids: []uint32{accVal}}}})
	waitSubscribers(t, bridge, accVal, 1)

	bridge.Publish(&canGrpc.Frame{Id: accVal}, received)
	bridge.Publish(&canGrpc.Frame{Id: control}, received)
	if got := recvID(t, a); got != accVal {
		t.Fatalf("a got 0x%X, want 0x%X", got, accVal)
	}
	if got := recvID(t, b); got != control {
		t.Fatalf("b got 0x%X after unsubscribing, want 0x%X", got, control)
	}
}

func TestTransmit(t *testing.T) {
	_, tx, client := startServer(t)
	ctx := context.Background()

	_, err := client.Transmit(ctx, &canGrpc.TransmitRequest{Frame: &canGrpc.Frame{
		Id:      dbcGen.Messages().SafeState_AccVal.ID,
		Signals: []*canGrpc.Signal{{Name: "AccVal_TrueVal", Value: 7.25}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := dbcGen.NewSafeState_AccVal().SetAccVal_TrueVal(7.25).Frame()
	if len(tx.frames) != 1 || tx.frames[0] != want {
		t.Fatalf("transmitted %v, want [%v]", tx.frames, want)
	}

	_, err = client.Transmit(ctx, &canGrpc.TransmitRequest{Frame: &canGrpc.Frame{Id: 0x7FF}})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unknown id: got %v, want InvalidArgument", err)
	}
}

func TestShutdownEndsStreams(t *testing.T) {
	bridge, _, client := startServer(t)
	stream := subscribe(t, client, dbcGen.Messages().SafeState_AccVal.ID)
	bridge.Shutdown()
	if _, err := stream.Recv(); status.Code(err) != codes.Unavailable {
		t.Fatalf("Recv() after Shutdown: got %v, want Unavailable", err)
	}
}

func TestSubscribeGetsLatestCachedFrame(t *testing.T) {
	bridge, _, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	control := dbcGen.Messages().Dashboard_Control.ID

	// ramki przed jakimkolwiek klientem, cache ma trzymac tylko najnowsza
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{1}}, received)
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{2}}, received)
	bridge.Publish(&canGrpc.Frame{Id: control, RawData: []byte{9}}, received)

	stream := subscribe(t, client, accVal)
	resp, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.GetFrame(); got.GetId() != accVal || got.GetRawData()[0] != 2 {
		t.Fatalf("first frame = %v, want latest cached 0x%X with data [2]", got, accVal)
	}

	// po snapshocie normalnie leci ruch live, a control (niesubskrybowany) nie
	bridge.Publish(&canGrpc.Frame{Id: control, RawData: []byte{10}}, received)
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{3}}, received)
	resp, err = stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.GetFrame(); got.GetId() != accVal || got.GetRawData()[0] != 3 {
		t.Fatalf("second frame = %v, want live 0x%X with data [3]", got, accVal)
	}
}

// recvFrame zwraca pierwszy bajt danych i zrodlo kolejnej ramki, testy znacza ramki RawData.
func recvFrame(t *testing.T, stream canGrpc.CanBridgeService_SubscribeClient) (byte, canGrpc.FrameSource) {
	t.Helper()
	resp, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetFrame().GetRawData()[0], resp.GetSource()
}

func expectFrame(t *testing.T, stream canGrpc.CanBridgeService_SubscribeClient, wantData byte, wantSource canGrpc.FrameSource) {
	t.Helper()
	if data, source := recvFrame(t, stream); data != wantData || source != wantSource {
		t.Fatalf("got frame [%d] from %v, want [%d] from %v", data, source, wantData, wantSource)
	}
}

func TestSnapshotIsFreshestAcrossSources(t *testing.T) {
	bridge, _, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	control := dbcGen.Messages().Dashboard_Control.ID

	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{1}}, received)
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{2}}, transmitted)
	bridge.Publish(&canGrpc.Frame{Id: control, RawData: []byte{3}}, transmitted)
	bridge.Publish(&canGrpc.Frame{Id: control, RawData: []byte{4}}, received)

	// subskrypcja obu zrodel: jedna, najswiezsza ramka na ID, niewazne z ktorego cache
	stream := subscribe(t, client, accVal)
	expectFrame(t, stream, 2, transmitted)
	add(t, stream, []uint32{control}, nil)
	expectFrame(t, stream, 4, received)

	// gdyby snapshot wyslal tez starsza ramke, przyszlaby tu zamiast live
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{5}}, received)
	expectFrame(t, stream, 5, received)
}

func TestSubscribeFiltersBySource(t *testing.T) {
	bridge, _, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID

	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{1}}, received)
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{2}}, transmitted)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// tylko odebrane: snapshot z cache odebranych, live TRANSMITTED odfiltrowane
	add(t, stream, []uint32{accVal}, []canGrpc.FrameSource{received})
	expectFrame(t, stream, 1, received)
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{3}}, transmitted)
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{4}}, received)
	expectFrame(t, stream, 4, received)

	// ponowne add nadpisuje zrodla
	add(t, stream, []uint32{accVal}, []canGrpc.FrameSource{transmitted})
	expectFrame(t, stream, 3, transmitted)
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{5}}, received)
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{6}}, transmitted)
	expectFrame(t, stream, 6, transmitted)
}

// expectIDs odbiera len(want) ramek i sprawdza, ze przyszly dokladnie te ID (w dowolnej kolejnosci).
func expectIDs(t *testing.T, stream canGrpc.CanBridgeService_SubscribeClient, want ...uint32) {
	t.Helper()
	pending := make(map[uint32]bool, len(want))
	for _, id := range want {
		pending[id] = true
	}
	for range want {
		got := recvID(t, stream)
		if !pending[got] {
			t.Fatalf("got frame 0x%X, want one of %v", got, pending)
		}
		delete(pending, got)
	}
}

// Puste ids w add oznacza wszystkie wiadomosci z DBC, razem ze snapshotem z cache.
func TestSubscribeEmptyMeansAll(t *testing.T) {
	bridge, _, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	control := dbcGen.Messages().Dashboard_Control.ID
	charger := dbcGen.Messages().Charger1_STATIC_OUT.ID

	bridge.Publish(&canGrpc.Frame{Id: accVal}, received)
	bridge.Publish(&canGrpc.Frame{Id: control}, received)

	stream := subscribe(t, client)
	waitSubscribers(t, bridge, charger, 1)
	expectIDs(t, stream, accVal, control)

	bridge.Publish(&canGrpc.Frame{Id: charger}, received)
	if got := recvID(t, stream); got != charger {
		t.Fatalf("got 0x%X, want live 0x%X", got, charger)
	}
}

func TestSubscribeEmptyFiltersBySource(t *testing.T) {
	bridge, _, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	control := dbcGen.Messages().Dashboard_Control.ID

	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{1}}, received)
	bridge.Publish(&canGrpc.Frame{Id: control, RawData: []byte{2}}, received)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	add(t, stream, nil, []canGrpc.FrameSource{received})
	waitSubscribers(t, bridge, accVal, 1)
	expectIDs(t, stream, accVal, control)

	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{3}}, transmitted)
	bridge.Publish(&canGrpc.Frame{Id: accVal, RawData: []byte{4}}, received)
	expectFrame(t, stream, 4, received)
}

func TestSubscribeAllThenRemove(t *testing.T) {
	bridge, _, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	control := dbcGen.Messages().Dashboard_Control.ID

	stream := subscribe(t, client)
	waitSubscribers(t, bridge, control, 1)

	send(t, stream, &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Remove{Remove: &canGrpc.FrameIds{Ids: []uint32{control}}}})
	waitSubscribers(t, bridge, control, 0)

	bridge.Publish(&canGrpc.Frame{Id: control}, received)
	bridge.Publish(&canGrpc.Frame{Id: accVal}, received)
	if got := recvID(t, stream); got != accVal {
		t.Fatalf("got 0x%X after removing it, want 0x%X", got, accVal)
	}
}

func TestRemoveEmptyIsNoop(t *testing.T) {
	bridge, _, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	control := dbcGen.Messages().Dashboard_Control.ID

	stream := subscribe(t, client)
	waitSubscribers(t, bridge, accVal, 1)

	// zadania sa przetwarzane po kolei, wiec po zniknieciu control puste remove juz przeszlo
	send(t, stream, &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Remove{Remove: &canGrpc.FrameIds{}}})
	send(t, stream, &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Remove{Remove: &canGrpc.FrameIds{Ids: []uint32{control}}}})
	waitSubscribers(t, bridge, control, 0)
	waitSubscribers(t, bridge, accVal, 1)

	bridge.Publish(&canGrpc.Frame{Id: accVal}, received)
	if got := recvID(t, stream); got != accVal {
		t.Fatalf("got 0x%X, want 0x%X", got, accVal)
	}
}

// Stats zasila liczniki w status reporterze: aktywni subskrybenci, ramki nadane
// przez Transmit i ramki zgubione dla wolnych subskrybentow (suma, rosnaca).
func TestStatsCountsSubscribersAndSuccessfulTransmits(t *testing.T) {
	bridge, _, client := startServer(t)
	ctx := context.Background()

	if got := bridge.Stats(); got != (Stats{}) {
		t.Fatalf("fresh server Stats() = %+v, want zero", got)
	}

	id := dbcGen.Messages().SafeState_AccVal.ID
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	stream, err := client.Subscribe(streamCtx)
	if err != nil {
		t.Fatal(err)
	}
	add(t, stream, []uint32{id}, nil)
	waitSubscribers(t, bridge, id, 1)
	if got := bridge.Stats().Subscribers; got != 1 {
		t.Fatalf("Subscribers = %d, want 1", got)
	}

	ok := &canGrpc.TransmitRequest{Frame: &canGrpc.Frame{
		Id:      id,
		Signals: []*canGrpc.Signal{{Name: "AccVal_TrueVal", Value: 1}},
	}}
	if _, err := client.Transmit(ctx, ok); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Transmit(ctx, &canGrpc.TransmitRequest{Frame: &canGrpc.Frame{Id: 0x7FF}}); err == nil {
		t.Fatal("transmit of unknown id succeeded")
	}
	if got := bridge.Stats().Transmitted; got != 1 {
		t.Fatalf("Transmitted = %d, want 1 (rejected request must not count)", got)
	}

	cancelStream()
	deadline := time.Now().Add(2 * time.Second)
	for bridge.Stats().Subscribers != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("Subscribers = %d after client closed, want 0", bridge.Stats().Subscribers)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestStatsDroppedSumsSlowSubscribersAndSurvivesDisconnect(t *testing.T) {
	b := newBroker(2)
	slow := b.add("slow")
	b.subscribe(slow, []uint32{0x100}, maskAll)

	f := &canGrpc.Frame{Id: 0x100}
	const extra = 5
	for range cap(slow.frames) + extra {
		b.publish(f, received)
	}
	if got := b.stats().Dropped; got != extra {
		t.Fatalf("Dropped = %d, want %d", got, extra)
	}

	b.remove(slow)
	if got := b.stats(); got.Dropped != extra || got.Subscribers != 0 {
		t.Fatalf("after disconnect stats = %+v, want Dropped=%d Subscribers=0 (counter must not go backwards)", got, extra)
	}
}

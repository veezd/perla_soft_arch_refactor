package server

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/bridge"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/bridge/bridgetest"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/canbus"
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

// Semantyka subskrypcji i sciezki ramki jest testowana w internal/bridge. Tu tylko mechanika
// strumienia gRPC: wysylka, zadania add/remove, kody bledow, zakonczenie przy Shutdown.

func startServer(t *testing.T) (*bridge.Bridge, *bridgetest.Bus, canGrpc.CanBridgeServiceClient) {
	t.Helper()
	bus := bridgetest.New()
	br := bridge.New(codec.New(dbcGen.Messages().Database()), bus, bridge.Options{})
	runCtx, stopRun := context.WithCancel(context.Background())
	go br.Run(runCtx)

	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	canGrpc.RegisterCanBridgeServiceServer(srv, NewServer(br))
	go srv.Serve(lis)
	t.Cleanup(func() {
		br.Shutdown()
		srv.GracefulStop()
		stopRun()
	})

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return br, bus, canGrpc.NewCanBridgeServiceClient(conn)
}

// inject podaje na magistrale ramke DBC o danym ID, oznaczona pierwszym bajtem danych.
func inject(bus *bridgetest.Bus, id uint32, mark byte) {
	for _, m := range dbcGen.Messages().Database().Messages {
		if m.ID == id {
			f := can.Frame{ID: id, Length: m.Length, IsExtended: m.IsExtended}
			f.Data[0] = mark
			bus.Inject(canbus.Received{Frame: f, Wall: time.Now(), MonoNs: 1})
			return
		}
	}
	panic("id not in DBC")
}

func subscribe(t *testing.T, client canGrpc.CanBridgeServiceClient, ids ...uint32) canGrpc.CanBridgeService_SubscribeClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := client.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	add(t, stream, ids)
	return stream
}

func add(t *testing.T, stream canGrpc.CanBridgeService_SubscribeClient, ids []uint32) {
	t.Helper()
	send(t, stream, &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Add{
		Add: &canGrpc.Subscription{Ids: ids},
	}})
}

func send(t *testing.T, stream canGrpc.CanBridgeService_SubscribeClient, req *canGrpc.SubscribeRequest) {
	t.Helper()
	if err := stream.Send(req); err != nil {
		t.Fatal(err)
	}
}

// recvFrame zwraca ID i pierwszy bajt danych kolejnej ramki strumienia.
func recvFrame(t *testing.T, stream canGrpc.CanBridgeService_SubscribeClient) (uint32, byte) {
	t.Helper()
	resp, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetFrame().GetId(), resp.GetFrame().GetRawData()[0]
}

func expectFrame(t *testing.T, stream canGrpc.CanBridgeService_SubscribeClient, wantID uint32, wantMark byte) {
	t.Helper()
	if id, mark := recvFrame(t, stream); id != wantID || mark != wantMark {
		t.Fatalf("got 0x%X [%d], want 0x%X [%d]", id, mark, wantID, wantMark)
	}
}

// Synchronizacja bez zagladania do brokera: ramka opublikowana przed add wraca jako snapshot,
// a zadania jednego strumienia sa przetwarzane po kolei.
func TestSubscribeFanOutAndFiltering(t *testing.T) {
	_, bus, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	control := dbcGen.Messages().Dashboard_Control.ID
	inject(bus, accVal, 1)
	inject(bus, control, 2)

	// 0x7FF nie ma w DBC: ma byc pominiete, a poprawne ID z tego zadania zasubskrybowane
	a := subscribe(t, client, accVal, 0x7FF)
	b := subscribe(t, client, accVal, control)
	expectFrame(t, a, accVal, 1)
	expectFrame(t, b, accVal, 1)
	expectFrame(t, b, control, 2)

	inject(bus, accVal, 3)
	expectFrame(t, a, accVal, 3)
	expectFrame(t, b, accVal, 3)

	send(t, b, &canGrpc.SubscribeRequest{Action: &canGrpc.SubscribeRequest_Remove{Remove: &canGrpc.FrameIds{Ids: []uint32{accVal}}}})
	add(t, b, []uint32{control}) // po snapshocie control remove jest juz przetworzone
	expectFrame(t, b, control, 2)

	inject(bus, accVal, 4)
	inject(bus, control, 5)
	expectFrame(t, a, accVal, 4)
	expectFrame(t, b, control, 5)
}

func TestSubscribeGetsLatestCachedFrame(t *testing.T) {
	_, bus, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	control := dbcGen.Messages().Dashboard_Control.ID

	inject(bus, accVal, 1)
	inject(bus, accVal, 2)
	inject(bus, control, 9)

	stream := subscribe(t, client, accVal)
	expectFrame(t, stream, accVal, 2)

	inject(bus, control, 10) // niesubskrybowane
	inject(bus, accVal, 3)
	expectFrame(t, stream, accVal, 3)
}

func TestTransmit(t *testing.T) {
	_, bus, client := startServer(t)
	ctx := context.Background()

	_, err := client.Transmit(ctx, &canGrpc.TransmitRequest{Frame: &canGrpc.Frame{
		Id:      dbcGen.Messages().SafeState_AccVal.ID,
		Signals: []*canGrpc.Signal{{Name: "AccVal_TrueVal", Value: 7.25}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := dbcGen.NewSafeState_AccVal().SetAccVal_TrueVal(7.25).Frame()
	if got := bus.Transmitted(); len(got) != 1 || got[0] != want {
		t.Fatalf("transmitted %v, want [%v]", got, want)
	}

	_, err = client.Transmit(ctx, &canGrpc.TransmitRequest{Frame: &canGrpc.Frame{Id: 0x7FF}})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unknown id: got %v, want InvalidArgument", err)
	}

	bus.SetTransmitError(errors.New("bus off"))
	_, err = client.Transmit(ctx, &canGrpc.TransmitRequest{Frame: &canGrpc.Frame{Id: dbcGen.Messages().SafeState_AccVal.ID}})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("bus error: got %v, want Unavailable", err)
	}
}

func TestShutdownEndsStreams(t *testing.T) {
	br, bus, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	inject(bus, accVal, 1)
	stream := subscribe(t, client, accVal)
	expectFrame(t, stream, accVal, 1)

	br.Shutdown()
	if _, err := stream.Recv(); status.Code(err) != codes.Unavailable {
		t.Fatalf("Recv() after Shutdown: got %v, want Unavailable", err)
	}
}

// Zamkniecie strumienia przez klienta zwalnia subskrypcje.
func TestClosedStreamReleasesSubscription(t *testing.T) {
	br, bus, client := startServer(t)
	accVal := dbcGen.Messages().SafeState_AccVal.ID
	inject(bus, accVal, 1)

	ctx, cancel := context.WithCancel(context.Background())
	stream, err := client.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	add(t, stream, []uint32{accVal})
	expectFrame(t, stream, accVal, 1)
	if got := br.Stats().Subscribers; got != 1 {
		t.Fatalf("Subscribers = %d, want 1", got)
	}

	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for br.Stats().Subscribers != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("Subscribers = %d after the client closed, want 0", br.Stats().Subscribers)
		}
		time.Sleep(time.Millisecond)
	}
}

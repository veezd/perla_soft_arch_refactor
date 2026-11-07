package shell

import (
	"sync/atomic"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/grpcserve"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"

	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

// subscriberBuffer to pojemnosc kolejki kazdego subskrybenta Subscribe (architecture.md 5.2).
// Gdy pelna, stany sa scalane (wygrywa najnowszy per rodzaj), zdarzenia gubione i liczone.
const subscriberBuffer = 256

// NewBroker tworzy cache + rozsylanie stanow: kazdy rodzaj poza FAULT_EVENT ma cache
// ostatniej wartosci, FAULT_EVENT to strumien zdarzen bez cache.
func NewBroker() *grpcserve.Broker[stateGrpc.Kind, *stateGrpc.StateUpdate] {
	return grpcserve.NewBroker[stateGrpc.Kind, *stateGrpc.StateUpdate](grpcserve.BrokerOptions[stateGrpc.Kind]{
		Buffer: subscriberBuffer,
		Cached: func(k stateGrpc.Kind) bool { return k != stateGrpc.Kind_KIND_FAULT_EVENT },
	})
}

// Server implementuje VehicleStateService na brokerze.
type Server struct {
	stateGrpc.UnimplementedVehicleStateServiceServer

	broker      *grpcserve.Broker[stateGrpc.Kind, *stateGrpc.StateUpdate]
	subscribers *status.Gauge
	count       atomic.Int64
}

// NewServer tworzy serwer; subscribers (moze byc nil) to gauge liczby aktywnych strumieni.
func NewServer(broker *grpcserve.Broker[stateGrpc.Kind, *stateGrpc.StateUpdate], subscribers *status.Gauge) *Server {
	return &Server{broker: broker, subscribers: subscribers}
}

// Subscribe wysyla najpierw ostatnie wartosci z cache zadanych rodzajow (puste kinds = wszystkie
// rodzaje), potem zmiany na zywo, az klient sie rozlaczy albo serwer sie zatrzyma.
func (s *Server) Subscribe(req *stateGrpc.SubscribeRequest, stream stateGrpc.VehicleStateService_SubscribeServer) error {
	for _, k := range req.GetKinds() {
		if _, known := stateGrpc.Kind_name[int32(k)]; !known || k == stateGrpc.Kind_KIND_UNSPECIFIED {
			return grpcstatus.Errorf(codes.InvalidArgument, "unknown kind %d", int32(k))
		}
	}

	ch, cancel := s.broker.Subscribe(req.GetKinds())
	defer cancel()
	s.track(1)
	defer s.track(-1)

	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return nil
		case u, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.Send(u); err != nil {
				return err
			}
		}
	}
}

func (s *Server) track(delta int64) {
	n := s.count.Add(delta)
	if s.subscribers != nil {
		s.subscribers.Set(float64(n))
	}
}

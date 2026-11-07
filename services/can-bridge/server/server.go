package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/codec"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"go.einride.tech/can"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// Gorny limit czasu zapisu jednej ramki, gdy klient nie podal krotszego deadline'u.
const transmitTimeout = time.Second

type Transmitter interface {
	Transmit(ctx context.Context, f can.Frame) error
}

type CanBridgeServer struct {
	canGrpc.UnimplementedCanBridgeServiceServer
	codec  *codec.Codec
	tx     Transmitter
	broker *broker

	transmitted atomic.Uint64
}

// Stats to migawka liczb dla status reportera.
type Stats struct {
	Subscribers int    // aktywne strumienie Subscribe
	Transmitted uint64 // ramki zapisane na magistrale przez Transmit
	Dropped     uint64 // ramki zgubione dla wolnych subskrybentow (suma, rosnaca)
}

func (s *CanBridgeServer) Stats() Stats {
	b := s.broker.stats()
	return Stats{Subscribers: b.Subscribers, Transmitted: s.transmitted.Load(), Dropped: b.Dropped}
}

func NewServer(c *codec.Codec, tx Transmitter) *CanBridgeServer {
	return &CanBridgeServer{codec: c, tx: tx, broker: newBroker(c.Len())}
}

// Publish zapamietuje ramke jako ostatnia znana dla jej zrodla i przekazuje ja klientom,
// ktorzy subskrybuja to ID z tego zrodla. Nie blokuje.
func (s *CanBridgeServer) Publish(f *canGrpc.Frame, source canGrpc.FrameSource) {
	s.broker.publish(f, source)
}

// Shutdown konczy aktywne strumienie Subscribe. Wywolac przed grpc.Server.GracefulStop.
func (s *CanBridgeServer) Shutdown() {
	s.broker.close()
}

func (s *CanBridgeServer) Subscribe(stream canGrpc.CanBridgeService_SubscribeServer) error {
	ctx := stream.Context()
	sub := s.broker.add(peerAddr(ctx))
	defer s.broker.remove(sub)

	slog.Info("subscriber connected", "peer", sub.peer)
	defer func() {
		slog.Info("subscriber disconnected", "peer", sub.peer, "dropped_total", sub.dropped.Load())
	}()

	recvErr := make(chan error, 1)
	go func() { recvErr <- s.handleRequests(stream, sub) }()

	for {
		select {
		case resp := <-sub.frames:
			if err := stream.Send(resp); err != nil {
				return err
			}
		case err := <-recvErr:
			if err != nil {
				return err
			}
			recvErr = nil // klient zamknal strone wysylajaca, dalej dostaje ramki
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-s.broker.done:
			return status.Error(codes.Unavailable, "can-bridge is shutting down")
		}
	}
}

func (s *CanBridgeServer) handleRequests(stream canGrpc.CanBridgeService_SubscribeServer, sub *subscriber) error {
	for {
		req, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}

		switch action := req.GetAction().(type) {
		case *canGrpc.SubscribeRequest_Add:
			sources := sourcesMask(action.Add.GetSources())
			// puste ids = wszystkie wiadomosci z DBC
			if len(action.Add.GetIds()) == 0 {
				s.broker.subscribe(sub, s.codec.IDs(), sources)
				slog.Debug("subscribed", "peer", sub.peer, "ids", "all", "sources", sources)
				continue
			}
			var known, unknown []uint32
			for _, id := range action.Add.GetIds() {
				if s.codec.Known(id) {
					known = append(known, id)
				} else {
					unknown = append(unknown, id)
				}
			}
			if len(unknown) > 0 {
				slog.Warn("ignoring subscription to frame ids not in DBC", "peer", sub.peer, "ids", hexIDs(unknown))
			}
			s.broker.subscribe(sub, known, sources)
			slog.Debug("subscribed", "peer", sub.peer, "ids", hexIDs(known), "sources", sources)
		case *canGrpc.SubscribeRequest_Remove:
			s.broker.unsubscribe(sub, action.Remove.GetIds())
			slog.Debug("unsubscribed", "peer", sub.peer, "ids", hexIDs(action.Remove.GetIds()))
		default:
			slog.Warn("ignoring subscribe request without action", "peer", sub.peer)
		}
	}
}

func (s *CanBridgeServer) Transmit(ctx context.Context, req *canGrpc.TransmitRequest) (*canGrpc.TransmitResponse, error) {
	f, err := s.codec.Encode(req.GetFrame())
	if err != nil {
		slog.Warn("rejected transmit request", "peer", peerAddr(ctx), "err", err)
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	ctx, cancel := context.WithTimeout(ctx, transmitTimeout)
	defer cancel()
	if err := s.tx.Transmit(ctx, f); err != nil {
		slog.Error("transmit failed", "peer", peerAddr(ctx), "frame", f.String(), "err", err)
		return nil, status.Errorf(codes.Unavailable, "transmit frame 0x%X: %v", f.ID, err)
	}
	s.transmitted.Add(1)
	return &canGrpc.TransmitResponse{}, nil
}

func peerAddr(ctx context.Context) string {
	if p, ok := peer.FromContext(ctx); ok {
		return p.Addr.String()
	}
	return "unknown"
}

func hexIDs(ids []uint32) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprintf("0x%X", id)
	}
	return strings.Join(parts, ",")
}

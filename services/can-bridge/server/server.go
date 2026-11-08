// Package server to adapter gRPC can.v1.CanBridgeService nad bridge.Bridge: obsluga
// strumienia Subscribe, mapowanie bledow Transmit na kody gRPC i logi klientow.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal/bridge"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

type CanBridgeServer struct {
	canGrpc.UnimplementedCanBridgeServiceServer
	bridge *bridge.Bridge
}

func NewServer(b *bridge.Bridge) *CanBridgeServer {
	return &CanBridgeServer{bridge: b}
}

func (s *CanBridgeServer) Subscribe(stream canGrpc.CanBridgeService_SubscribeServer) error {
	ctx := stream.Context()
	peer := peerAddr(ctx)
	sub := s.bridge.Subscribe(peer)
	defer sub.Close()

	slog.Info("subscriber connected", "peer", peer)
	defer func() {
		slog.Info("subscriber disconnected", "peer", peer, "dropped_total", sub.Dropped())
	}()

	recvErr := make(chan error, 1)
	go func() { recvErr <- handleRequests(stream, sub, peer) }()

	for {
		select {
		case resp := <-sub.Frames():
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
		case <-s.bridge.Done():
			return status.Error(codes.Unavailable, "can-bridge is shutting down")
		}
	}
}

func handleRequests(stream canGrpc.CanBridgeService_SubscribeServer, sub *bridge.Subscription, peer string) error {
	debug := slog.Default().Enabled(stream.Context(), slog.LevelDebug)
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
			ids, sources := action.Add.GetIds(), action.Add.GetSources()
			if unknown := sub.Add(ids, sources); len(unknown) > 0 {
				slog.Warn("ignoring subscription to frame ids not in DBC", "peer", peer, "ids", hexIDs(unknown))
			}
			if debug {
				slog.Debug("subscribed", "peer", peer, "ids", idsForLog(ids), "sources", sources)
			}
		case *canGrpc.SubscribeRequest_Remove:
			sub.Remove(action.Remove.GetIds())
			if debug {
				slog.Debug("unsubscribed", "peer", peer, "ids", hexIDs(action.Remove.GetIds()))
			}
		default:
			slog.Warn("ignoring subscribe request without action", "peer", peer)
		}
	}
}

func (s *CanBridgeServer) Transmit(ctx context.Context, req *canGrpc.TransmitRequest) (*canGrpc.TransmitResponse, error) {
	f, err := s.bridge.Transmit(ctx, req.GetFrame())
	if errors.Is(err, bridge.ErrInvalidFrame) {
		slog.Warn("rejected transmit request", "peer", peerAddr(ctx), "err", err)
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err != nil {
		slog.Error("transmit failed", "peer", peerAddr(ctx), "frame", f.String(), "err", err)
		return nil, status.Errorf(codes.Unavailable, "transmit frame 0x%X: %v", f.ID, err)
	}
	return &canGrpc.TransmitResponse{}, nil
}

func peerAddr(ctx context.Context) string {
	if p, ok := peer.FromContext(ctx); ok {
		return p.Addr.String()
	}
	return "unknown"
}

func idsForLog(ids []uint32) string {
	if len(ids) == 0 {
		return "all"
	}
	return hexIDs(ids)
}

func hexIDs(ids []uint32) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprintf("0x%X", id)
	}
	return strings.Join(parts, ",")
}

package server

import (
	"slices"
	"sync"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
)

type CanBridgeServer struct {
	canGrpc.UnimplementedCanBridgeServer
	incomingData <-chan *canGrpc.DecodedFrame
	mu           sync.Mutex
}

func (s *CanBridgeServer) SubscribeTo(subs *canGrpc.Subscribe, stream canGrpc.CanBridge_SubscribeToServer) error {
	for mess := range s.incomingData {
		if slices.Contains(subs.FrameIds, mess.FrameId) {
			if err := stream.Send(mess); err != nil {
				return err
			}
		}
	}
	return nil
}

func NewServer(inputCh <-chan *canGrpc.DecodedFrame) *CanBridgeServer {
	s := &CanBridgeServer{incomingData: inputCh}
	return s
}

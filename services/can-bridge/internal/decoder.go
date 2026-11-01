package internal

import (
	"fmt"

	dbcGen "github.com/Eko-Energia/Perla-main/services/can-bridge/internal/can-dbc-gen"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1" // generowany pakiet GPRC

	"go.einride.tech/can"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func HandleDecoding(sourceCh <-chan can.Frame, outputCh chan<- *canGrpc.DecodedFrame) {

	for frame := range sourceCh {
		var decodedFrame *canGrpc.DecodedFrame = decodeFrame(frame)
		if decodedFrame != nil {
			fmt.Println(decodedFrame)
			outputCh <- decodedFrame
		}
	}
}

func decodeFrame(canFrame can.Frame) *canGrpc.DecodedFrame {
	mess, err := dbcGen.Messages().UnmarshalFrame(canFrame)

	if err != nil {
		fmt.Println("Error occured: ", err)
		return nil
	}

	dess := mess.Descriptor()
	signals := make([]*canGrpc.Signal, 0, len(dess.Signals))

	for _, sig := range dess.Signals {
		signals = append(signals, &canGrpc.Signal{
			Name:  sig.Name,
			Value: sig.UnmarshalPhysical(canFrame.Data),
			Unit:  sig.Unit,
		})
	}

	return &canGrpc.DecodedFrame{
		FrameId:   canFrame.ID,
		RawData:   canFrame.Data[:],
		Name:      dess.Name,
		Signals:   signals,
		Timestamp: timestamppb.Now(),
	}
}

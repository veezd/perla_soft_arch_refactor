package main

import (
	"flag"
	"fmt"
	"net"

	"github.com/Eko-Energia/Perla-main/services/can-bridge/internal"
	"github.com/Eko-Energia/Perla-main/services/can-bridge/server"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"go.einride.tech/can"
	"google.golang.org/grpc"
)

func main() {
	var ifName *string = flag.String("i", "vcan0", "Interface name (can*,vcan*)")
	flag.Parse()

	rawFramesCh := make(chan can.Frame)        // kanal z surowymi ramkami can-handler -> frame-decoder
	go internal.HandleCan(ifName, rawFramesCh) // utrzymuje polaczenie z can'em i przekazuje dalej surowe ramki do obrobki

	grpcOutputCh := make(chan *canGrpc.DecodedFrame)
	go internal.HandleDecoding(rawFramesCh, grpcOutputCh)

	lis, err := net.Listen("tcp", "localhost:50051")
	if err != nil {
		fmt.Println(err)
		panic("failed to listen on port 50051")
	}

	grpcServer := grpc.NewServer()
	canGrpc.RegisterCanBridgeServer(grpcServer, server.NewServer(grpcOutputCh))
	grpcServer.Serve(lis)
	select {}
}

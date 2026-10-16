package main

import (
	handler "can-bridge/internal/can-handler"
	decoder "can-bridge/internal/frame-decoder"
	"flag"

	"go.einride.tech/can"
)

func main() {
	var ifName *string = flag.String("i", "vcan0", "Interface name (can*,vcan*)")
	flag.Parse()

	rawFramesCh := make(chan can.Frame)       // kanal z surowymi ramkami can-handler -> frame-decoder
	go handler.HandleCan(ifName, rawFramesCh) // utrzymuje polaczenie z can'em i przekazuje dalej surowe ramki do obrobki
	grpcOutputCh := make(chan db.CanFrame)
	go decoder.DecodeFrames(rawFramesCh)

	select {}
}

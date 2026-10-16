package canHandler

import (
	"context"
	"fmt"
	"log"
	"net"

	"go.einride.tech/can"
	"go.einride.tech/can/pkg/socketcan"
)

func HandleCan(ifName *string, rawFramesCh chan can.Frame) {
	var canConnection net.Conn = getConnection(ifName)
	defer canConnection.Close()

	beginReceiving(canConnection, rawFramesCh)
}

func beginReceiving(connection net.Conn, frameChan chan<- can.Frame) {

	var rx *socketcan.Receiver = socketcan.NewReceiver(connection)

	for rx.Receive() {
		frame := rx.Frame()
		frameChan <- frame
	}

	if err := rx.Err(); err != nil {
		log.Printf("CAN error: %v", err)
	}

}

func getConnection(ifName *string) net.Conn {

	ctx := context.Background() // tu trzeba poczytac
	conn, err := socketcan.DialContext(ctx, "can", *ifName)

	if err != nil {
		log.Fatalf("Failed to connect with %s: %v", *ifName, err)
	}
	fmt.Printf("Succesfully connected to: %s\n", *ifName)

	return conn
}

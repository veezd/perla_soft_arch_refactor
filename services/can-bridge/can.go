package can_bridge

import (
	"context"
	"fmt"
	"log"

	"go.einride.tech/can/pkg/socketcan"
)

func handleCan(ifName *string, can_channel chan string) {

}
func connectCan(ifName *string) {

	ctx := context.Background()
	conn, err := socketcan.DialContext(ctx, "can", *ifName)

	if err != nil {
		log.Fatalf("Failed to connect with %s: %v", *ifName, err)
	}
	defer conn.Close()

	fmt.Printf("Succesfully connected to: %s\n", *ifName)

}

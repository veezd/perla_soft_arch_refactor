package can_bridge

import (
	"flag"
)

func main() {
	var ifName *string = flag.String("i", "vcan0", "Interface name (can*,vcan*)")
	flag.Parse()

	can_channel := make(chan string)

	go handleCan(ifName, can_channel)

	/*
		ctx := context.Background()
		conn, err := socketcan.DialContext(ctx, "can", *ifName)

		if err != nil {
			log.Fatalf("Failed to connect with %s: %v", *ifName, err)
		}
		defer conn.Close()

		fmt.Printf("Succesfully connected to: %s\n", *ifName)

		var rx *socketcan.Receiver = socketcan.NewReceiver(conn)

		for rx.Receive() {
			mess, err := candb.Messages().UnmarshalFrame(rx.Frame())

			if err != nil {
				continue // ignoruje bledy naraze
			}

			dess := mess.Descriptor()
			fmt.Printf("ID: 0x%X  name: %s\n", dess.ID, dess.Name)

			for _, sig := range dess.Signals {
				value := sig.UnmarshalPhysical(rx.Frame().Data)
				fmt.Printf("  %s : %g : %s\n", sig.Name, value, sig.Unit)
			}
		}

		if err := rx.Err(); err != nil {
			log.Fatalf("Błąd podczas odczytu z CAN: %v", err)
		}*/

}

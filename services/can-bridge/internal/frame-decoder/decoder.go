package frameDecoder

import (
	db "can-bridge/internal/can-dbc-gen"
	"fmt"
	"time"

	"go.einride.tech/can"
)

type decodedFrame struct {
	name          string
	signals_names []string
	signal_vals   []float64
	units         []string
	timestamp     time.Time
}

func DecodeFrames(sourceCh chan can.Frame) {
	for frame := range sourceCh {
		mess, err := db.Messages().UnmarshalFrame(frame)

		if err != nil {
			continue // ignoruje bledy naraze
		}

		fmt.Println(mess)
		/*
			dess := mess.Descriptor()
			fmt.Printf("ID: 0x%X  name: %s\n", dess.ID, dess.Name)

			for _, sig := range dess.Signals {
				value := sig.UnmarshalPhysical(frame.Data)
				fmt.Printf("  %s : %g : %s\n", sig.Name, value, sig.Unit)
			}
		*/
	}
}

package canbus

import (
	"encoding/binary"
	"testing"

	"go.einride.tech/can"
	"golang.org/x/sys/unix"
)

func rawFrame(id uint32, length uint8, data ...byte) []byte {
	b := make([]byte, unix.CAN_MTU)
	binary.NativeEndian.PutUint32(b[0:4], id)
	b[4] = length
	copy(b[8:], data)
	return b
}

func TestParseFrame(t *testing.T) {
	tests := []struct {
		name string
		raw  []byte
		want can.Frame
		ok   bool
	}{
		{
			name: "standard",
			raw:  rawFrame(0x3E1, 3, 1, 2, 3),
			want: can.Frame{ID: 0x3E1, Length: 3, Data: can.Data{1, 2, 3}},
			ok:   true,
		},
		{
			name: "extended",
			raw:  rawFrame(unix.CAN_EFF_FLAG|0x18FF50E5, 8, 1, 2, 3, 4, 5, 6, 7, 8),
			want: can.Frame{ID: 0x18FF50E5, IsExtended: true, Length: 8, Data: can.Data{1, 2, 3, 4, 5, 6, 7, 8}},
			ok:   true,
		},
		{
			name: "remote",
			raw:  rawFrame(unix.CAN_RTR_FLAG|0x40, 0),
			want: can.Frame{ID: 0x40, IsRemote: true},
			ok:   true,
		},
		{name: "error frame", raw: rawFrame(unix.CAN_ERR_FLAG|0x4, 8)},
		{name: "bad length", raw: rawFrame(0x40, 9)},
		{name: "short read", raw: rawFrame(0x40, 1)[:8]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseFrame(tt.raw)
			if ok != tt.ok || got != tt.want {
				t.Fatalf("parseFrame() = %v, %t; want %v, %t", got, ok, tt.want, tt.ok)
			}
		})
	}
}

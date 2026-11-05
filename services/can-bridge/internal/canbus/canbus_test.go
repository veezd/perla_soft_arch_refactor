package canbus

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"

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

// Receive podaje czas CLOCK_MONOTONIC zdjety w chwili odbioru, zeby konsumenci liczyli
// wiek ramki wzgledem wlasnego zegara. Wymaga interfejsu vcan0 (scripts/can.sh up vcan0).
func TestReceiveMonotonicTime(t *testing.T) {
	const ifName = "vcan0"
	if _, err := net.InterfaceByName(ifName); err != nil {
		t.Skipf("%s not available: %v", ifName, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bus, err := Open(ctx, ifName)
	if err != nil {
		t.Skipf("cannot open %s: %v", ifName, err)
	}
	defer bus.Close()

	type got struct {
		id   uint32
		mono int64
	}
	received := make(chan got, 16)
	go bus.Receive(ctx, func(f can.Frame, _ time.Time, mono int64, _ bool) {
		select {
		case received <- got{f.ID, mono}:
		default:
		}
	})

	const id = 0x5A5
	before := monotonicNs(t)
	deadline := time.After(3 * time.Second)
	for {
		if err := bus.Transmit(ctx, can.Frame{ID: id, Length: 1}); err != nil {
			t.Fatal(err)
		}
		select {
		case g := <-received:
			if g.id != id {
				continue
			}
			after := monotonicNs(t)
			if g.mono < before || g.mono > after {
				t.Fatalf("mono = %d, want within [%d, %d]", g.mono, before, after)
			}
			return
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			t.Fatal("no frame received on " + ifName)
		}
	}
}

func monotonicNs(t *testing.T) int64 {
	t.Helper()
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		t.Fatal(err)
	}
	return ts.Nano()
}

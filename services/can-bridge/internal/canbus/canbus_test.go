package canbus

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"
	"unsafe"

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

	received := make(chan Received, 16)
	go bus.Receive(ctx, func(r Received) {
		select {
		case received <- r:
		default:
		}
	}, nil)

	const id = 0x5A5
	before := monotonicNs(t)
	wallBefore := time.Now()
	deadline := time.After(3 * time.Second)
	for {
		if err := bus.Transmit(ctx, can.Frame{ID: id, Length: 1}); err != nil {
			t.Fatal(err)
		}
		select {
		case g := <-received:
			if g.Frame.ID != id {
				continue
			}
			after := monotonicNs(t)
			if g.MonoNs < before || g.MonoNs > after {
				t.Fatalf("mono = %d, want within [%d, %d]", g.MonoNs, before, after)
			}
			if g.Wall.Before(wallBefore) || g.Wall.After(time.Now()) {
				t.Fatalf("wall = %v, want between %v and now", g.Wall, wallBefore)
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

// Na cichej magistrali Receive nadal oddaje sterowanie co najwyzej co ReadTimeout,
// zeby watchdog widzial zywa petle odbioru (zadanie 07).
func TestReceiveTicksOnSilentBus(t *testing.T) {
	const ifName = "vcan0"
	if _, err := net.InterfaceByName(ifName); err != nil {
		t.Skipf("%s not available: %v", ifName, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus, err := Open(ctx, ifName)
	if err != nil {
		t.Skipf("cannot open %s: %v", ifName, err)
	}
	defer bus.Close()

	ticks := make(chan time.Time, 8)
	done := make(chan error, 1)
	go func() {
		done <- bus.Receive(ctx, func(Received) {}, func() { ticks <- time.Now() })
	}()

	var first time.Time
	for i := range 2 {
		select {
		case at := <-ticks:
			if i == 0 {
				first = at
			} else if gap := at.Sub(first); gap > 2*ReadTimeout {
				t.Fatalf("gap between ticks = %v, want about %v", gap, ReadTimeout)
			}
		case <-time.After(3 * ReadTimeout):
			t.Fatalf("tick %d did not arrive within %v on a silent bus", i+1, 3*ReadTimeout)
		}
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Receive after cancel = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Receive did not return after cancel")
	}
}

// Anulowanie ctx tuz przed kolejnym odczytem (Close gniazda z AfterFunc) nie jest bledem
// odbioru, takze wtedy, gdy ustawienie deadline'u trafi na juz zamkniete gniazdo.
func TestReceiveCancelIsNeverAnError(t *testing.T) {
	const ifName = "vcan0"
	if _, err := net.InterfaceByName(ifName); err != nil {
		t.Skipf("%s not available: %v", ifName, err)
	}
	for i := range 200 {
		ctx, cancel := context.WithCancel(context.Background())
		bus, err := Open(ctx, ifName)
		if err != nil {
			cancel()
			t.Skipf("cannot open %s: %v", ifName, err)
		}
		cancel()
		if err := bus.Receive(ctx, func(Received) {}, nil); err != nil {
			bus.Close()
			t.Fatalf("iteration %d: Receive after cancel = %v, want nil", i, err)
		}
		bus.Close()
	}
}

// cmsg buduje dane pomocnicze recvmsg z jednym komunikatem (level, typ) i 4 bajtami danych.
func cmsg(level, typ int32, value uint32) []byte {
	b := make([]byte, unix.CmsgSpace(4))
	h := (*unix.Cmsghdr)(unsafe.Pointer(&b[0]))
	h.Level = level
	h.Type = typ
	h.SetLen(unix.CmsgLen(4))
	binary.NativeEndian.PutUint32(b[unix.CmsgLen(0):], value)
	return b
}

func TestParseDropCount(t *testing.T) {
	ovfl := cmsg(unix.SOL_SOCKET, unix.SO_RXQ_OVFL, 7)
	tests := []struct {
		name string
		oob  []byte
		want uint32
		ok   bool
	}{
		{name: "rxq overflow", oob: ovfl, want: 7, ok: true},
		{name: "other cmsg type", oob: cmsg(unix.SOL_SOCKET, unix.SCM_RIGHTS, 7)},
		{name: "empty", oob: nil},
		{name: "truncated", oob: ovfl[:unix.CmsgLen(0)-1]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseDropCount(tt.oob)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("parseDropCount() = %d, %t; want %d, %t", got, ok, tt.want, tt.ok)
			}
		})
	}
}

// Po pierwszej zgubionej ramce kernel dolacza cmsg do kazdej kolejnej, wiec parsowanie jest
// na goracej sciezce dokladnie wtedy, gdy petla odbioru nie nadaza: nie moze alokowac.
func TestParseDropCountDoesNotAllocate(t *testing.T) {
	oob := cmsg(unix.SOL_SOCKET, unix.SO_RXQ_OVFL, 7)
	allocs := testing.AllocsPerRun(100, func() {
		if n, ok := parseDropCount(oob); !ok || n != 7 {
			t.Fatalf("parseDropCount() = %d, %t", n, ok)
		}
	})
	if allocs != 0 {
		t.Fatalf("parseDropCount allocations = %v, want 0", allocs)
	}
}

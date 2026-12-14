// Package canbus utrzymuje polaczenie SocketCAN: odbior ramek i nadawanie.
package canbus

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"go.einride.tech/can"
	"go.einride.tech/can/pkg/socketcan"
	"golang.org/x/sys/unix"
)

// Bus uzywa osobnych gniazd do odbioru i nadawania. Dzieki loopbackowi SocketCAN gniazdo rx
// widzi tez ramki nadane z tego hosta (przez gniazdo tx albo inne procesy) i kernel oznacza
// je flaga MSG_DONTROUTE, wiec Receive potrafi odroznic ramki lokalne od ramek z magistrali.
// Gniazdo rx jest wlasne, bo socketcan z einride nie udostepnia flag recvmsg.
type Bus struct {
	rx     *os.File
	rxConn syscall.RawConn

	txConn net.Conn
	txMu   sync.Mutex // Transmitter ustawia write deadline na wspolnym gniezdzie
	tx     *socketcan.Transmitter

	kernelDropped atomic.Uint64 // ostatnia wartosc SO_RXQ_OVFL z gniazda rx (suma od otwarcia)
}

// Received to ramka odczytana z gniazda rx razem z chwila i pochodzeniem odbioru.
type Received struct {
	Frame  can.Frame
	Wall   time.Time // czas scienny zdjety zaraz po recvmsg (Frame.timestamp)
	MonoNs int64     // CLOCK_MONOTONIC zdjety zaraz po recvmsg (Frame.received_mono_ns)
	Local  bool      // ramka nadana z tego hosta (MSG_DONTROUTE)
}

func Open(ctx context.Context, ifName string) (*Bus, error) {
	rx, err := openRaw(ifName)
	if err != nil {
		return nil, fmt.Errorf("open rx socket on %s: %w", ifName, err)
	}
	rxConn, err := rx.SyscallConn()
	if err != nil {
		rx.Close()
		return nil, fmt.Errorf("open rx socket on %s: %w", ifName, err)
	}
	txConn, err := socketcan.DialContext(ctx, "can", ifName)
	if err != nil {
		rx.Close()
		return nil, fmt.Errorf("open tx socket on %s: %w", ifName, err)
	}
	return &Bus{rx: rx, rxConn: rxConn, txConn: txConn, tx: socketcan.NewTransmitter(txConn)}, nil
}

func openRaw(ifName string) (*os.File, error) {
	// ifName musi byc aktywnym na urzadzeniu interfejsem (sprawdz "ip link")
	ifi, err := net.InterfaceByName(ifName)
	if err != nil {
		return nil, err
	}

	// nieblokujace gniazdo, zeby os.File podpial je pod poller Go i Close odblokowal odczyt
	fd, err := unix.Socket(unix.AF_CAN, unix.SOCK_RAW|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.CAN_RAW)
	// AF_CAN okresla ze gniazdo bedzie pracowac z CAN'em
	// SOCK_RAW czyste bity z magistrali typu 123#BEE1
	// SOCK_NONBLOCK nie blokowanie wątku gdy nie ma ramek / przepelni sie bufor nadawczy
	// SOCK_CLOEXEC potomne procesy dziedziczą deskryptory rodzica, dziecko mogloby sie laczyc z CAN'em, ta flaga temu zapobiega.
	// W tym przypadku flaga raczej nie obowiazkowa.
	if err != nil {
		return nil, fmt.Errorf("socket: %w", err)
	}

	// Kernel dopisuje do kazdej wiadomosci licznik ramek zgubionych przez pelny bufor gniazda
	// (cmsg pojawia sie dopiero po pierwszej zgubionej ramce), dzieki temu straty sa widoczne.
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RXQ_OVFL, 1); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("setsockopt SO_RXQ_OVFL: %w", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrCAN{Ifindex: ifi.Index}); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("bind: %w", err)
	}
	return os.NewFile(uintptr(fd), "can-rx:"+ifName), nil
}

// ReadTimeout to najdluzszy czas, po ktorym Receive oddaje sterowanie na cichej magistrali.
const ReadTimeout = time.Second

// Receive blokuje i wywoluje handle dla kazdej odebranej ramki az do anulowania ctx
// (zwraca nil) albo bledu gniazda, np. interfejs down (zwraca blad). Czas scienny
// i CLOCK_MONOTONIC sa zdejmowane zaraz po Recvmsg. Gdy przez ReadTimeout nie przyjdzie
// zadna ramka, wywolywane jest onIdle (moze byc nil), dzieki czemu petla odbioru jest
// widocznie zywa takze na cichej magistrali (watchdog).
func (b *Bus) Receive(ctx context.Context, handle func(Received), onIdle func()) error {
	stop := context.AfterFunc(ctx, func() { b.rx.Close() }) // odblokowuje Read
	defer stop()

	buf := make([]byte, unix.CAN_MTU)
	oob := make([]byte, unix.CmsgSpace(4)) // jeden cmsg SO_RXQ_OVFL (uint32)
	for {
		var n, oobn, flags int
		var recvErr error
		var wall time.Time
		var mono unix.Timespec
		var monoErr error
		if err := b.rx.SetReadDeadline(time.Now().Add(ReadTimeout)); err != nil {
			if ctx.Err() != nil {
				return nil // gniazdo zamkniete przez AfterFunc po anulowaniu
			}
			return fmt.Errorf("set read deadline: %w", err)
		}
		err := b.rxConn.Read(func(fd uintptr) bool {
			n, oobn, flags, _, recvErr = unix.Recvmsg(int(fd), buf, oob, 0)
			if errors.Is(recvErr, unix.EAGAIN) {
				return false
			}
			// zaraz po Recvmsg, zeby czasy jak najmniej odbiegaly od chwili odbioru
			monoErr = unix.ClockGettime(unix.CLOCK_MONOTONIC, &mono)
			wall = time.Now()
			return true
		})
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			if onIdle != nil {
				onIdle()
			}
			continue
		}
		if err == nil {
			err = recvErr
		}
		if err == nil {
			err = monoErr
		}
		if err != nil {
			return fmt.Errorf("receive: %w", err)
		}
		if oobn > 0 {
			if dropped, ok := parseDropCount(oob[:oobn]); ok {
				b.kernelDropped.Store(uint64(dropped))
			}
		}

		f, ok := parseFrame(buf[:n])
		if !ok {
			continue
		}
		handle(Received{Frame: f, Wall: wall, MonoNs: mono.Nano(), Local: flags&unix.MSG_DONTROUTE != 0})
	}
}

// KernelDropped zwraca liczbe ramek zgubionych przez kernel na gniezdzie rx od jego otwarcia
// (pelny bufor odbiorczy, np. gdy petla odbioru sie przyciela). Bezpieczne z wielu goroutine.
func (b *Bus) KernelDropped() uint64 { return b.kernelDropped.Load() }

// parseDropCount wyciaga licznik SO_RXQ_OVFL z danych pomocniczych recvmsg. Czyta naglowki
// cmsg w miejscu, bez alokacji: po pierwszej zgubionej ramce kernel dolacza ten cmsg do kazdej
// kolejnej wiadomosci, a wtedy petla odbioru juz nie nadaza.
func parseDropCount(oob []byte) (uint32, bool) {
	hdrLen := unix.CmsgLen(0)
	for len(oob) >= unix.SizeofCmsghdr {
		h := (*unix.Cmsghdr)(unsafe.Pointer(&oob[0]))
		msgLen := int(h.Len)
		if msgLen < hdrLen || msgLen > len(oob) {
			return 0, false // uszkodzony albo uciety naglowek
		}
		if h.Level == unix.SOL_SOCKET && h.Type == unix.SO_RXQ_OVFL && msgLen >= hdrLen+4 {
			return binary.NativeEndian.Uint32(oob[hdrLen : hdrLen+4]), true
		}
		next := unix.CmsgSpace(msgLen - hdrLen)
		if next > len(oob) {
			break
		}
		oob = oob[next:]
	}
	return 0, false
}

// parseFrame czyta struct can_frame z linux/can.h. Ramki bledow i niepoprawne sa pomijane
// (gniazdo nie ma ustawionego CAN_RAW_ERR_FILTER, wiec bledow i tak nie powinno byc).
func parseFrame(b []byte) (can.Frame, bool) {
	if len(b) != unix.CAN_MTU {
		return can.Frame{}, false
	}
	id := binary.NativeEndian.Uint32(b[0:4])
	length := b[4]
	if id&unix.CAN_ERR_FLAG != 0 || length > 8 {
		return can.Frame{}, false
	}

	f := can.Frame{
		IsExtended: id&unix.CAN_EFF_FLAG != 0,
		IsRemote:   id&unix.CAN_RTR_FLAG != 0,
		Length:     length,
	}
	if f.IsExtended {
		f.ID = id & unix.CAN_EFF_MASK
	} else {
		f.ID = id & unix.CAN_SFF_MASK
	}
	copy(f.Data[:], b[8:16])
	return f, true
}

// Transmit jest bezpieczny dla wielu goroutine. ctx powinien miec deadline,
// inaczej przy pelnej kolejce nadawczej (np. bus-off) zapis moze blokowac.
func (b *Bus) Transmit(ctx context.Context, f can.Frame) error {
	b.txMu.Lock()
	defer b.txMu.Unlock()
	return b.tx.TransmitFrame(ctx, f)
}

func (b *Bus) Close() error {
	return errors.Join(b.rx.Close(), b.txConn.Close())
}

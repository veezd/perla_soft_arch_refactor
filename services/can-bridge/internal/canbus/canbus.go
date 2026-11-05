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
	"syscall"
	"time"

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
	ifi, err := net.InterfaceByName(ifName)
	if err != nil {
		return nil, err
	}
	// nieblokujace gniazdo, zeby os.File podpial je pod poller Go i Close odblokowal odczyt
	fd, err := unix.Socket(unix.AF_CAN, unix.SOCK_RAW|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.CAN_RAW)
	if err != nil {
		return nil, fmt.Errorf("socket: %w", err)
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
// (zwraca nil) albo bledu gniazda, np. interfejs down (zwraca blad). local jest true
// dla ramek nadanych z tego hosta. receivedMonoNs to CLOCK_MONOTONIC zdjety zaraz po Recvmsg.
// Gdy przez ReadTimeout nie przyjdzie zadna ramka, wywolywane jest onIdle (moze byc nil),
// dzieki czemu petla odbioru jest widocznie zywa takze na cichej magistrali (watchdog).
func (b *Bus) Receive(ctx context.Context, handle func(f can.Frame, receivedAt time.Time, receivedMonoNs int64, local bool), onIdle func()) error {
	stop := context.AfterFunc(ctx, func() { b.rx.Close() }) // odblokowuje Read
	defer stop()

	buf := make([]byte, unix.CAN_MTU)
	for {
		var n, flags int
		var recvErr error
		var mono unix.Timespec
		var monoErr error
		if err := b.rx.SetReadDeadline(time.Now().Add(ReadTimeout)); err != nil {
			if ctx.Err() != nil {
				return nil // gniazdo zamkniete przez AfterFunc po anulowaniu
			}
			return fmt.Errorf("set read deadline: %w", err)
		}
		err := b.rxConn.Read(func(fd uintptr) bool {
			n, _, flags, _, recvErr = unix.Recvmsg(int(fd), buf, nil, 0)
			if errors.Is(recvErr, unix.EAGAIN) {
				return false
			}
			// zaraz po Recvmsg, zeby czas jak najmniej odbiegal od chwili odbioru
			monoErr = unix.ClockGettime(unix.CLOCK_MONOTONIC, &mono)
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

		f, ok := parseFrame(buf[:n])
		if !ok {
			continue
		}
		handle(f, time.Now(), mono.Nano(), flags&unix.MSG_DONTROUTE != 0)
	}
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

package main

// Prosty odbiornik ramek CAN przez SocketCAN (Linux).
//
// Uruchomienie:
//   go mod init candump-go
//   go get golang.org/x/sys/unix
//   go run . -i can0

import (
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"strings"
	"time"

	"go.einride.tech/can/pkg/socketcan"
	"golang.org/x/sys/unix"
)

// Rozmiar struct can_frame z <linux/can.h>:
//
//	u32 can_id; u8 len; u8 pad; u8 res0; u8 len8_dlc; u8 data[8];
const canFrameSize = 16

func main() {
	var ifName *string = flag.String("i", "vcan0", "Interface name (can*,vcan*)")
	flag.Parse()

	conn, err := socketcan.Dial("can", *ifName)

	if err != nil {
		log.Fatalf("Nie udało się połączyć z %s: %v", *ifName, err)
	}
	defer conn.Close()

	fmt.Printf("Udało się połączyć z interfejsem: %s\n", *ifName)

	var recv *socketcan.Receiver = socketcan.NewReceiver(conn)

	for recv.Receive() {

		for recv.Receive() {
			// Pobieramy odczytaną ramkę
			frame := recv.Frame()

			// Wypisujemy dane w czytelnym formacie (Hex dla ID i danych)

			// Używamy frame.Length (DLC), aby wyświetlić tylko faktycznie przesłane bajty
			fmt.Printf("ID: 0x%03X | DLC: %d | Data: %X\n", frame.ID, frame.Length, frame.Data[:frame.Length])
		}

		// 5. Po wyjściu z pętli (np. po zamknięciu połączenia) sprawdzamy, czy wystąpił błąd
		if err := recv.Err(); err != nil {
			log.Fatalf("Błąd podczas odczytu z CAN: %v", err)
		}
	}

	/*
		// Indeks interfejsu potrzebny do bind()
		iface, err := net.InterfaceByName(*ifName)
		if err != nil {
			log.Fatalf("nie znaleziono interfejsu %s: %v", *ifName, err)
		}

		// Surowe gniazdo CAN
		fd, err := unix.Socket(unix.AF_CAN, unix.SOCK_RAW, unix.CAN_RAW)
		if err != nil {
			log.Fatalf("socket: %v", err)
		}
		defer unix.Close(fd)

		// Podpięcie gniazda do konkretnego interfejsu
		if err := unix.Bind(fd, &unix.SockaddrCAN{Ifindex: iface.Index}); err != nil {
			log.Fatalf("bind: %v", err)
		}

		fmt.Printf("Nasłuchuję na %s (Ctrl+C aby zakończyć)\n", *ifName)

		buf := make([]byte, canFrameSize)
		for {
			n, err := unix.Read(fd, buf)
			if err != nil {
				if err == unix.EINTR {
					continue
				}
				log.Fatalf("read: %v", err)
			}
			if n < canFrameSize {
				log.Printf("niepełna ramka (%d bajtów), pomijam", n)
				continue
			}
			printFrame(*ifName, buf)
		}*/
}

func printFrame(ifName string, buf []byte) {
	rawID := binary.NativeEndian.Uint32(buf[0:4]) // can_id ma kolejność bajtów hosta
	dlc := buf[4]
	if dlc > 8 {
		dlc = 8
	}
	data := buf[8 : 8+dlc]

	var id string
	switch {
	case rawID&unix.CAN_ERR_FLAG != 0:
		id = fmt.Sprintf("ERR %08X", rawID&unix.CAN_ERR_MASK)
	case rawID&unix.CAN_EFF_FLAG != 0: // ramka rozszerzona, 29-bitowe ID
		id = fmt.Sprintf("%08X", rawID&unix.CAN_EFF_MASK)
	default: // ramka standardowa, 11-bitowe ID
		id = fmt.Sprintf("%03X", rawID&unix.CAN_SFF_MASK)
	}

	var payload string
	if rawID&unix.CAN_RTR_FLAG != 0 {
		payload = "remote request"
	} else {
		parts := make([]string, len(data))
		for i, b := range data {
			parts[i] = fmt.Sprintf("%02X", b)
		}
		payload = strings.Join(parts, " ")
	}

	fmt.Printf("%s  %s  %8s  [%d]  %s\n",
		time.Now().Format("15:04:05.000"), ifName, id, dlc, payload)
}

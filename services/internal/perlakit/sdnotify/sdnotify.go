// Package sdnotify mowi systemd o stanie uslugi (Type=notify, WatchdogSec) przez surowy
// datagram na NOTIFY_SOCKET. Bez cgo i bez zaleznosci od go-systemd. Gdy NOTIFY_SOCKET
// nie jest ustawione (uruchomienie z terminala, testy), wszystko jest no-opem.
package sdnotify

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Ready zglasza gotowosc uslugi (READY=1).
func Ready() { send("READY=1") }

// Stopping zglasza rozpoczecie zamykania (STOPPING=1).
func Stopping() { send("STOPPING=1") }

// Status ustawia opis widoczny w `systemctl status` (STATUS=...).
func Status(s string) { send("STATUS=" + s) }

// Watchdog blokuje do anulowania ctx i co WATCHDOG_USEC/3 wysyla WATCHDOG=1, ale tylko gdy
// alive() zwroci true. Wywolywac w osobnej goroutynie: `go sdnotify.Watchdog(ctx, alive)`.
// alive jest odpytywane raz przed kazdym pingiem; powinno zwracac true, jesli glowna petla
// uslugi zrobila postep od poprzedniego pytania. Gdy petla stanie, pingi ustaja i systemd
// zrestartuje usluge. Bez WATCHDOG_USEC (albo dla innego WATCHDOG_PID) wraca od razu.
func Watchdog(ctx context.Context, alive func() bool) {
	interval, ok := watchdogInterval()
	if !ok {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if alive() {
				send("WATCHDOG=1")
			}
		}
	}
}

func watchdogInterval() (time.Duration, bool) {
	usec, err := strconv.ParseInt(os.Getenv("WATCHDOG_USEC"), 10, 64)
	if err != nil || usec <= 0 {
		return 0, false
	}
	// WATCHDOG_PID (jesli ustawione) wskazuje proces, ktory ma pingowac.
	if pid := os.Getenv("WATCHDOG_PID"); pid != "" && pid != strconv.Itoa(os.Getpid()) {
		return 0, false
	}
	d := time.Duration(usec) * time.Microsecond / 3
	if d <= 0 {
		return 0, false
	}
	return d, true
}

// send wysyla jeden datagram; bledy ignorujemy, bo powiadomienie nie moze polozyc uslugi.
func send(msg string) {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return
	}
	if strings.HasPrefix(path, "@") { // gniazdo abstrakcyjne
		path = "\x00" + path[1:]
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = conn.Write([]byte(msg))
}

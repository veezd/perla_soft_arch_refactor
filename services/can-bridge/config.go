package main

import (
	"errors"
	"fmt"
	"net"
	"strings"
)

// maxRequestBytes to gorny limit jednej wiadomosci od klienta gRPC. Pelna subskrypcja
// (kilkaset ID) i ramka Transmit maja ponizej 1 KiB; limit ogranicza (64x wzgledem domyslnych
// 4 MiB) prace na jedno zadanie, takze liste ID przetwarzana pod mutexem brokera.
const maxRequestBytes = 64 << 10

// maxIfNameLen to IFNAMSIZ - 1 z linux/if.h.
const maxIfNameLen = 15

// validateInterface sprawdza skladnie nazwy interfejsu jak kernel (dev_valid_name):
// 1..15 bajtow, nie "." ani "..", bez bialych znakow, '/' i ':'. Prefiks nie jest wymagany:
// w perla.yaml vcan* to wirtualny CAN, a kazda inna nazwa to prawdziwy adapter (np. slcan0).
// Obecnosc i typ interfejsu nie sa sprawdzane: brak adaptera przy starcie to blad wykonania
// (kod 1, systemd ponawia), a nie blad konfiguracji.
func validateInterface(name string) error {
	if name == "" {
		return errors.New("interface name is empty")
	}
	if len(name) > maxIfNameLen {
		return fmt.Errorf("interface name %q is longer than %d bytes", name, maxIfNameLen)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("interface name %q is not valid", name)
	}
	if strings.ContainsAny(name, " \t\n\v\f\r/:") {
		return fmt.Errorf("interface name %q contains whitespace, '/' or ':'", name)
	}
	return nil
}

// validateAddr sprawdza adres host:port jak vehicle-state (net.SplitHostPort; host moze byc
// pusty), a port przez net.LookupPort: liczba 1..65535 albo nazwa uslugi z /etc/services.
func validateAddr(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("address %q: %w", addr, err)
	}
	p, err := net.LookupPort("tcp", port)
	if err != nil || p < 1 {
		return fmt.Errorf("address %q: port must be 1..65535 or a known service name", addr)
	}
	return nil
}

// isLoopback mowi, czy adres nasluchu jest tylko lokalny (localhost albo adres IP loopback).
// Pusty host i inne nazwy hostow traktujemy jako nie-loopback.
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

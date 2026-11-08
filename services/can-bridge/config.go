package main

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// maxRequestBytes to gorny limit jednej wiadomosci od klienta gRPC. Pelna subskrypcja
// (kilkaset ID) i ramka Transmit maja ponizej 1 KiB; limit chroni petle odbioru przed
// przetwarzaniem ogromnych list ID pod mutexem brokera.
const maxRequestBytes = 64 << 10

// maxIfNameLen to IFNAMSIZ - 1 z linux/if.h.
const maxIfNameLen = 15

// validateInterface sprawdza nazwe interfejsu SocketCAN (can*, vcan*). Sama obecnosc
// interfejsu nie jest sprawdzana: brak adaptera przy starcie to blad wykonania (kod 1,
// systemd ponawia), a nie blad konfiguracji.
func validateInterface(name string) error {
	if name == "" {
		return errors.New("interface name is empty")
	}
	if len(name) > maxIfNameLen {
		return fmt.Errorf("interface name %q is longer than %d bytes", name, maxIfNameLen)
	}
	if strings.ContainsAny(name, " \t\n/:") {
		return fmt.Errorf("interface name %q contains whitespace, '/' or ':'", name)
	}
	if !strings.HasPrefix(name, "can") && !strings.HasPrefix(name, "vcan") {
		return fmt.Errorf("interface %q is not a SocketCAN interface (can*, vcan*)", name)
	}
	return nil
}

// validateAddr sprawdza adres host:port (host moze byc pusty, port 1..65535).
func validateAddr(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("address %q: %w", addr, err)
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("address %q: port must be a number in 1..65535", addr)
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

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

// maxIfNameLen to IFNAMSIZ, maksymalna długość nazwy interfejsu w bajtach na linuxie.
// 16 bajt zarezerwowany jest na znak konca linii \0.
const maxIfNameLen = 15

// validateInterface sprawdza poprawność składni nazwy interfejsu zgodnie z tym jak robi to kernel linuxa.
// Nie sprawdza obecności interfejsu, jedynie fizyczną możliwość wystąpenia takiej nazwy w systemie.
// Do lektury poczytać -> funkcja dev_valid_name w jądrze linux.
func validateInterface(name string) error {
	if name == "" {
		return errors.New("interface name is empty")
	}
	if len(name) > maxIfNameLen { // Funkcja len w Go akurat sprawdza długość stringa w bajtach.
		return fmt.Errorf("interface name [%s] is longer than %d bytes", name, maxIfNameLen)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("interface name [%s] is not valid", name)
	}
	if strings.ContainsAny(name, " \t\n\v\f\r/:") {
		return fmt.Errorf("interface name [%s] contains whitespace, '/' or ':'", name)
	}
	return nil
}

// validateAddr sprawdza czy podano poprawny adres w formacie "host:port" do połączenia przez TCP.
// Nie sprawdza czy adres jest wolny i możliwy do połączenia.
func validateAddr(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("address [%s]: %w", addr, err)
	}
	p, err := net.LookupPort("tcp", port)
	if err != nil || p < 1 {
		return fmt.Errorf("address [%s]: port must be 1..65535 or a known service name", addr)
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

package main

import "testing"

// perla.yaml: "vcan* is created as virtual CAN, anything else is a real adapter", wiec kazda
// skladniowo poprawna nazwa interfejsu Linuksa przechodzi (np. slcan0 z CANable). Czy interfejs
// istnieje i jest CAN, okazuje sie przy otwarciu gniazda (blad wykonania, kod 1).
func TestValidateInterface(t *testing.T) {
	for _, name := range []string{"can0", "vcan0", "can1", "slcan0", "car-can", "can0123456789ab"} {
		if err := validateInterface(name); err != nil {
			t.Errorf("validateInterface(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range []string{"", ".", "..", "can 0", "can/0", "can:0", "vcan0123456789012"} {
		if err := validateInterface(name); err == nil {
			t.Errorf("validateInterface(%q) = nil, want error", name)
		}
	}
}

// Jak w vehicle-state: host:port (net.SplitHostPort), port niepusty; port liczbowy w 1..65535,
// nazwany port uslugi (np. "http") jest dozwolony, bo net.Listen go rozumie.
func TestValidateAddr(t *testing.T) {
	for _, addr := range []string{"localhost:50051", "127.0.0.1:1", "[::1]:65535", ":50051", "localhost:http"} {
		if err := validateAddr(addr); err != nil {
			t.Errorf("validateAddr(%q) = %v, want nil", addr, err)
		}
	}
	for _, addr := range []string{"localhost", "localhost:", "localhost:0", "localhost:65536", "localhost:-1", "localhost:nosuchservice", ""} {
		if err := validateAddr(addr); err == nil {
			t.Errorf("validateAddr(%q) = nil, want error", addr)
		}
	}
}

func TestIsLoopback(t *testing.T) {
	for _, addr := range []string{"localhost:1", "LOCALHOST:1", "127.0.0.1:1", "127.5.0.1:1", "[::1]:1"} {
		if !isLoopback(addr) {
			t.Errorf("isLoopback(%q) = false, want true", addr)
		}
	}
	for _, addr := range []string{":1", "0.0.0.0:1", "192.168.1.5:1", "perla.local:1"} {
		if isLoopback(addr) {
			t.Errorf("isLoopback(%q) = true, want false", addr)
		}
	}
}

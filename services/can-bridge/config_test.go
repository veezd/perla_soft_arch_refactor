package main

import "testing"

func TestValidateInterface(t *testing.T) {
	for _, name := range []string{"can0", "vcan0", "can1"} {
		if err := validateInterface(name); err != nil {
			t.Errorf("validateInterface(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range []string{"", "eth0", "can 0", "can/0", "vcan0123456789012"} {
		if err := validateInterface(name); err == nil {
			t.Errorf("validateInterface(%q) = nil, want error", name)
		}
	}
}

func TestValidateAddr(t *testing.T) {
	for _, addr := range []string{"localhost:50051", "127.0.0.1:1", "[::1]:65535", ":50051"} {
		if err := validateAddr(addr); err != nil {
			t.Errorf("validateAddr(%q) = %v, want nil", addr, err)
		}
	}
	for _, addr := range []string{"localhost", "localhost:0", "localhost:65536", "localhost:abc", ""} {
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

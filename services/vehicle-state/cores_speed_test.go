package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// Rdzen predkosci jest zarejestrowany: jego flagi sa znane procesowi, a zle wartosci i
// nieznane nazwy ramek koncza start kodem 2 (bez uruchamiania uslugi).
func TestSpeedCoreIsRegistered(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-kmh-per-rpm", "0"}, "-kmh-per-rpm"},
		{[]string{"-motor-stale-after", "0s"}, "-motor-stale-after"},
		{[]string{"-speed-left-frame", "No_Such_Frame"}, "No_Such_Frame"},
		{[]string{"-speed-right-signal", "NoSuchSignal"}, "NoSuchSignal"},
	} {
		var stderr bytes.Buffer
		if code := realMain(append([]string{"-state-dir", t.TempDir()}, tc.args...), &stderr, coreFactories); code != 2 {
			t.Errorf("%v: exit code = %d, want 2 (stderr %q)", tc.args, code, stderr.String())
		} else if !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%v: stderr %q does not mention %q", tc.args, stderr.String(), tc.want)
		}
	}
}

// Domyslna konfiguracja rdzeni z cores.go parsuje sie i buduje (nazwy z flag istnieja w DBC).
func TestRegisteredCoresBuildWithDefaults(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := shell.ParseConfig([]string{"-state-dir", t.TempDir()}, &stderr, coreFactories)
	if err != nil {
		t.Fatalf("ParseConfig: %v (%s)", err, stderr.String())
	}
	cores, err := cfg.BuildCores(shell.NewEnv(cfg))
	if err != nil {
		t.Fatalf("BuildCores: %v", err)
	}
	if len(cores) == 0 || cores[0].Name() != "speed" {
		t.Errorf("first core = %v, want speed", cores)
	}
}

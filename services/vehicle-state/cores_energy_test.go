package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// Rdzen energii jest zarejestrowany po odometrze (zrodlo przebiegu) i baterii, a przed rdzeniami
// usterek, statusu i wyswietlacza; implementuje oba wejscia pochodne.
func TestEnergyCoreIsRegisteredAfterOdometer(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := shell.ParseConfig([]string{"-state-dir", t.TempDir()}, &stderr, coreFactories)
	if err != nil {
		t.Fatalf("ParseConfig: %v (%s)", err, stderr.String())
	}
	cores, err := cfg.BuildCores(shell.NewEnv(cfg))
	if err != nil {
		t.Fatalf("BuildCores: %v", err)
	}
	var names []string
	for _, c := range cores {
		names = append(names, c.Name())
	}
	want := []string{"speed", "battery", "odometer", "energy", "faults", "vehiclestatus", "display"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("core order = %v, want %v", names, want)
	}
	e := cores[3]
	if _, ok := e.(core.BatteryConsumer); !ok {
		t.Error("energy core does not implement BatteryConsumer")
	}
	if _, ok := e.(core.OdometerConsumer); !ok {
		t.Error("energy core does not implement OdometerConsumer")
	}
}

func TestEnergyFlagsAreValidatedAtStart(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-energy-interval", "0s"}, "-energy-interval"},
		{[]string{"-energy-report-period", "0s"}, "-energy-report-period"},
		{[]string{"-energy-max-gap", "-1s"}, "-energy-max-gap"},
		{[]string{"-energy-min-distance-km", "0"}, "-energy-min-distance-km"},
	} {
		var stderr bytes.Buffer
		args := append([]string{"-state-dir", t.TempDir()}, tc.args...)
		if code := realMain(args, &stderr, coreFactories); code != 2 {
			t.Errorf("%v: exit code = %d, want 2 (stderr %q)", tc.args, code, stderr.String())
		} else if !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%v: stderr %q does not mention %s", tc.args, stderr.String(), tc.want)
		}
	}
}

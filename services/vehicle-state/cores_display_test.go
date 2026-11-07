package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// Rdzen wyswietlacza jest zarejestrowany jako ostatni (dostaje wyjscia wszystkich pozostalych),
// a jego flagi sa znane procesowi: zle wartosci koncza start kodem 2.
func TestDisplayCoreIsRegisteredLast(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := shell.ParseConfig([]string{"-state-dir", t.TempDir()}, &stderr, coreFactories)
	if err != nil {
		t.Fatalf("ParseConfig: %v (%s)", err, stderr.String())
	}
	cores, err := cfg.BuildCores(shell.NewEnv(cfg))
	if err != nil {
		t.Fatalf("BuildCores: %v", err)
	}
	if last := cores[len(cores)-1].Name(); last != "display" {
		t.Errorf("last core = %q, want display", last)
	}
}

func TestDisplayFlagsAreValidatedAtStart(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-display-min-interval", "0s"}, "-display-min-interval"},
		{[]string{"-display-max-faults", "0"}, "-display-max-faults"},
		{[]string{"-display-stale-after-system", "0s"}, "-display-stale-after-system"},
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

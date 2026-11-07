package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// buildFaults parsuje flagi z fabryka usterek i buduje rdzen.
func buildFaults(t *testing.T, args ...string) (core.Core, error) {
	t.Helper()
	cfg, err := shell.ParseConfig(args, io.Discard, []shell.CoreFactory{faultsFactory})
	if err != nil {
		t.Fatalf("ParseConfig(%v): %v", args, err)
	}
	cores, err := cfg.BuildCores(shell.NewEnv(cfg))
	if err != nil {
		return nil, err
	}
	return cores[0], nil
}

func TestFaultsFactoryDefaults(t *testing.T) {
	c, err := buildFaults(t)
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if c.Name() != "faults" {
		t.Errorf("Name() = %q, want faults", c.Name())
	}
	if _, ok := c.(core.FaultFrameCore); !ok {
		t.Error("the faults core does not implement FaultFrameCore (the shell would not deliver fault frames)")
	}
}

func TestFaultsFactoryRejectsBadFlags(t *testing.T) {
	dir := t.TempDir()
	badCSV := filepath.Join(dir, "bad.csv")
	if err := os.WriteFile(badCSV, []byte("a,b,c\nMPPT_NODE,1,x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-faults-max-active", "0"},
		{"-faults-startup-grace", "-1s"},
		{"-faults-auto-clear", "_NODE"},
		{"-faults-auto-clear", "_OTHER=5s"}, // nie jest sufiksem usterek
		{"-faults-node-silence", "MPPT_NODE=abc"},
		{"-faults-node-silence", "No_Such_NODE=1s"}, // nie ma jej w DBC
		{"-faults-node-silence", "Speed_Frame=1s"},  // bez sufiksu usterki
		{"-faults-errors-csv", badCSV},
	} {
		if _, err := buildFaults(t, args...); !errors.Is(err, shell.ErrConfig) {
			t.Errorf("%v: err = %v, want a configuration error", args, err)
		}
	}
	var stderr bytes.Buffer
	if code := realMain([]string{"-faults-max-active", "0"}, &stderr, []shell.CoreFactory{faultsFactory}); code != 2 {
		t.Errorf("exit code = %d, want 2 (stderr %q)", code, stderr.String())
	}
}

func TestFaultsFactoryAcceptsOptionalSettings(t *testing.T) {
	if _, err := buildFaults(t, "-faults-auto-clear", "_NODE=10s", "-faults-node-silence", "MPPT_NODE=1s", "-faults-raw-fallback=false"); err != nil {
		t.Errorf("optional settings: %v", err)
	}
}

// Wiersz 9: errors.csv nie istnieje (jeszcze nie ma go w CAN-DATABASE): to nie blad.
func TestLoadErrorsCSV(t *testing.T) {
	dir := t.TempDir()
	if names, err := loadErrorsCSV(""); err != nil || names != nil {
		t.Errorf("empty path = %v, %v, want nil, nil", names, err)
	}
	if names, err := loadErrorsCSV(filepath.Join(dir, "no-such.csv")); err != nil || names != nil {
		t.Errorf("missing file = %v, %v, want nil, nil", names, err)
	}
	if c, err := buildFaults(t, "-faults-errors-csv", filepath.Join(dir, "no-such.csv")); err != nil || c == nil {
		t.Errorf("core with a missing errors.csv: %v, %v", c, err)
	}

	good := filepath.Join(dir, "errors.csv")
	if err := os.WriteFile(good, []byte("frame_name,code,name\nMPPT_NODE,0x1234,Overvoltage\nMPPT_NODE,x,bad row\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	names, err := loadErrorsCSV(good)
	if err != nil || len(names) != 1 {
		t.Errorf("good file = %v, %v, want one entry (the bad row skipped)", names, err)
	}

	bad := filepath.Join(dir, "bad.csv")
	if err := os.WriteFile(bad, []byte("code;name\n1;x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadErrorsCSV(bad); err == nil {
		t.Error("file with a wrong header accepted")
	}
	if _, err := loadErrorsCSV(dir); err == nil {
		t.Error("a directory instead of a file accepted")
	}
}

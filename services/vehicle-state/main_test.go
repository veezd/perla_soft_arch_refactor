package main

import (
	"bytes"
	"flag"
	"strings"
	"testing"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
	"github.com/Eko-Energia/Perla-main/services/vehicle-state/shell"
)

// fakeCore to rdzen ramek, ktorego ramka pochodzi z flagi -fake-frame (jak w prawdziwych rdzeniach).
type fakeCore struct{ frame string }

func (c *fakeCore) Name() string                                { return "fake" }
func (c *fakeCore) Frames() []string                            { return []string{c.frame} }
func (c *fakeCore) OnFrame(*canGrpc.Frame, int64) []core.Output { return nil }

func fakeFactory(fs *flag.FlagSet) shell.CoreBuilder {
	frame := fs.String("fake-frame", "EngineLeft_STATIC_TPDO1", "frame name")
	return func(core.Env) (core.Core, error) { return &fakeCore{frame: *frame}, nil }
}

// Wiersz 2 (poziom procesu): nieznana nazwa ramki we fladze rdzenia -> kod wyjscia 2 i lista nazw.
func TestUnknownFrameNameExitsWithCode2(t *testing.T) {
	var stderr bytes.Buffer
	code := realMain([]string{"-fake-frame", "No_Such_Frame"}, &stderr, []shell.CoreFactory{fakeFactory})
	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "No_Such_Frame") {
		t.Errorf("stderr %q does not name the unknown frame", stderr.String())
	}
}

func TestInvalidConfigExitsWithCode2(t *testing.T) {
	for _, args := range [][]string{
		{"-addr", "no-port"},
		{"-log-level", "loud"},
		{"-no-such-flag"},
		{"stray"},
	} {
		var stderr bytes.Buffer
		if code := realMain(args, &stderr, nil); code != 2 {
			t.Errorf("%v: exit code = %d, want 2 (stderr %q)", args, code, stderr.String())
		}
	}
}

func TestHelpExitsWithCode0(t *testing.T) {
	var stderr bytes.Buffer
	if code := realMain([]string{"-h"}, &stderr, nil); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
}

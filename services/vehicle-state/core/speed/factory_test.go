package speed

import (
	"flag"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/candb"
)

// parse rejestruje flagi rdzenia na swiezym FlagSet, parsuje args i buduje rdzen.
func parse(t *testing.T, args ...string) (*Core, error) {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	build := Factory(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	c, err := build(nil)
	if err != nil {
		return nil, err
	}
	return c.(*Core), nil
}

func TestFactoryDefaults(t *testing.T) {
	c, err := parse(t)
	if err != nil {
		t.Fatal(err)
	}
	if c.cfg != DefaultConfig() {
		t.Errorf("config = %+v, want defaults %+v", c.cfg, DefaultConfig())
	}
	want := Config{
		LeftFrame: "EngineLeft_STATIC_TPDO1", LeftSignal: "LeftMotorRPM",
		RightFrame: "EngineRight_STATIC_TPDO1", RightSignal: "RightMotorRPM",
		KmhPerRPM: 0.02199, MotorStaleAfter: 300 * time.Millisecond, MinPublishInterval: 50 * time.Millisecond,
	}
	if c.cfg != want {
		t.Errorf("defaults = %+v, want %+v (task 12)", c.cfg, want)
	}
}

// Domyslne nazwy musza istniec w DBC, inaczej usluga nie wstanie.
func TestDefaultNamesExistInDBC(t *testing.T) {
	cfg := DefaultConfig()
	for _, p := range [][2]string{{cfg.LeftFrame, cfg.LeftSignal}, {cfg.RightFrame, cfg.RightSignal}} {
		if _, ok := candb.IDByName(p[0]); !ok {
			t.Errorf("frame %s not in the DBC", p[0])
		}
		if !candb.HasSignal(p[0], p[1]) {
			t.Errorf("signal %s not in frame %s", p[1], p[0])
		}
	}
}

func TestFactoryOverrides(t *testing.T) {
	c, err := parse(t,
		"-speed-left-frame", "EngineRight_STATIC_TPDO1", "-speed-left-signal", "RightMotorRPM",
		"-speed-right-frame", "EngineLeft_STATIC_TPDO1", "-speed-right-signal", "LeftMotorRPM",
		"-kmh-per-rpm", "0.03", "-motor-stale-after", "1s", "-speed-min-publish-interval", "0s")
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		LeftFrame: "EngineRight_STATIC_TPDO1", LeftSignal: "RightMotorRPM",
		RightFrame: "EngineLeft_STATIC_TPDO1", RightSignal: "LeftMotorRPM",
		KmhPerRPM: 0.03, MotorStaleAfter: time.Second, MinPublishInterval: 0,
	}
	if c.cfg != want {
		t.Errorf("config = %+v, want %+v", c.cfg, want)
	}
}

// Zle wartosci flag to blad konstrukcji (powloka zamienia go na kod wyjscia 2).
func TestFactoryRejectsInvalid(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string // fragment komunikatu
	}{
		{[]string{"-kmh-per-rpm", "0"}, "-kmh-per-rpm"},
		{[]string{"-kmh-per-rpm", "-1"}, "-kmh-per-rpm"},
		{[]string{"-kmh-per-rpm", "NaN"}, "-kmh-per-rpm"},
		{[]string{"-motor-stale-after", "0s"}, "-motor-stale-after"},
		{[]string{"-speed-min-publish-interval", "-5ms"}, "-speed-min-publish-interval"},
		{[]string{"-speed-left-frame", ""}, "-speed-left-frame"},
		{[]string{"-speed-right-signal", ""}, "-speed-right-signal"},
		{[]string{"-speed-left-signal", "NoSuchSignal"}, "NoSuchSignal"},
		{[]string{"-speed-right-signal", "LeftMotorRPM"}, "-speed-right-signal"}, // sygnal z innej ramki
	} {
		_, err := parse(t, tc.args...)
		if err == nil {
			t.Errorf("%v: accepted", tc.args)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: error %q does not mention %q", tc.args, err, tc.want)
		}
	}
}

// Nieistniejaca ramka to nie blad rdzenia: wykrywa ja powloka (resolveInputs, kod 2 z lista nazw).
func TestFactoryLeavesUnknownFrameToShell(t *testing.T) {
	c, err := parse(t, "-speed-left-frame", "No_Such_Frame")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Frames(); len(got) != 2 || got[0] != "No_Such_Frame" {
		t.Errorf("Frames() = %v", got)
	}
}

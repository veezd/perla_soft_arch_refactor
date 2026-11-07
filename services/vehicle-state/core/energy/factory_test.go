package energy

import (
	"flag"
	"io"
	"strings"
	"testing"
	"time"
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
	want := Config{Interval: 900 * time.Second, ReportPeriod: 5 * time.Second, MaxGap: 5 * time.Second, MinDistanceKm: 0.01}
	if c.cfg != want || c.cfg != DefaultConfig() {
		t.Errorf("config = %+v, want %+v", c.cfg, want)
	}
}

func TestFactoryFlags(t *testing.T) {
	c, err := parse(t, "-energy-interval", "10m", "-energy-report-period", "2s", "-energy-max-gap", "3s", "-energy-min-distance-km", "0.05")
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Interval: 10 * time.Minute, ReportPeriod: 2 * time.Second, MaxGap: 3 * time.Second, MinDistanceKm: 0.05}
	if c.cfg != want {
		t.Errorf("config = %+v, want %+v", c.cfg, want)
	}
}

func TestFactoryRejectsBadValues(t *testing.T) {
	for _, tc := range []struct{ flag, value string }{
		{"-energy-interval", "0s"},
		{"-energy-report-period", "-1s"},
		{"-energy-max-gap", "0s"},
		{"-energy-min-distance-km", "0"},
	} {
		_, err := parse(t, tc.flag, tc.value)
		if err == nil || !strings.Contains(err.Error(), tc.flag) {
			t.Errorf("%s %s: error = %v, want one mentioning the flag", tc.flag, tc.value, err)
		}
	}
}

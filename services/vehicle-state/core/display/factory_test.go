package display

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
	c, err := build(&fakeEnv{})
	if err != nil {
		return nil, err
	}
	return c.(*Core), nil
}

// Domyslne wartosci flag to te z zadania 18.
func TestFactoryDefaults(t *testing.T) {
	c, err := parse(t)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		MinInterval: 33 * time.Millisecond, MaxInterval: 500 * time.Millisecond,
		StaleSpeed: 500 * time.Millisecond, StaleBattery: 3 * time.Second, StaleEnergy: 15 * time.Second,
		StaleOdometer: 3 * time.Second, StaleSystem: 3 * time.Second,
		MaxFaults: 4, MaxWarnings: 3,
	}
	if c.cfg != want {
		t.Errorf("config = %+v, want %+v", c.cfg, want)
	}
	if c.cfg != DefaultConfig() {
		t.Errorf("flag defaults differ from DefaultConfig: %+v vs %+v", c.cfg, DefaultConfig())
	}
}

func TestFactoryOverrides(t *testing.T) {
	c, err := parse(t,
		"-display-min-interval", "20ms", "-display-max-interval", "1s",
		"-display-stale-after-speed", "250ms", "-display-stale-after-battery", "5s",
		"-display-stale-after-energy", "30s", "-display-stale-after-odometer", "4s",
		"-display-stale-after-system", "6s", "-display-max-faults", "2", "-display-max-warnings", "5")
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		MinInterval: 20 * time.Millisecond, MaxInterval: time.Second,
		StaleSpeed: 250 * time.Millisecond, StaleBattery: 5 * time.Second, StaleEnergy: 30 * time.Second,
		StaleOdometer: 4 * time.Second, StaleSystem: 6 * time.Second,
		MaxFaults: 2, MaxWarnings: 5,
	}
	if c.cfg != want {
		t.Errorf("config = %+v, want %+v", c.cfg, want)
	}
}

// Zle wartosci to blad konfiguracji (kod 2), a komunikat wskazuje flage.
func TestFactoryRejectsInvalid(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-display-min-interval", "0s"}, "-display-min-interval"},
		{[]string{"-display-min-interval", "-1ms"}, "-display-min-interval"},
		{[]string{"-display-max-interval", "0s"}, "-display-max-interval"},
		{[]string{"-display-max-interval", "10ms"}, "-display-max-interval"}, // krotszy niz min 33 ms
		{[]string{"-display-stale-after-speed", "0s"}, "-display-stale-after-speed"},
		{[]string{"-display-stale-after-battery", "-1s"}, "-display-stale-after-battery"},
		{[]string{"-display-stale-after-energy", "0s"}, "-display-stale-after-energy"},
		{[]string{"-display-stale-after-odometer", "0s"}, "-display-stale-after-odometer"},
		{[]string{"-display-stale-after-system", "0s"}, "-display-stale-after-system"},
		{[]string{"-display-max-faults", "0"}, "-display-max-faults"},
		{[]string{"-display-max-faults", "-3"}, "-display-max-faults"},
		{[]string{"-display-max-warnings", "0"}, "-display-max-warnings"},
	} {
		_, err := parse(t, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want a message mentioning %s", tc.args, err, tc.want)
		}
	}
}

func TestFactoryMaxEqualToMinIsAllowed(t *testing.T) {
	if _, err := parse(t, "-display-min-interval", "100ms", "-display-max-interval", "100ms"); err != nil {
		t.Errorf("max == min rejected: %v", err)
	}
}

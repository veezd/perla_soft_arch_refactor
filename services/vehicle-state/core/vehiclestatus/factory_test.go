package vehiclestatus

import (
	"flag"
	"io"
	"strings"
	"testing"
	"time"
)

// build parsuje flagi przez Factory i buduje rdzen.
func build(t *testing.T, args ...string) (*Core, error) {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	builder := Factory(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	cr, err := builder(nil)
	if err != nil {
		return nil, err
	}
	return cr.(*Core), nil
}

func TestFactoryDefaults(t *testing.T) {
	c, err := build(t)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		ControlFrame: "Dashboard_Control", GearSignal: "PRND",
		LightsFrame: "Dashboard_Lights", GearStaleAfter: 500 * time.Millisecond,
	}
	if c.cfg != want {
		t.Errorf("default config = %+v, want %+v", c.cfg, want)
	}
}

func TestFactoryFlagsAndValidation(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string // pusty = ma sie udac
	}{
		{"custom stale", []string{"-status-gear-stale-after", "1s"}, ""},
		{"zero stale", []string{"-status-gear-stale-after", "0s"}, "-status-gear-stale-after must be positive"},
		{"negative stale", []string{"-status-gear-stale-after", "-1s"}, "-status-gear-stale-after must be positive"},
		{"empty control frame", []string{"-status-control-frame", ""}, "-status-control-frame must not be empty"},
		{"empty gear signal", []string{"-status-gear-signal", ""}, "-status-gear-signal must not be empty"},
		{"empty lights frame", []string{"-status-lights-frame", ""}, "-status-lights-frame must not be empty"},
		{"same frame twice", []string{"-status-lights-frame", "Dashboard_Control"}, "must differ"},
		{"gear signal not in frame", []string{"-status-gear-signal", "NoSuchSignal"}, `signal "NoSuchSignal" is not in frame "Dashboard_Control"`},
		{"lights frame lacking signals", []string{"-status-lights-frame", "BMSMaster_JK_Pack"}, `signal "Headlights" is not in frame "BMSMaster_JK_Pack"`},
		// Nieistniejaca ramka to blad powloki (rozwiazywanie nazw), nie fabryki.
		{"unknown frame is left to the shell", []string{"-status-control-frame", "NoSuchFrame"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := build(t, tc.args...)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

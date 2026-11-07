package shell

import (
	"errors"
	"flag"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

func TestParseConfigDefaults(t *testing.T) {
	c, err := ParseConfig(nil, io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != "localhost:50052" || c.BridgeAddr != "localhost:50051" || c.HealthAddr != "localhost:50053" ||
		c.StateDir != "/var/lib/perla/state" || c.LogLevel != "info" {
		t.Errorf("defaults = %+v", c)
	}
	if !slices.Equal(c.FaultSuffixes, []string{"_NODE", "_EMCY"}) {
		t.Errorf("fault suffixes = %v", c.FaultSuffixes)
	}
}

func TestParseConfigOverrides(t *testing.T) {
	c, err := ParseConfig([]string{"-addr", ":6000", "-bridge-addr", "10.0.0.1:1", "-health-addr", "h:2",
		"-state-dir", "/tmp/s", "-log-level", "debug", "-faults-suffixes", " _A , _B "}, io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":6000" || c.BridgeAddr != "10.0.0.1:1" || c.HealthAddr != "h:2" || c.StateDir != "/tmp/s" || c.LogLevel != "debug" {
		t.Errorf("config = %+v", c)
	}
	if !slices.Equal(c.FaultSuffixes, []string{"_A", "_B"}) {
		t.Errorf("fault suffixes = %v", c.FaultSuffixes)
	}
}

func TestParseConfigEmptySuffixesAllowed(t *testing.T) {
	c, err := ParseConfig([]string{"-faults-suffixes="}, io.Discard, nil)
	if err != nil || len(c.FaultSuffixes) != 0 {
		t.Errorf("err=%v suffixes=%v", err, c.FaultSuffixes)
	}
}

// Niepoprawna konfiguracja to blad (main konczy kodem 2), -h to flag.ErrHelp.
func TestParseConfigInvalid(t *testing.T) {
	for name, args := range map[string][]string{
		"addr without port":   {"-addr", "localhost"},
		"empty bridge addr":   {"-bridge-addr", ""},
		"bad health addr":     {"-health-addr", "a:b:c"},
		"empty state dir":     {"-state-dir", ""},
		"bad log level":       {"-log-level", "loud"},
		"empty suffix":        {"-faults-suffixes", "_NODE,,_EMCY"},
		"duplicate suffix":    {"-faults-suffixes", "_NODE,_NODE"},
		"positional argument": {"extra"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseConfig(args, io.Discard, nil); err == nil {
				t.Error("no error")
			}
		})
	}
	if _, err := ParseConfig([]string{"-no-such-flag"}, io.Discard, nil); err == nil {
		t.Error("unknown flag accepted")
	}
	if _, err := ParseConfig([]string{"-h"}, io.Discard, nil); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h: err = %v, want flag.ErrHelp", err)
	}
}

// Rdzen rejestruje wlasne flagi przez CoreFactory; budowa rdzeni zachowuje kolejnosc,
// a blad konstrukcji to blad konfiguracji.
func TestCoreFactoriesRegisterFlagsAndKeepOrder(t *testing.T) {
	var frame string
	factory := func(name string) CoreFactory {
		return func(fs *flag.FlagSet) CoreBuilder {
			f := fs.String(name+"-frame", leftMotorFrame, "frame of "+name)
			return func(env core.Env) (core.Core, error) {
				frame = *f
				return &frameCore{name: name, frames: []string{*f}}, nil
			}
		}
	}
	c, err := ParseConfig([]string{"-b-frame", "Other"}, io.Discard, []CoreFactory{factory("a"), factory("b")})
	if err != nil {
		t.Fatal(err)
	}
	cores, err := c.BuildCores(NewEnv(c))
	if err != nil {
		t.Fatal(err)
	}
	if len(cores) != 2 || cores[0].Name() != "a" || cores[1].Name() != "b" || frame != "Other" {
		t.Errorf("cores = %v, last built frame %q", cores, frame)
	}

	c.Builders = append(c.Builders, func(core.Env) (core.Core, error) { return nil, errors.New("-x-gain must be positive") })
	if _, err := c.BuildCores(NewEnv(c)); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "-x-gain") {
		t.Errorf("builder error = %v, want ErrConfig with the message", err)
	}
}

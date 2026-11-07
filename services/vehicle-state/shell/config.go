// Package shell to powloka vehicle-state: konfiguracja, wejscia (can-bridge, health-monitor),
// petla zdarzen z rdzeniami, serwer gRPC z cache. Logika domenowa siedzi w core/.
package shell

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// ErrConfig oznacza niepoprawna konfiguracje startowa; main konczy wtedy kodem 2 (G10, ADR 0008).
var ErrConfig = errors.New("invalid configuration")

func configErrorf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConfig, fmt.Sprintf(format, args...))
}

// CoreBuilder tworzy rdzen po sparsowaniu i zwalidowaniu flag. Blad (np. zla wartosc flagi
// rdzenia) konczy start kodem 2.
type CoreBuilder func(env core.Env) (core.Core, error)

// CoreFactory rejestruje flagi rdzenia w fs (przed parsowaniem) i zwraca jego CoreBuilder,
// wolany dopiero po parsowaniu. Kazdy rdzen (zadania 12-18) to jedna CoreFactory.
type CoreFactory func(fs *flag.FlagSet) CoreBuilder

// Config to flagi bazowe vehicle-state (rdzenie dokladaja wlasne przez CoreFactory).
type Config struct {
	Addr       string // nasluch gRPC (VehicleStateService)
	BridgeAddr string // can-bridge
	HealthAddr string // health-monitor (Report i Watch)
	StateDir   string // stan trwaly (przebieg), tworzony przez StateDirectory= w unicie
	LogLevel   string

	// FaultSuffixes to sufiksy nazw ramek usterek: ich ID sa subskrybowane obok ramek rdzeni.
	FaultSuffixes []string

	// Builders to konstruktory rdzenow w kolejnosci rejestracji (= kolejnosc petli).
	Builders []CoreBuilder
}

// ParseConfig czyta i waliduje flagi (ADR 0008). Blad oznacza niepoprawna konfiguracje;
// flag.ErrHelp (-h) nie jest bledem konfiguracji.
func ParseConfig(args []string, stderr io.Writer, factories []CoreFactory) (*Config, error) {
	fs := flag.NewFlagSet("vehicle-state", flag.ContinueOnError)
	fs.SetOutput(stderr)
	c := &Config{}
	suffixes := fs.String("faults-suffixes", "_NODE,_EMCY", "frame name suffixes of fault frames, subscribed in addition to the cores' frames (comma separated, may be empty)")
	fs.StringVar(&c.Addr, "addr", "localhost:50052", "gRPC listen address")
	fs.StringVar(&c.BridgeAddr, "bridge-addr", "localhost:50051", "can-bridge gRPC address")
	fs.StringVar(&c.HealthAddr, "health-addr", status.DefaultAddr, "health-monitor gRPC address")
	fs.StringVar(&c.StateDir, "state-dir", "/var/lib/perla/state", "directory for persistent state (odometer)")
	fs.StringVar(&c.LogLevel, "log-level", "info", "debug|info|warn|error")
	for _, f := range factories {
		c.Builders = append(c.Builders, f(fs))
	}
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, configErrorf("unexpected argument %q", fs.Arg(0))
	}

	for _, a := range []struct{ flag, value string }{
		{"-addr", c.Addr}, {"-bridge-addr", c.BridgeAddr}, {"-health-addr", c.HealthAddr},
	} {
		if _, _, err := net.SplitHostPort(a.value); err != nil {
			return nil, configErrorf("%s %q is not host:port: %v", a.flag, a.value, err)
		}
	}
	if c.StateDir == "" {
		return nil, configErrorf("-state-dir must not be empty")
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(c.LogLevel)); err != nil {
		return nil, configErrorf("invalid -log-level %q: %v", c.LogLevel, err)
	}
	var err error
	if c.FaultSuffixes, err = parseSuffixes(*suffixes); err != nil {
		return nil, err
	}
	return c, nil
}

// parseSuffixes parsuje liste sufiksow rozdzielona przecinkami; pusty tekst to pusta lista,
// pusty element albo powtorzenie to blad.
func parseSuffixes(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, configErrorf("-faults-suffixes: empty suffix in %q", s)
		}
		for _, o := range out {
			if o == p {
				return nil, configErrorf("-faults-suffixes: suffix %q listed twice", p)
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// BuildCores tworzy rdzenie z Builders w kolejnosci rejestracji. Blad konstrukcji
// to blad konfiguracji.
func (c *Config) BuildCores(env core.Env) ([]core.Core, error) {
	cores := make([]core.Core, 0, len(c.Builders))
	for _, b := range c.Builders {
		cr, err := b(env)
		if err != nil {
			return nil, configErrorf("%v", err)
		}
		cores = append(cores, cr)
	}
	return cores, nil
}

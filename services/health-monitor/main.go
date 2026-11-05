// health-monitor zbiera raporty zdrowia wszystkich uslug (HealthService.Report), mierzy
// kondycje systemu (CPU, zasilanie, pamiec, dysk, can0, zegar), ocenia reguly i strumieniuje
// SystemHealth (HealthService.Watch). Patrz README.md i docs/architecture.md par. 5.3.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/grpcserve"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/logging"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/sdnotify"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
)

// sampleInterval to odstep miedzy probkami systemu i ocenami (Watch dostaje wiadomosc co tyle).
const sampleInterval = time.Second

type options struct {
	addr     string
	cfg      Config
	canIface string
	dataDir  string
	minYear  int
	logLevel string
}

// parseOptions czyta i waliduje flagi (ADR 0008). Blad oznacza niepoprawna konfiguracje.
// flag.ErrHelp (-h) nie jest bledem konfiguracji.
func parseOptions(args []string, stderr io.Writer) (*options, error) {
	fs := flag.NewFlagSet("health-monitor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := &options{}
	critical := fs.String("critical", "can-bridge,vehicle-state", "services whose OFFLINE/FAILED makes the system FAILED (comma separated)")
	normal := fs.String("normal", "data-logger,telemetry-uplink", "services whose OFFLINE/FAILED makes the system DEGRADED (comma separated)")
	periodic := fs.String("periodic", "data-archiver=4h", "periodic jobs, name=period (comma separated); no successful report for 3 periods => DEGRADED")
	fs.StringVar(&o.addr, "addr", "localhost:50053", "gRPC listen address")
	fs.DurationVar(&o.cfg.HeartbeatTimeout, "heartbeat-timeout", 3*time.Second, "no report for this long => service OFFLINE")
	fs.StringVar(&o.canIface, "can-iface", "vcan0", "CAN interface to read the state of")
	fs.StringVar(&o.dataDir, "data-dir", "/var/lib/perla", "directory on the data partition (statfs)")
	fs.Float64Var(&o.cfg.CPUTempWarnC, "cpu-temp-warn-c", 80, "CPU temperature above which the system is DEGRADED")
	fs.Float64Var(&o.cfg.DiskFreeWarnPct, "disk-free-warn-pct", 10, "data partition free space (percent) below which the system is DEGRADED")
	fs.IntVar(&o.minYear, "min-plausible-year", 2026, "wall clock before this year is implausible")
	fs.StringVar(&o.logLevel, "log-level", "info", "debug|info|warn|error")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	var err error
	if o.cfg.Critical, err = parseNames("-critical", *critical); err != nil {
		return nil, err
	}
	if o.cfg.Normal, err = parseNames("-normal", *normal); err != nil {
		return nil, err
	}
	if o.cfg.Periodic, err = parsePeriodic(*periodic); err != nil {
		return nil, err
	}
	for _, n := range o.cfg.Normal {
		if slices.Contains(o.cfg.Critical, n) {
			return nil, fmt.Errorf("service %q is in both -critical and -normal", n)
		}
	}
	for n := range o.cfg.Periodic {
		if slices.Contains(o.cfg.Critical, n) || slices.Contains(o.cfg.Normal, n) {
			return nil, fmt.Errorf("periodic job %q must not be in -critical or -normal", n)
		}
	}

	switch {
	case o.addr == "":
		return nil, errors.New("-addr must not be empty")
	case o.canIface == "":
		return nil, errors.New("-can-iface must not be empty")
	case o.dataDir == "":
		return nil, errors.New("-data-dir must not be empty")
	case o.cfg.HeartbeatTimeout <= 0:
		return nil, fmt.Errorf("-heartbeat-timeout must be positive, got %s", o.cfg.HeartbeatTimeout)
	case o.cfg.CPUTempWarnC <= 0:
		return nil, fmt.Errorf("-cpu-temp-warn-c must be positive, got %v", o.cfg.CPUTempWarnC)
	case o.cfg.DiskFreeWarnPct < 0 || o.cfg.DiskFreeWarnPct > 100:
		return nil, fmt.Errorf("-disk-free-warn-pct must be within 0..100, got %v", o.cfg.DiskFreeWarnPct)
	case o.minYear < 1970:
		return nil, fmt.Errorf("-min-plausible-year must be >= 1970, got %d", o.minYear)
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(o.logLevel)); err != nil {
		return nil, fmt.Errorf("invalid -log-level %q: %w", o.logLevel, err)
	}
	return o, nil
}

// parseNames parsuje liste nazw rozdzielona przecinkami (spacje wokol nazw sa ignorowane,
// pusty tekst to pusta lista). Pusta nazwa albo powtorzenie to blad.
func parseNames(flagName, s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var out []string
	for _, n := range strings.Split(s, ",") {
		n = strings.TrimSpace(n)
		if n == "" {
			return nil, fmt.Errorf("%s: empty service name in %q", flagName, s)
		}
		if slices.Contains(out, n) {
			return nil, fmt.Errorf("%s: service %q listed twice", flagName, n)
		}
		out = append(out, n)
	}
	return out, nil
}

// parsePeriodic parsuje "nazwa=okres,nazwa=okres" (okres to czas Go, dodatni).
func parsePeriodic(s string) (map[string]time.Duration, error) {
	out := make(map[string]time.Duration)
	if strings.TrimSpace(s) == "" {
		return out, nil
	}
	for _, item := range strings.Split(s, ",") {
		name, period, ok := strings.Cut(strings.TrimSpace(item), "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil, fmt.Errorf("-periodic: %q is not name=period", item)
		}
		d, err := time.ParseDuration(strings.TrimSpace(period))
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("-periodic: %q: period must be a positive duration like 4h", item)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("-periodic: job %q listed twice", name)
		}
		out[name] = d
	}
	return out, nil
}

func main() {
	opts, err := parseOptions(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(0)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "health-monitor:", err)
		os.Exit(2)
	}
	if err := logging.Setup(opts.logLevel); err != nil {
		fmt.Fprintln(os.Stderr, "health-monitor:", err)
		os.Exit(2)
	}
	// Przy bledzie konczymy z kodem != 0, systemd (Restart=always) podniesie usluge ponownie.
	if err := run(opts); err != nil {
		slog.Error("health-monitor stopped", "err", err)
		os.Exit(1)
	}
}

func run(o *options) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	lis, err := net.Listen("tcp", o.addr)
	if err != nil {
		return err
	}
	clk := clock.Real()
	monitor := NewMonitor(o.cfg, clk)
	sampler := &Sampler{Clock: clk, CanIface: o.canIface, DataDir: o.dataDir, MinYear: o.minYear}
	startMono := clk.Mono()

	var ticks atomic.Uint64
	tick := func() {
		sample := sampler.Sample(ctx)
		monitor.SetSample(sample)
		monitor.ReportSelf(selfReport(time.Duration(clk.Mono()-startMono), monitor.Evaluations.Load(), sample))
		monitor.Evaluate()
		ticks.Add(1)
	}
	tick() // pierwsza ocena przed Ready: Watch od razu ma co wyslac

	slog.Info("health-monitor started", "addr", lis.Addr().String(), "can_iface", o.canIface, "data_dir", o.dataDir,
		"critical", o.cfg.Critical, "normal", o.cfg.Normal, "heartbeat_timeout", o.cfg.HeartbeatTimeout)
	sdnotify.Ready()

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		return grpcserve.Serve(ctx, lis, func(s *grpc.Server) { healthGrpc.RegisterHealthServiceServer(s, monitor) })
	})
	g.Go(func() error {
		t := time.NewTicker(sampleInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
				tick()
			}
		}
	})
	g.Go(func() error {
		// zywa petla = tick postepuje; gdy stanie (np. zawieszone polecenie), systemd restartuje
		var last uint64
		sdnotify.Watchdog(ctx, func() bool {
			cur := ticks.Load()
			progressed := cur != last
			last = cur
			return progressed
		})
		return nil
	})
	g.Go(func() error {
		<-ctx.Done()
		sdnotify.Stopping()
		slog.Info("shutting down")
		return nil
	})
	return g.Wait()
}

// selfReport buduje raport health-monitor o samym sobie (wchodzi do rdzenia bez RPC).
// Zdrowie samego monitora to "petla pomiarowa zyje": gdy stanie, raport przestaje sie
// odswiezac i usluga wypada jako OFFLINE po HeartbeatTimeout.
func selfReport(uptime time.Duration, evaluations uint64, s *Sample) *healthGrpc.ServiceHealth {
	gauges := map[string]float64{"mem_available_mb": float64(s.MemAvailableMB)}
	if s.CPUTempOK {
		gauges["cpu_temp_c"] = s.CPUTempC
	}
	if s.DiskOK {
		gauges["disk_free_pct"] = s.DiskFreePct
	}
	return &healthGrpc.ServiceHealth{
		Service:  selfName,
		Version:  status.BuildVersion,
		State:    healthGrpc.HealthState_HEALTH_STATE_OK,
		UptimeS:  uint32(uptime / time.Second),
		Counters: map[string]uint64{"evaluations": evaluations},
		Gauges:   gauges,
	}
}

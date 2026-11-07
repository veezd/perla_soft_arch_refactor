package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseIPLink(t *testing.T) {
	const (
		active  = healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_ACTIVE
		warning = healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_WARNING
		passive = healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_PASSIVE
		busOff  = healthGrpc.CanBusState_CAN_BUS_STATE_BUS_OFF
		down    = healthGrpc.CanBusState_CAN_BUS_STATE_IFACE_DOWN
		unknown = healthGrpc.CanBusState_CAN_BUS_STATE_UNSPECIFIED
	)
	tests := []struct {
		file         string
		want         healthGrpc.CanBusState
		wantRestarts uint32
	}{
		{"ip_vcan_up.json", active, 0}, // vcan nie ma stanu: ERROR_ACTIVE gdy w gorze (nagrane z vcan0)
		{"ip_vcan_down.json", down, 0},
		{"ip_can_error_active.json", active, 2},
		{"ip_can_error_warning.json", warning, 0},
		{"ip_can_error_passive.json", passive, 0},
		{"ip_can_bus_off.json", busOff, 5},
		{"ip_can_stopped.json", down, 0}, // can0 wylaczony (ip link set can0 down)
		{"ip_can_sleeping.json", unknown, 0},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			state, restarts, err := parseIPLink(fixture(t, tt.file))
			if err != nil {
				t.Fatal(err)
			}
			if state != tt.want || restarts != tt.wantRestarts {
				t.Errorf("got (%v, %d), want (%v, %d)", state, restarts, tt.want, tt.wantRestarts)
			}
		})
	}
	for name, in := range map[string]string{"empty": "", "no interface": "[]", "not json": "Device \"can0\" does not exist."} {
		if _, _, err := parseIPLink([]byte(in)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestParseThrottled(t *testing.T) {
	tests := []struct {
		in                 string
		now, sinceBoot, ok bool
	}{
		{"0x0", false, false, true},
		{"0x50005", true, true, true},             // bity 0, 2, 16, 18
		{"0x50000\n", false, true, true},          // niskie napiecie wystapilo, ale juz nie trwa
		{"throttled=0x50005\n", true, true, true}, // wyjscie vcgencmd
		{"50005\n", true, true, true},             // sysfs: hex bez 0x
		{"0x4", false, false, true},               // throttling bez niskiego napiecia
		{"", false, false, false},
		{"garbage", false, false, false},
	}
	for _, tt := range tests {
		now, since, ok := parseThrottled(tt.in)
		if now != tt.now || since != tt.sinceBoot || ok != tt.ok {
			t.Errorf("parseThrottled(%q) = (%v, %v, %v), want (%v, %v, %v)", tt.in, now, since, ok, tt.now, tt.sinceBoot, tt.ok)
		}
	}
}

func TestParseMemAvailable(t *testing.T) {
	if mb, ok := parseMemAvailableMB(string(fixture(t, "meminfo.txt"))); !ok || mb != 2459 { // 2518288 kB
		t.Errorf("got (%d, %v), want (2459, true)", mb, ok)
	}
	if _, ok := parseMemAvailableMB("MemTotal: 1 kB\n"); ok {
		t.Error("meminfo without MemAvailable must not be ok")
	}
}

func TestParseThermal(t *testing.T) {
	if c, ok := parseThermal("54321\n"); !ok || c != 54.321 {
		t.Errorf("got (%v, %v), want (54.321, true)", c, ok)
	}
	if _, ok := parseThermal("abc"); ok {
		t.Error("garbage must not be ok")
	}
}

func TestDiskFreePct(t *testing.T) {
	if got := diskFreePct(25, 200); got != 12.5 {
		t.Errorf("got %v, want 12.5", got)
	}
	if got := diskFreePct(0, 0); got != 0 {
		t.Errorf("empty filesystem: got %v, want 0", got)
	}
}

func TestClockPlausible(t *testing.T) {
	if !clockPlausible(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 2026) {
		t.Error("2026 with min 2026 must be plausible")
	}
	if clockPlausible(time.Date(2025, 12, 31, 23, 59, 59, 0, time.UTC), 2026) {
		t.Error("2025 with min 2026 must be implausible (RTC lost)")
	}
}

// sampler z plikami w katalogu tymczasowym i udawanym `ip`/`vcgencmd`.
func testSampler(t *testing.T, files map[string]string, run runFunc) (*Sampler, *clock.Manual) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	clk := &clock.Manual{}
	clk.Set(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), 1)
	return &Sampler{
		Clock:        clk,
		CanIface:     "can0",
		DataDir:      dir,
		MinYear:      2026,
		ThermalPath:  filepath.Join(dir, "temp"),
		ThrottledSys: filepath.Join(dir, "get_throttled"),
		MeminfoPath:  filepath.Join(dir, "meminfo"),
		Run:          run,
	}, clk
}

func TestSamplerReadsEverything(t *testing.T) {
	var ipArgs []string
	s, _ := testSampler(t, map[string]string{
		"temp":          "61500\n",
		"get_throttled": "50005\n",
		"meminfo":       string(fixture(t, "meminfo.txt")),
	}, func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "ip" {
			t.Errorf("unexpected command %s", name)
		}
		ipArgs = args
		return fixture(t, "ip_can_error_passive.json"), nil
	})
	got := s.Sample(context.Background())
	if !got.CPUTempOK || got.CPUTempC != 61.5 {
		t.Errorf("cpu = %v ok=%v", got.CPUTempC, got.CPUTempOK)
	}
	if !got.UnderVoltageNow || !got.ThrottledSinceBoot {
		t.Errorf("throttled = %v/%v, want true/true", got.UnderVoltageNow, got.ThrottledSinceBoot)
	}
	if got.MemAvailableMB != 2459 {
		t.Errorf("mem = %d", got.MemAvailableMB)
	}
	if !got.DiskOK || got.DiskFreePct <= 0 || got.DiskFreePct > 100 {
		t.Errorf("disk = %v ok=%v, want a percentage of the temp dir's filesystem", got.DiskFreePct, got.DiskOK)
	}
	if got.CAN != healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_PASSIVE {
		t.Errorf("can = %v", got.CAN)
	}
	if !got.ClockPlausible {
		t.Error("clock in 2026 must be plausible")
	}
	if want := []string{"-details", "-json", "link", "show", "can0"}; len(ipArgs) != len(want) {
		t.Errorf("ip args = %v, want %v", ipArgs, want)
	} else {
		for i := range want {
			if ipArgs[i] != want[i] {
				t.Errorf("ip args = %v, want %v", ipArgs, want)
			}
		}
	}
}

func TestSamplerMissingSourcesAreUnknownNotFailures(t *testing.T) {
	s, clk := testSampler(t, nil, func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("exec: not found") // ani ip, ani vcgencmd
	})
	s.DataDir = filepath.Join(s.DataDir, "does-not-exist")
	clk.Set(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), 2)
	got := s.Sample(context.Background())
	if got.CPUTempOK || got.DiskOK {
		t.Errorf("cpu ok=%v disk ok=%v, want both unknown", got.CPUTempOK, got.DiskOK)
	}
	if got.UnderVoltageNow || got.ThrottledSinceBoot {
		t.Error("absent throttling source must read as false")
	}
	if got.CAN != healthGrpc.CanBusState_CAN_BUS_STATE_UNSPECIFIED {
		t.Errorf("can = %v, want UNSPECIFIED when ip cannot run", got.CAN)
	}
	if got.ClockPlausible {
		t.Error("clock in 2024 must be implausible")
	}
}

func TestSamplerMissingInterfaceIsDown(t *testing.T) {
	s, _ := testSampler(t, nil, func(context.Context, string, ...string) ([]byte, error) {
		return []byte(`Device "can0" does not exist.`), &exec.ExitError{} // ip konczy sie kodem != 0
	})
	if got := s.Sample(context.Background()); got.CAN != healthGrpc.CanBusState_CAN_BUS_STATE_IFACE_DOWN {
		t.Errorf("can = %v, want IFACE_DOWN", got.CAN)
	}
}

func TestSamplerFallsBackToVcgencmd(t *testing.T) {
	s, _ := testSampler(t, nil, func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "vcgencmd" {
			if len(args) != 1 || args[0] != "get_throttled" {
				t.Errorf("vcgencmd args = %v", args)
			}
			return []byte("throttled=0x50005\n"), nil
		}
		return fixture(t, "ip_can_error_active.json"), nil
	})
	got := s.Sample(context.Background())
	if !got.UnderVoltageNow || !got.ThrottledSinceBoot {
		t.Errorf("throttled via vcgencmd = %v/%v, want true/true", got.UnderVoltageNow, got.ThrottledSinceBoot)
	}
}

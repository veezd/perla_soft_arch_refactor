package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"golang.org/x/sys/unix"
)

// Sciezki zrodel metryk (Raspberry Pi OS).
const (
	defaultThermalPath      = "/sys/class/thermal/thermal_zone0/temp"
	defaultThrottledSysPath = "/sys/devices/platform/soc/soc:firmware/get_throttled"
	defaultMeminfoPath      = "/proc/meminfo"

	// cmdTimeout to limit dla `ip` i `vcgencmd`: petla probkowania nie moze stanac na zawieszonym
	// poleceniu (watchdog systemd).
	cmdTimeout = 800 * time.Millisecond
)

// Bity get_throttled (firmware Raspberry Pi).
const (
	throttledUnderVoltageNow  = 1 << 0
	throttledUnderVoltageSeen = 1 << 16
)

// runFunc uruchamia polecenie i zwraca jego stdout. Wstrzykiwane w testach.
type runFunc func(ctx context.Context, name string, args ...string) ([]byte, error)

func execRun(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

// Sampler zbiera probke metryk systemowych. Czesc "powloka": czyta pliki, woła polecenia
// i wola czyste parsery ponizej. Pola ze sciezkami i Run mozna podmienic w testach.
type Sampler struct {
	Clock    clock.Clock
	CanIface string
	DataDir  string
	MinYear  int

	ThermalPath  string // domyslnie defaultThermalPath
	ThrottledSys string // domyslnie defaultThrottledSysPath
	MeminfoPath  string // domyslnie defaultMeminfoPath
	Run          runFunc

	warned map[string]bool
}

func (s *Sampler) paths() (thermal, throttled, meminfo string, run runFunc) {
	thermal, throttled, meminfo, run = s.ThermalPath, s.ThrottledSys, s.MeminfoPath, s.Run
	if thermal == "" {
		thermal = defaultThermalPath
	}
	if throttled == "" {
		throttled = defaultThrottledSysPath
	}
	if meminfo == "" {
		meminfo = defaultMeminfoPath
	}
	if run == nil {
		run = execRun
	}
	return
}

// Sample odczytuje wszystkie metryki. Metryka, ktorej nie da sie odczytac, jest "nieznana"
// (pole *OK = false, CAN = UNSPECIFIED) i nie wywoluje ostrzezen; powod trafia raz do logu.
func (s *Sampler) Sample(ctx context.Context) *Sample {
	thermalPath, throttledPath, meminfoPath, run := s.paths()
	out := &Sample{}

	if b, err := os.ReadFile(thermalPath); err != nil {
		s.warnOnce("cpu temperature", err)
	} else if c, ok := parseThermal(string(b)); ok {
		out.CPUTempC, out.CPUTempOK = c, true
	}

	out.UnderVoltageNow, out.ThrottledSinceBoot = s.readThrottled(ctx, throttledPath, run)

	if b, err := os.ReadFile(meminfoPath); err != nil {
		s.warnOnce("meminfo", err)
	} else if mb, ok := parseMemAvailableMB(string(b)); ok {
		out.MemAvailableMB = mb
	}

	var st unix.Statfs_t
	if err := unix.Statfs(s.DataDir, &st); err != nil {
		s.warnOnce("disk free", err)
	} else {
		out.DiskFreePct, out.DiskOK = diskFreePct(uint64(st.Bavail), uint64(st.Blocks)), true
	}

	out.CAN, out.CANRestarts = s.readCan(ctx, run)
	out.ClockPlausible = clockPlausible(s.Clock.Now(), s.MinYear)
	return out
}

// readThrottled czyta flagi firmware ze sysfs, a gdy ich nie ma, z `vcgencmd get_throttled`.
// Brak obu zrodel (np. nie-RPi) to false/false.
func (s *Sampler) readThrottled(ctx context.Context, sysPath string, run runFunc) (now, sinceBoot bool) {
	text, err := os.ReadFile(sysPath)
	if err != nil {
		cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
		defer cancel()
		text, err = run(cctx, "vcgencmd", "get_throttled")
		if err != nil {
			return false, false // nie-RPi albo brak vcgencmd: nic do zglaszania
		}
	}
	now, sinceBoot, _ = parseThrottled(string(text))
	return now, sinceBoot
}

// readCan pyta `ip` o stan interfejsu CAN. Polecenie, ktore konczy sie kodem != 0 (np.
// "Device does not exist"), oznacza interfejs w dol; niemozliwosc uruchomienia `ip` to
// brak wiedzy, nie awaria magistrali.
func (s *Sampler) readCan(ctx context.Context, run runFunc) (healthGrpc.CanBusState, uint32) {
	cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()
	b, err := run(cctx, "ip", "-details", "-json", "link", "show", s.CanIface)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return healthGrpc.CanBusState_CAN_BUS_STATE_IFACE_DOWN, 0
		}
		s.warnOnce("can state", err)
		return healthGrpc.CanBusState_CAN_BUS_STATE_UNSPECIFIED, 0
	}
	state, restarts, err := parseIPLink(b)
	if err != nil {
		s.warnOnce("can state", err)
		return healthGrpc.CanBusState_CAN_BUS_STATE_UNSPECIFIED, 0
	}
	return state, restarts
}

// warnOnce loguje problem z danym zrodlem tylko raz, zeby sondowanie co 1 s nie zalewalo journala.
func (s *Sampler) warnOnce(source string, err error) {
	if s.warned == nil {
		s.warned = make(map[string]bool)
	}
	if s.warned[source] {
		return
	}
	s.warned[source] = true
	slog.Warn("metric unavailable", "metric", source, "err", err)
}

// parseThermal parsuje temperature w milistopniach Celsjusza (thermal_zone0/temp).
func parseThermal(s string) (float64, bool) {
	m, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, false
	}
	return float64(m) / 1000, true
}

// parseThrottled parsuje get_throttled: "0x50005" (sysfs, hex z albo bez 0x) albo
// "throttled=0x50005" (vcgencmd). Bit 0 = niskie napiecie teraz, bit 16 = od startu.
func parseThrottled(s string) (underVoltageNow, sinceBoot, ok bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "throttled=")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return false, false, false
	}
	return v&throttledUnderVoltageNow != 0, v&throttledUnderVoltageSeen != 0, true
}

// parseMemAvailableMB wyciaga MemAvailable z /proc/meminfo (kB) i zwraca MB.
func parseMemAvailableMB(meminfo string) (uint32, bool) {
	for line := range strings.Lines(meminfo) {
		rest, found := strings.CutPrefix(line, "MemAvailable:")
		if !found {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0, false
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0, false
		}
		return uint32(kb / 1024), true
	}
	return 0, false
}

// diskFreePct to procent miejsca dostepnego dla zwyklego uzytkownika (Bavail).
func diskFreePct(bavail, blocks uint64) float64 {
	if blocks == 0 {
		return 0
	}
	return float64(bavail) / float64(blocks) * 100
}

// clockPlausible: zegar scienny jest wiarygodny, gdy rok >= minYear (po utracie zasilania RTC
// Raspberry Pi startuje z 1970 albo z data obrazu systemu).
func clockPlausible(t time.Time, minYear int) bool { return t.Year() >= minYear }

// ipLink to czesc wyjscia `ip -details -json link show <iface>`, ktora nas interesuje.
type ipLink struct {
	Flags    []string `json:"flags"`
	Linkinfo struct {
		InfoData struct {
			State    string `json:"state"`
			Restarts uint32 `json:"restarts"`
		} `json:"info_data"`
	} `json:"linkinfo"`
}

// parseIPLink mapuje wyjscie `ip -details -json link show` na stan magistrali i liczbe
// restartow. Interfejs bez flagi UP to IFACE_DOWN. vcan nie ma linkinfo.info_data.state, wiec
// w gorze jest ERROR_ACTIVE. Nieznany stan (np. SLEEPING) to UNSPECIFIED.
func parseIPLink(data []byte) (healthGrpc.CanBusState, uint32, error) {
	var links []ipLink
	if err := json.Unmarshal(data, &links); err != nil {
		return 0, 0, fmt.Errorf("parse ip output: %w", err)
	}
	if len(links) == 0 {
		return 0, 0, errors.New("parse ip output: no interface in the output")
	}
	l := links[0]
	restarts := l.Linkinfo.InfoData.Restarts
	if !slices.Contains(l.Flags, "UP") {
		return healthGrpc.CanBusState_CAN_BUS_STATE_IFACE_DOWN, restarts, nil
	}
	switch l.Linkinfo.InfoData.State {
	case "", "ERROR-ACTIVE":
		return healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_ACTIVE, restarts, nil
	case "ERROR-WARNING":
		return healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_WARNING, restarts, nil
	case "ERROR-PASSIVE":
		return healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_PASSIVE, restarts, nil
	case "BUS-OFF":
		return healthGrpc.CanBusState_CAN_BUS_STATE_BUS_OFF, restarts, nil
	case "STOPPED":
		return healthGrpc.CanBusState_CAN_BUS_STATE_IFACE_DOWN, restarts, nil
	}
	return healthGrpc.CanBusState_CAN_BUS_STATE_UNSPECIFIED, restarts, nil
}

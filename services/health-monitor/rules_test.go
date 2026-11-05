package main

import (
	"fmt"
	"slices"
	"testing"
	"time"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

const (
	sec = int64(time.Second)
	// Zegar monotoniczny w testach: "teraz" = 100 000 s od startu systemu, monitor wstal 10 s temu.
	testNow   = 100_000 * sec
	testStart = testNow - 10*sec
)

var (
	stOK       = healthGrpc.HealthState_HEALTH_STATE_OK
	stDegraded = healthGrpc.HealthState_HEALTH_STATE_DEGRADED
	stFailed   = healthGrpc.HealthState_HEALTH_STATE_FAILED
	stOffline  = healthGrpc.HealthState_HEALTH_STATE_OFFLINE
	stStopping = healthGrpc.HealthState_HEALTH_STATE_STOPPING
	stStarting = healthGrpc.HealthState_HEALTH_STATE_STARTING
)

func testConfig() Config {
	return Config{
		Critical:         []string{"can-bridge", "vehicle-state"},
		Normal:           []string{"data-logger", "telemetry-uplink"},
		Periodic:         map[string]time.Duration{"data-archiver": 4 * time.Hour},
		HeartbeatTimeout: 3 * time.Second,
		CPUTempWarnC:     80,
		DiskFreeWarnPct:  10,
	}
}

// live to usluga ze strumieniem otwartym, ktora zameldowala sie ageMs temu.
func live(state healthGrpc.HealthState, ageMs int64, gauges map[string]float64) ServiceObs {
	seen := testNow - ageMs*int64(time.Millisecond)
	o := ServiceObs{
		Report:       &healthGrpc.ServiceHealth{State: state, Gauges: gauges},
		LastSeenMono: seen,
		StreamOpen:   true,
	}
	if state == stOK {
		o.LastOKMono = seen
	}
	return o
}

// healthyServices to wszystkie usluge z konfiguracji w stanie OK i swiezym raporcie.
func healthyServices() map[string]ServiceObs {
	return map[string]ServiceObs{
		"can-bridge":       live(stOK, 100, map[string]float64{"last_frame_age_ms": 5}),
		"vehicle-state":    live(stOK, 100, nil),
		"data-logger":      live(stOK, 100, nil),
		"telemetry-uplink": live(stOK, 100, nil),
		// zadanie okresowe: ostatni udany przebieg 1 h temu, strumienia juz nie ma
		"data-archiver": {
			Report:       &healthGrpc.ServiceHealth{State: stOK},
			LastSeenMono: testNow - 3600*sec,
			LastOKMono:   testNow - 3600*sec,
		},
	}
}

func healthySample() *Sample {
	return &Sample{
		CPUTempC: 55, CPUTempOK: true,
		MemAvailableMB: 900,
		DiskFreePct:    60, DiskOK: true,
		CAN:            healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_ACTIVE,
		ClockPlausible: true,
	}
}

type scenario struct {
	services map[string]ServiceObs
	sample   *Sample
}

func baseline() scenario { return scenario{healthyServices(), healthySample()} }

func (sc scenario) eval() *healthGrpc.SystemHealth {
	return Evaluate(testConfig(), Input{Services: sc.services, Sample: sc.sample, NowMono: testNow, StartMono: testStart})
}

type warn struct {
	code uint32
	sev  healthGrpc.WarningSeverity
	text string
}

func warnings(sh *healthGrpc.SystemHealth) []warn {
	var out []warn
	for _, w := range sh.GetWarnings() {
		out = append(out, warn{w.GetCode(), w.GetSeverityLevel(), w.GetText()})
	}
	return out
}

func summary(sh *healthGrpc.SystemHealth, name string) *healthGrpc.ServiceSummary {
	for _, s := range sh.GetServices() {
		if s.GetService() == name {
			return s
		}
	}
	return nil
}

func TestEvaluateHealthySystem(t *testing.T) {
	sh := baseline().eval()
	if sh.GetOverall() != stOK {
		t.Fatalf("overall = %v, want OK (warnings %v)", sh.GetOverall(), warnings(sh))
	}
	if len(sh.GetWarnings()) != 0 {
		t.Fatalf("warnings = %v, want none", warnings(sh))
	}
}

// Tabela regul z docs/plan/06-health-monitor.md, jeden wiersz = jeden przypadek.
func TestEvaluateRules(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*scenario)
		overall healthGrpc.HealthState
		want    []warn
	}{
		{
			name:    "1 critical service never reported",
			mutate:  func(sc *scenario) { delete(sc.services, "vehicle-state") },
			overall: stFailed,
			want:    []warn{{1, sevFailed, "Awaria systemu danych"}},
		},
		{
			name:    "1 critical service FAILED",
			mutate:  func(sc *scenario) { sc.services["vehicle-state"] = live(stFailed, 100, nil) },
			overall: stFailed,
			want:    []warn{{1, sevFailed, "Awaria systemu danych"}},
		},
		{
			name: "1 two critical services down give one warning",
			mutate: func(sc *scenario) {
				delete(sc.services, "vehicle-state")
				o := sc.services["can-bridge"]
				o.StreamOpen = false
				sc.services["can-bridge"] = o
			},
			overall: stFailed,
			want:    []warn{{1, sevFailed, "Awaria systemu danych"}},
		},
		{
			name: "2 can-bridge OK but last frame 2001 ms ago",
			mutate: func(sc *scenario) {
				sc.services["can-bridge"] = live(stOK, 100, map[string]float64{"last_frame_age_ms": 2001})
			},
			overall: stFailed,
			want:    []warn{{2, sevFailed, "Brak danych z magistrali CAN"}},
		},
		{
			name: "2 last frame exactly 2000 ms ago is still fine",
			mutate: func(sc *scenario) {
				sc.services["can-bridge"] = live(stOK, 100, map[string]float64{"last_frame_age_ms": 2000})
			},
			overall: stOK,
		},
		{
			name:    "2 can-bridge without the gauge gives no verdict",
			mutate:  func(sc *scenario) { sc.services["can-bridge"] = live(stOK, 100, nil) },
			overall: stOK,
		},
		{
			name: "2 offline can-bridge is rule 1 only, its stale gauge is ignored",
			mutate: func(sc *scenario) {
				o := live(stOK, 100, map[string]float64{"last_frame_age_ms": 9000})
				o.StreamOpen = false
				sc.services["can-bridge"] = o
			},
			overall: stFailed,
			want:    []warn{{1, sevFailed, "Awaria systemu danych"}},
		},
		{
			name:    "3 CAN BUS_OFF",
			mutate:  func(sc *scenario) { sc.sample.CAN = healthGrpc.CanBusState_CAN_BUS_STATE_BUS_OFF },
			overall: stFailed,
			want:    []warn{{3, sevFailed, "Magistrala CAN wyłączona"}},
		},
		{
			name:    "3 CAN interface down",
			mutate:  func(sc *scenario) { sc.sample.CAN = healthGrpc.CanBusState_CAN_BUS_STATE_IFACE_DOWN },
			overall: stFailed,
			want:    []warn{{3, sevFailed, "Magistrala CAN wyłączona"}},
		},
		{
			name:    "4 CAN ERROR_PASSIVE",
			mutate:  func(sc *scenario) { sc.sample.CAN = healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_PASSIVE },
			overall: stDegraded,
			want:    []warn{{4, sevDegraded, "Błędy na magistrali CAN"}},
		},
		{
			name:    "4 CAN ERROR_WARNING is not a rule",
			mutate:  func(sc *scenario) { sc.sample.CAN = healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_WARNING },
			overall: stOK,
		},
		{
			name:    "4 unknown CAN state (no sample of the interface) is not a rule",
			mutate:  func(sc *scenario) { sc.sample.CAN = healthGrpc.CanBusState_CAN_BUS_STATE_UNSPECIFIED },
			overall: stOK,
		},
		{
			name:    "5 data-logger offline",
			mutate:  func(sc *scenario) { delete(sc.services, "data-logger") },
			overall: stDegraded,
			want:    []warn{{5, sevDegraded, "Zapis logów nie działa"}},
		},
		{
			name:    "5 data-logger FAILED",
			mutate:  func(sc *scenario) { sc.services["data-logger"] = live(stFailed, 100, nil) },
			overall: stDegraded,
			want:    []warn{{5, sevDegraded, "Zapis logów nie działa"}},
		},
		{
			name:    "6 other normal service FAILED names the service",
			mutate:  func(sc *scenario) { sc.services["telemetry-uplink"] = live(stFailed, 100, nil) },
			overall: stDegraded,
			want:    []warn{{6, sevDegraded, "Usługa telemetry-uplink nie działa"}},
		},
		{
			name:    "7 CPU 80.1 C",
			mutate:  func(sc *scenario) { sc.sample.CPUTempC = 80.1 },
			overall: stDegraded,
			want:    []warn{{7, sevDegraded, "Wysoka temperatura komputera"}},
		},
		{
			name:    "7 CPU exactly 80 C is fine",
			mutate:  func(sc *scenario) { sc.sample.CPUTempC = 80 },
			overall: stOK,
		},
		{
			name:    "7 unreadable CPU temperature is no verdict",
			mutate:  func(sc *scenario) { sc.sample.CPUTempC, sc.sample.CPUTempOK = 0, false },
			overall: stOK,
		},
		{
			name:    "8 under-voltage now",
			mutate:  func(sc *scenario) { sc.sample.UnderVoltageNow = true },
			overall: stDegraded,
			want:    []warn{{8, sevDegraded, "Niskie napięcie zasilania komputera"}},
		},
		{
			name:    "8 under-voltage since boot only is not a warning",
			mutate:  func(sc *scenario) { sc.sample.ThrottledSinceBoot = true },
			overall: stOK,
		},
		{
			name:    "9 disk free 9.9 percent is metrics only",
			mutate:  func(sc *scenario) { sc.sample.DiskFreePct = 9.9 },
			overall: stDegraded,
			want:    []warn{{9, sevDegraded, ""}},
		},
		{
			name:    "9 disk free exactly 10 percent is fine",
			mutate:  func(sc *scenario) { sc.sample.DiskFreePct = 10 },
			overall: stOK,
		},
		{
			name:    "9 unreadable disk is no verdict",
			mutate:  func(sc *scenario) { sc.sample.DiskFreePct, sc.sample.DiskOK = 0, false },
			overall: stOK,
		},
		{
			name:    "10 clock implausible is metrics only",
			mutate:  func(sc *scenario) { sc.sample.ClockPlausible = false },
			overall: stDegraded,
			want:    []warn{{10, sevDegraded, ""}},
		},
		{
			// test #5 z planu: ostatni OK 13 h temu, okres 4 h (3 okresy = 12 h)
			name: "11 data-archiver last OK 13 h ago, period 4 h",
			mutate: func(sc *scenario) {
				sc.services["data-archiver"] = ServiceObs{
					Report:       &healthGrpc.ServiceHealth{State: stOK},
					LastSeenMono: testNow - 13*3600*sec,
					LastOKMono:   testNow - 13*3600*sec,
				}
			},
			overall: stDegraded,
			want:    []warn{{11, sevDegraded, ""}},
		},
		{
			name: "11 data-archiver last OK 11 h ago is still on time",
			mutate: func(sc *scenario) {
				sc.services["data-archiver"] = ServiceObs{LastSeenMono: testNow - 11*3600*sec, LastOKMono: testNow - 11*3600*sec, Report: &healthGrpc.ServiceHealth{State: stOK}}
			},
			overall: stOK,
		},
		{
			// monitor wstal 10 s temu, wiec zadanie okresowe ma jeszcze 3 okresy na pierwszy raport
			name:    "11 data-archiver never reported, monitor just started",
			mutate:  func(sc *scenario) { delete(sc.services, "data-archiver") },
			overall: stOK,
		},
		{
			name:    "any service DEGRADED degrades the system without a warning",
			mutate:  func(sc *scenario) { sc.services["vehicle-state"] = live(stDegraded, 100, nil) },
			overall: stDegraded,
		},
		{
			name: "an unlisted service that reports DEGRADED degrades the system",
			mutate: func(sc *scenario) {
				sc.services["extra"] = live(stDegraded, 100, nil)
			},
			overall: stDegraded,
		},
		{
			name: "an unlisted service that went OFFLINE does not",
			mutate: func(sc *scenario) {
				o := live(stOK, 100, nil)
				o.StreamOpen = false
				sc.services["extra"] = o
			},
			overall: stOK,
		},
		{
			name:    "STARTING critical service is not a failure",
			mutate:  func(sc *scenario) { sc.services["vehicle-state"] = live(stStarting, 100, nil) },
			overall: stOK,
		},
		{
			name:    "no sample yet: system rules are skipped",
			mutate:  func(sc *scenario) { sc.sample = nil },
			overall: stOK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sc := baseline()
			tt.mutate(&sc)
			sh := sc.eval()
			if sh.GetOverall() != tt.overall {
				t.Errorf("overall = %v, want %v (warnings %v)", sh.GetOverall(), tt.overall, warnings(sh))
			}
			if got := warnings(sh); !slices.Equal(got, tt.want) {
				t.Errorf("warnings = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEvaluateWorstWinsAndSortsWarnings(t *testing.T) {
	sc := baseline()
	sc.sample.CPUTempC = 90                                                      // 7 DEGRADED
	sc.sample.UnderVoltageNow = true                                             // 8 DEGRADED
	sc.sample.DiskFreePct = 1                                                    // 9 DEGRADED
	sc.sample.CAN = healthGrpc.CanBusState_CAN_BUS_STATE_BUS_OFF                 // 3 FAILED
	delete(sc.services, "telemetry-uplink")                                      // 6 DEGRADED
	delete(sc.services, "data-logger")                                           // 5 DEGRADED
	sc.services["vehicle-state"] = live(stFailed, 100, nil)                      // 1 FAILED
	sc.services["data-archiver"] = ServiceObs{LastOKMono: testNow - 99*3600*sec} // 11 DEGRADED
	sh := sc.eval()

	if sh.GetOverall() != stFailed {
		t.Fatalf("overall = %v, want FAILED", sh.GetOverall())
	}
	want := []warn{
		{1, sevFailed, "Awaria systemu danych"},
		{3, sevFailed, "Magistrala CAN wyłączona"},
		{5, sevDegraded, "Zapis logów nie działa"},
		{6, sevDegraded, "Usługa telemetry-uplink nie działa"},
		{7, sevDegraded, "Wysoka temperatura komputera"},
		{8, sevDegraded, "Niskie napięcie zasilania komputera"},
		{9, sevDegraded, ""},
		{11, sevDegraded, ""},
	}
	if got := warnings(sh); !slices.Equal(got, want) {
		t.Fatalf("warnings:\n got  %v\n want %v", got, want)
	}
}

func TestEvaluateWarningsOfOneCodeAreOrderedByService(t *testing.T) {
	cfg := testConfig()
	cfg.Normal = []string{"zeta", "alpha", "data-logger"}
	sc := baseline()
	sc.services["zeta"] = live(stFailed, 100, nil)
	sc.services["alpha"] = live(stFailed, 100, nil)
	sh := Evaluate(cfg, Input{Services: sc.services, Sample: sc.sample, NowMono: testNow, StartMono: testStart})
	want := []warn{
		{6, sevDegraded, "Usługa alpha nie działa"},
		{6, sevDegraded, "Usługa zeta nie działa"},
	}
	if got := warnings(sh); !slices.Equal(got, want) {
		t.Fatalf("warnings = %v, want %v", got, want)
	}
}

func TestEvaluateDoesNotUseDeprecatedSeverityString(t *testing.T) {
	sc := baseline()
	sc.sample.CAN = healthGrpc.CanBusState_CAN_BUS_STATE_BUS_OFF
	for _, w := range sc.eval().GetWarnings() {
		if w.GetSeverity() != "" { //nolint:staticcheck // sprawdzamy, ze zdeprecjonowane pole zostaje puste
			t.Errorf("deprecated severity string set: %q", w.GetSeverity()) //nolint:staticcheck
		}
	}
}

// Testy cyklu zycia z planu (#1-#4): stan uslugi w services[x].state.
func TestServiceLifecycleStates(t *testing.T) {
	tests := []struct {
		name string
		obs  ServiceObs
		want healthGrpc.HealthState
	}{
		{"1 streams OK every 1 s", live(stOK, 1000, nil), stOK},
		{"1 reports degraded", live(stDegraded, 100, nil), stDegraded},
		{"2 stream closed", func() ServiceObs { o := live(stOK, 100, nil); o.StreamOpen = false; return o }(), stOffline},
		{"3 stream open but silent 2.9 s", live(stOK, 2900, nil), stOK},
		{"3 stream open but silent 3.1 s", live(stOK, 3100, nil), stOffline},
		{"4 STOPPING while the stream is open", live(stStopping, 100, nil), stStopping},
		{"4 STOPPING then closed", func() ServiceObs { o := live(stStopping, 100, nil); o.StreamOpen = false; return o }(), stOffline},
		{"never reported", ServiceObs{}, stOffline},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sc := baseline()
			sc.services["data-logger"] = tt.obs
			s := summary(sc.eval(), "data-logger")
			if s == nil {
				t.Fatal("data-logger missing in services")
			}
			if s.GetState() != tt.want {
				t.Errorf("state = %v, want %v", s.GetState(), tt.want)
			}
		})
	}
}

func TestServiceSummaryFields(t *testing.T) {
	sc := baseline()
	o := live(stDegraded, 1500, nil)
	o.Report.Reason = "bridge slow"
	sc.services["data-logger"] = o
	delete(sc.services, "telemetry-uplink")
	sh := sc.eval()

	if s := summary(sh, "data-logger"); s.GetReason() != "bridge slow" || s.GetLastSeenAgeMs() != 1500 {
		t.Errorf("data-logger summary = %v, want reason %q age 1500 ms", s, "bridge slow")
	}
	s := summary(sh, "telemetry-uplink")
	if s == nil || s.GetState() != stOffline || s.GetLastSeenAgeMs() != 0 || s.GetReason() == "" {
		t.Errorf("never-reported summary = %v, want OFFLINE, age 0 and a reason", s)
	}
	// wszystkie oczekiwane uslugi sa na liscie, takze te bez raportu
	for _, name := range []string{"can-bridge", "vehicle-state", "data-logger", "telemetry-uplink", "data-archiver"} {
		if summary(sh, name) == nil {
			t.Errorf("service %s missing in summary", name)
		}
	}
}

func TestServicesAreSortedByName(t *testing.T) {
	sh := baseline().eval()
	var names []string
	for _, s := range sh.GetServices() {
		names = append(names, s.GetService())
	}
	if !slices.IsSorted(names) {
		t.Errorf("services not sorted: %v", names)
	}
}

func TestPeriodicJobStates(t *testing.T) {
	tests := []struct {
		name        string
		obs         *ServiceObs
		want        healthGrpc.HealthState
		wantRunAgeS uint64
	}{
		{
			name:        "idle between runs is not OFFLINE",
			obs:         &ServiceObs{Report: &healthGrpc.ServiceHealth{State: stOK}, LastSeenMono: testNow - 3600*sec, LastOKMono: testNow - 3600*sec},
			want:        stOK,
			wantRunAgeS: 3600,
		},
		{
			name:        "13 h without a successful run is DEGRADED",
			obs:         &ServiceObs{Report: &healthGrpc.ServiceHealth{State: stOK}, LastSeenMono: testNow - 13*3600*sec, LastOKMono: testNow - 13*3600*sec},
			want:        stDegraded,
			wantRunAgeS: 13 * 3600,
		},
		{
			name:        "running now and reporting OK",
			obs:         &ServiceObs{Report: &healthGrpc.ServiceHealth{State: stOK}, LastSeenMono: testNow - 500*int64(time.Millisecond), LastOKMono: testNow - 500*int64(time.Millisecond), StreamOpen: true},
			want:        stOK,
			wantRunAgeS: 0,
		},
		{
			name:        "running now but FAILED, last success on time",
			obs:         &ServiceObs{Report: &healthGrpc.ServiceHealth{State: stFailed, Reason: "disk full"}, LastSeenMono: testNow - 500*int64(time.Millisecond), LastOKMono: testNow - 2*3600*sec, StreamOpen: true},
			want:        stDegraded,
			wantRunAgeS: 2 * 3600,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sc := baseline()
			sc.services["data-archiver"] = *tt.obs
			s := summary(sc.eval(), "data-archiver")
			if s.GetState() != tt.want {
				t.Errorf("state = %v, want %v", s.GetState(), tt.want)
			}
			if s.GetLastRunAgeS() != tt.wantRunAgeS {
				t.Errorf("last_run_age_s = %d, want %d", s.GetLastRunAgeS(), tt.wantRunAgeS)
			}
		})
	}
}

func TestPeriodicJobNeverReportedIsMeasuredFromMonitorStart(t *testing.T) {
	cfg := testConfig()
	sc := baseline()
	delete(sc.services, "data-archiver")
	// monitor wstal 13 h temu i zadanie ani razu sie nie zameldowalo
	sh := Evaluate(cfg, Input{Services: sc.services, Sample: sc.sample, NowMono: testNow, StartMono: testNow - 13*3600*sec})
	if got, want := warnings(sh), []warn{{11, sevDegraded, ""}}; !slices.Equal(got, want) {
		t.Fatalf("warnings = %v, want %v", got, want)
	}
	if s := summary(sh, "data-archiver"); s.GetState() != stDegraded || s.GetLastRunAgeS() != 13*3600 {
		t.Errorf("summary = %v, want DEGRADED, last_run_age_s 46800", s)
	}
}

func TestEvaluateCopiesSystemMetrics(t *testing.T) {
	sc := baseline()
	sc.sample = &Sample{
		CPUTempC: 61.5, CPUTempOK: true,
		UnderVoltageNow: false, ThrottledSinceBoot: true,
		MemAvailableMB: 1234,
		DiskFreePct:    42.5, DiskOK: true,
		CAN: healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_WARNING, CANRestarts: 3,
		ClockPlausible: true,
	}
	sh := sc.eval()
	got := fmt.Sprint(sh.GetCpuTempC(), sh.GetThrottledNow(), sh.GetThrottledSinceBoot(), sh.GetMemAvailableMb(),
		sh.GetDataDiskFreePct(), sh.GetCanState(), sh.GetCanRestarts(), sh.GetClockPlausible())
	want := fmt.Sprint(61.5, false, true, uint32(1234), 42.5, healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_WARNING, uint32(3), true)
	if got != want {
		t.Errorf("metrics = %s, want %s", got, want)
	}
}

func TestEvaluateIsPure(t *testing.T) {
	sc := baseline()
	sc.sample.CAN = healthGrpc.CanBusState_CAN_BUS_STATE_BUS_OFF
	a, b := sc.eval(), sc.eval()
	if fmt.Sprint(warnings(a)) != fmt.Sprint(warnings(b)) || a.GetOverall() != b.GetOverall() {
		t.Fatal("Evaluate returned different results for the same input")
	}
}

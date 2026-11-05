package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

// Kody ostrzezen (Warning.code). Numeracja jak w tabeli regul w docs/plan/06-health-monitor.md;
// reguly 9-11 wchodza do metryk i do listy ostrzezen z pustym tekstem (kierowcy nic nie mowia).
const (
	CodeCriticalDown  uint32 = 1  // usluga krytyczna OFFLINE/FAILED
	CodeNoCanFrames   uint32 = 2  // can-bridge zyje, ale nie podaje ramek
	CodeCanBusOff     uint32 = 3  // BUS-OFF albo interfejs w dol
	CodeCanErrPassive uint32 = 4  // ERROR-PASSIVE
	CodeLoggerDown    uint32 = 5  // data-logger OFFLINE/FAILED
	CodeServiceDown   uint32 = 6  // inna zwykla usluga OFFLINE/FAILED
	CodeCPUHot        uint32 = 7  // temperatura CPU powyzej progu
	CodeUnderVoltage  uint32 = 8  // za niskie napiecie teraz
	CodeDiskLow       uint32 = 9  // malo wolnego miejsca
	CodeClockBad      uint32 = 10 // zegar niewiarygodny
	CodeJobOverdue    uint32 = 11 // zadanie okresowe nie biegnie
)

var (
	sevDegraded = healthGrpc.WarningSeverity_WARNING_SEVERITY_DEGRADED
	sevFailed   = healthGrpc.WarningSeverity_WARNING_SEVERITY_FAILED
)

const (
	// bridgeService i gaugeLastFrameAgeMs: gauge, ktory can-bridge raportuje przez perlakit/status.
	bridgeService       = "can-bridge"
	gaugeLastFrameAgeMs = "last_frame_age_ms"
	maxFrameAgeMs       = 2000

	loggerService = "data-logger"

	// overduePeriods to liczba okresow bez udanego przebiegu, po ktorej zadanie jest spoznione.
	overduePeriods = 3
)

// Teksty dla kierowcy (po polsku).
const (
	textCriticalDown = "Awaria systemu danych"
	textNoCanFrames  = "Brak danych z magistrali CAN"
	textCanBusOff    = "Magistrala CAN wyłączona"
	textCanPassive   = "Błędy na magistrali CAN"
	textLoggerDown   = "Zapis logów nie działa"
	textCPUHot       = "Wysoka temperatura komputera"
	textUnderVoltage = "Niskie napięcie zasilania komputera"
)

// Config to ustawienia regul (z flag).
type Config struct {
	Critical         []string                 // OFFLINE/FAILED => overall FAILED
	Normal           []string                 // OFFLINE/FAILED => DEGRADED
	Periodic         map[string]time.Duration // zadania okresowe: nazwa => okres
	HeartbeatTimeout time.Duration            // brak raportu dluzej => OFFLINE
	CPUTempWarnC     float64
	DiskFreeWarnPct  float64
}

// ServiceObs to obserwacja jednej uslugi: ostatni raport i stan jej strumienia Report.
type ServiceObs struct {
	Report       *healthGrpc.ServiceHealth // ostatni raport, nil = nigdy sie nie zameldowala
	LastSeenMono int64                     // czas (mono, ns) ostatniego raportu
	LastOKMono   int64                     // czas (mono, ns) ostatniego raportu ze stanem OK, 0 = brak
	StreamOpen   bool                      // strumien Report jest otwarty
}

// Sample to jedna probka metryk systemowych (sysinfo.go). Pola *OK mowia, czy metryka
// zostala odczytana; nieodczytana nie wywoluje ostrzezen.
type Sample struct {
	CPUTempC           float64
	CPUTempOK          bool
	UnderVoltageNow    bool
	ThrottledSinceBoot bool
	MemAvailableMB     uint32
	DiskFreePct        float64
	DiskOK             bool
	CAN                healthGrpc.CanBusState // UNSPECIFIED = nieznany
	CANRestarts        uint32
	ClockPlausible     bool
}

// Input to wszystko, czego Evaluate potrzebuje: obserwacje uslug, ostatnia probka systemu
// (nil = jeszcze nie zmierzona, reguly systemowe sa pomijane) i czas.
type Input struct {
	Services  map[string]ServiceObs
	Sample    *Sample
	NowMono   int64 // ns, zegar monotoniczny
	StartMono int64 // ns, start monitora: punkt odniesienia dla zadan okresowych bez raportu
}

type warning struct {
	code uint32
	sev  healthGrpc.WarningSeverity
	text string
	name string // usluga, tylko do deterministycznego porzadku
}

// Evaluate to czysty rdzen: stan uslug i metryki na wejsciu, SystemHealth bez naglowka na
// wyjsciu. Nie czyta zegara, dysku ani sieci. Overall to najgorszy stan z regul, ostrzezenia
// sa posortowane wg wagi (FAILED przed DEGRADED), potem kodu i nazwy uslugi.
func Evaluate(cfg Config, in Input) *healthGrpc.SystemHealth {
	names := serviceNames(cfg, in.Services)
	states := make(map[string]serviceView, len(names))
	summaries := make([]*healthGrpc.ServiceSummary, 0, len(names))
	for _, name := range names {
		v := judge(cfg, name, in.Services[name], in.NowMono, in.StartMono)
		states[name] = v
		summaries = append(summaries, v.summary)
	}

	var warns []warning
	add := func(code uint32, sev healthGrpc.WarningSeverity, text, name string) {
		warns = append(warns, warning{code, sev, text, name})
	}
	down := func(name string) bool {
		s := states[name].summary.GetState()
		return s == healthGrpc.HealthState_HEALTH_STATE_OFFLINE || s == healthGrpc.HealthState_HEALTH_STATE_FAILED
	}

	// 1: usluga krytyczna. Jedno ostrzezenie, bez wzgledu na liczbe uslug.
	for _, name := range cfg.Critical {
		if down(name) {
			add(CodeCriticalDown, sevFailed, textCriticalDown, "")
			break
		}
	}
	// 2: can-bridge zyje, ale od ponad 2 s nie widzial ramki. Brak gauge'a = brak werdyktu.
	if v, ok := states[bridgeService]; ok && v.summary.GetState() == healthGrpc.HealthState_HEALTH_STATE_OK {
		if age, ok := v.gauges[gaugeLastFrameAgeMs]; ok && age > maxFrameAgeMs {
			add(CodeNoCanFrames, sevFailed, textNoCanFrames, bridgeService)
		}
	}
	// 5, 6: zwykle uslugi (usluga z listy krytycznych jest juz objeta regula 1).
	for _, name := range cfg.Normal {
		if slices.Contains(cfg.Critical, name) || !down(name) {
			continue
		}
		if name == loggerService {
			add(CodeLoggerDown, sevDegraded, textLoggerDown, name)
		} else {
			add(CodeServiceDown, sevDegraded, "Usługa "+name+" nie działa", name)
		}
	}
	// 11: zadania okresowe.
	for name := range cfg.Periodic {
		if states[name].overdue {
			add(CodeJobOverdue, sevDegraded, "", name)
		}
	}

	out := &healthGrpc.SystemHealth{}
	if s := in.Sample; s != nil {
		if s.CPUTempOK {
			out.CpuTempC = s.CPUTempC
		}
		out.ThrottledNow = s.UnderVoltageNow
		out.ThrottledSinceBoot = s.ThrottledSinceBoot
		out.MemAvailableMb = s.MemAvailableMB
		if s.DiskOK {
			out.DataDiskFreePct = s.DiskFreePct
		}
		out.CanState = s.CAN
		out.CanRestarts = s.CANRestarts
		out.ClockPlausible = s.ClockPlausible

		switch s.CAN {
		case healthGrpc.CanBusState_CAN_BUS_STATE_BUS_OFF, healthGrpc.CanBusState_CAN_BUS_STATE_IFACE_DOWN:
			add(CodeCanBusOff, sevFailed, textCanBusOff, "")
		case healthGrpc.CanBusState_CAN_BUS_STATE_ERROR_PASSIVE:
			add(CodeCanErrPassive, sevDegraded, textCanPassive, "")
		}
		if s.CPUTempOK && s.CPUTempC > cfg.CPUTempWarnC {
			add(CodeCPUHot, sevDegraded, textCPUHot, "")
		}
		if s.UnderVoltageNow {
			add(CodeUnderVoltage, sevDegraded, textUnderVoltage, "")
		}
		if s.DiskOK && s.DiskFreePct < cfg.DiskFreeWarnPct {
			add(CodeDiskLow, sevDegraded, "", "")
		}
		if !s.ClockPlausible {
			add(CodeClockBad, sevDegraded, "", "")
		}
	}

	slices.SortFunc(warns, func(a, b warning) int {
		if a.sev != b.sev {
			return int(b.sev) - int(a.sev) // FAILED przed DEGRADED
		}
		if a.code != b.code {
			return int(a.code) - int(b.code)
		}
		return strings.Compare(a.name, b.name)
	})

	out.Overall = healthGrpc.HealthState_HEALTH_STATE_OK
	for _, v := range states {
		// "usluga DEGRADED => DEGRADED"; FAILED uslugi niekrytycznej (np. spoza list) tez
		switch v.summary.GetState() {
		case healthGrpc.HealthState_HEALTH_STATE_DEGRADED, healthGrpc.HealthState_HEALTH_STATE_FAILED:
			out.Overall = healthGrpc.HealthState_HEALTH_STATE_DEGRADED
		}
	}
	for _, w := range warns {
		out.Warnings = append(out.Warnings, &healthGrpc.Warning{Code: w.code, Text: w.text, SeverityLevel: w.sev})
		switch w.sev {
		case sevFailed:
			out.Overall = healthGrpc.HealthState_HEALTH_STATE_FAILED
		case sevDegraded:
			if out.Overall != healthGrpc.HealthState_HEALTH_STATE_FAILED {
				out.Overall = healthGrpc.HealthState_HEALTH_STATE_DEGRADED
			}
		}
	}
	out.Services = summaries
	return out
}

// serviceView to ocena jednej uslugi.
type serviceView struct {
	summary *healthGrpc.ServiceSummary
	gauges  map[string]float64
	overdue bool // tylko zadania okresowe
}

// serviceNames to oczekiwane uslugi (z konfiguracji) plus kazda, ktora sie zameldowala.
func serviceNames(cfg Config, seen map[string]ServiceObs) []string {
	set := make(map[string]struct{})
	for _, n := range cfg.Critical {
		set[n] = struct{}{}
	}
	for _, n := range cfg.Normal {
		set[n] = struct{}{}
	}
	for n := range cfg.Periodic {
		set[n] = struct{}{}
	}
	for n := range seen {
		set[n] = struct{}{}
	}
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// judge ustala stan uslugi: z raportu, ale OFFLINE gdy nigdy sie nie zameldowala, strumien
// sie skonczyl albo cisza trwa dluzej niz HeartbeatTimeout. Zadanie okresowe jest oceniane
// po czasie ostatniego udanego raportu, a nie po obecnosci strumienia (miedzy przebiegami
// strumienia nie ma i to jest normalne).
func judge(cfg Config, name string, obs ServiceObs, now, start int64) serviceView {
	sum := &healthGrpc.ServiceSummary{Service: name}
	v := serviceView{summary: sum}
	if obs.Report != nil {
		sum.LastSeenAgeMs = ageNs(now, obs.LastSeenMono) / uint64(time.Millisecond)
		v.gauges = obs.Report.GetGauges()
	}
	fresh := obs.Report != nil && obs.StreamOpen && time.Duration(ageNs(now, obs.LastSeenMono)) <= cfg.HeartbeatTimeout

	if period, ok := cfg.Periodic[name]; ok {
		ref := obs.LastOKMono
		if ref == 0 {
			ref = start
		}
		age := time.Duration(ageNs(now, ref))
		sum.LastRunAgeS = uint64(age / time.Second)
		switch {
		case age > overduePeriods*period:
			v.overdue = true
			sum.State = healthGrpc.HealthState_HEALTH_STATE_DEGRADED
			if obs.LastOKMono == 0 {
				sum.Reason = fmt.Sprintf("no successful run since monitor start (%s ago)", age.Truncate(time.Second))
			} else {
				sum.Reason = fmt.Sprintf("no successful run for %s (period %s)", age.Truncate(time.Second), period)
			}
		case fresh:
			sum.State, sum.Reason = obs.Report.GetState(), obs.Report.GetReason()
			if sum.State == healthGrpc.HealthState_HEALTH_STATE_FAILED {
				sum.State = healthGrpc.HealthState_HEALTH_STATE_DEGRADED // nie krytyczna: najwyzej DEGRADED
			}
		default:
			sum.State = healthGrpc.HealthState_HEALTH_STATE_OK // bezczynna miedzy przebiegami
		}
		return v
	}

	switch {
	case obs.Report == nil:
		sum.State, sum.Reason = healthGrpc.HealthState_HEALTH_STATE_OFFLINE, "never reported"
	case !obs.StreamOpen:
		sum.State, sum.Reason = healthGrpc.HealthState_HEALTH_STATE_OFFLINE, "report stream closed"
	case !fresh:
		sum.State = healthGrpc.HealthState_HEALTH_STATE_OFFLINE
		sum.Reason = fmt.Sprintf("no report for %s", time.Duration(ageNs(now, obs.LastSeenMono)).Truncate(100*time.Millisecond))
	default:
		sum.State, sum.Reason = obs.Report.GetState(), obs.Report.GetReason()
	}
	return v
}

// ageNs to now-then w ns, nigdy ujemne.
func ageNs(now, then int64) uint64 {
	if now <= then {
		return 0
	}
	return uint64(now - then)
}

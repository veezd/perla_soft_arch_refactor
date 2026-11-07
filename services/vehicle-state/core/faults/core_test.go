package faults

import (
	"math"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	faultsGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/faults/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

const sec = int64(time.Second)

// wallBase to "czas scienny" zerowej chwili monotonicznej testu: unix_ns = wallBase + mono.
const wallBase = int64(1_700_000_000) * sec

// newCore tworzy rdzen z domyslna konfiguracja testowa; mut moze ja zmienic. Rdzen dostaje
// pierwszy tick w chwili 0, wiec okno startowe (domyslnie 5 s) liczy sie od 0, a testy
// poza oknem uzywaja chwil >= 10 s.
func newCore(t *testing.T, mut ...func(*Config)) *Core {
	t.Helper()
	cfg := Config{
		Suffixes:     []string{"_NODE", "_EMCY"},
		RawFallback:  true,
		StartupGrace: 5 * time.Second,
		MaxActive:    64,
	}
	for _, m := range mut {
		m(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.OnTick(0)
	return c
}

// errFrame buduje ramke z sygnalem Error_Code; czas scienny = wallBase + mono.
func errFrame(name string, code float64, mono int64) *canGrpc.Frame {
	return sigFrame(name, mono, &canGrpc.Signal{Name: "Error_Code", Value: code})
}

func sigFrame(name string, mono int64, sigs ...*canGrpc.Signal) *canGrpc.Frame {
	return &canGrpc.Frame{
		Name:           name,
		Signals:        sigs,
		Timestamp:      timestamppb.New(time.Unix(0, wallBase+mono)),
		ReceivedMonoNs: mono,
	}
}

// result to wyjscia jednego wywolania rdzenia, rozdzielone wedlug rodzaju.
type result struct {
	events []*faultsGrpc.FaultEvent
	active []*faultsGrpc.ActiveFaults
}

func split(t *testing.T, outs []core.Output) result {
	t.Helper()
	var r result
	for _, o := range outs {
		switch {
		case o.GetFaultsActive() != nil:
			r.active = append(r.active, o.GetFaultsActive())
		case o.GetFaultEvent() != nil:
			r.events = append(r.events, o.GetFaultEvent())
		default:
			t.Fatalf("unexpected output %v", o)
		}
	}
	return r
}

// feed podaje ramke rdzeniowi w chwili now (zwykle = f.ReceivedMonoNs).
func feed(t *testing.T, c *Core, f *canGrpc.Frame, now int64) result {
	t.Helper()
	return split(t, c.OnFrame(f, now))
}

func tick(t *testing.T, c *Core, now int64) result {
	t.Helper()
	return split(t, c.OnTick(now))
}

// lastActive zwraca ostatnie ActiveFaults z wyjsc albo nil.
func (r result) lastActive() *faultsGrpc.ActiveFaults {
	if len(r.active) == 0 {
		return nil
	}
	return r.active[len(r.active)-1]
}

type wantEvent struct {
	typ  faultsGrpc.FaultEventType
	code uint32
	prev *uint32
}

func u32(v uint32) *uint32 { return &v }

const (
	raised  = faultsGrpc.FaultEventType_FAULT_EVENT_TYPE_RAISED
	changed = faultsGrpc.FaultEventType_FAULT_EVENT_TYPE_CHANGED
	cleared = faultsGrpc.FaultEventType_FAULT_EVENT_TYPE_CLEARED
)

func checkEvents(t *testing.T, got []*faultsGrpc.FaultEvent, want []wantEvent) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("events = %d, want %d: %v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.GetType() != w.typ || g.GetFault().GetCode() != w.code {
			t.Errorf("event %d = %v code %#x, want %v code %#x", i, g.GetType(), g.GetFault().GetCode(), w.typ, w.code)
		}
		if (w.prev == nil) != (g.PreviousCode == nil) || (w.prev != nil && *w.prev != g.GetPreviousCode()) {
			t.Errorf("event %d previous_code = %v, want %v", i, g.PreviousCode, w.prev)
		}
	}
}

// Wiersze 1-5 i 13: kolejne ramki MPPT_NODE (Error_Code) i oczekiwane zdarzenia oraz stan aktywny.
func TestStateMachine(t *testing.T) {
	type wantActive struct {
		code        uint32
		occurrences uint32
	}
	tests := []struct {
		name       string
		codes      []float64
		wantEvents []wantEvent
		wantActive []wantActive
		wantBad    uint64
	}{
		{"1 code raises", []float64{0x1234},
			[]wantEvent{{raised, 0x1234, nil}}, []wantActive{{0x1234, 1}}, 0},
		{"2 same code counts occurrences", []float64{0x1234, 0x1234},
			[]wantEvent{{raised, 0x1234, nil}}, []wantActive{{0x1234, 2}}, 0},
		{"3 other code changes", []float64{0x1234, 0x2000},
			[]wantEvent{{raised, 0x1234, nil}, {changed, 0x2000, u32(0x1234)}}, []wantActive{{0x2000, 1}}, 0},
		{"4 code 0 clears", []float64{0x1234, 0},
			[]wantEvent{{raised, 0x1234, nil}, {cleared, 0x1234, nil}}, nil, 0},
		{"5 code 0 alone is nothing", []float64{0}, nil, nil, 0},
		{"13a negative code ignored", []float64{-1}, nil, nil, 1},
		{"13b fractional code ignored", []float64{1.5}, nil, nil, 1},
		{"13c NaN and Inf ignored", []float64{math.NaN(), math.Inf(1)}, nil, nil, 2},
		{"13d bad code does not clear", []float64{0x1234, -1},
			[]wantEvent{{raised, 0x1234, nil}}, []wantActive{{0x1234, 1}}, 1},
		{"cleared then raised again", []float64{5, 0, 5},
			[]wantEvent{{raised, 5, nil}, {cleared, 5, nil}, {raised, 5, nil}}, []wantActive{{5, 1}}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newCore(t)
			var events []*faultsGrpc.FaultEvent
			var active *faultsGrpc.ActiveFaults
			for i, code := range tc.codes {
				mono := (10 + int64(i)) * sec
				r := feed(t, c, errFrame("MPPT_NODE", code, mono), mono)
				events = append(events, r.events...)
				if a := r.lastActive(); a != nil {
					active = a
				}
			}
			checkEvents(t, events, tc.wantEvents)
			got := c.activeSnapshot()
			if len(got) != len(tc.wantActive) {
				t.Fatalf("active = %v, want %d faults", got, len(tc.wantActive))
			}
			for i, w := range tc.wantActive {
				if got[i].GetNode() != "MPPT" || got[i].GetFrameName() != "MPPT_NODE" ||
					got[i].GetCode() != w.code || got[i].GetOccurrences() != w.occurrences {
					t.Errorf("active[%d] = %v, want MPPT_NODE code %#x occurrences %d", i, got[i], w.code, w.occurrences)
				}
			}
			if got := c.Stats()["bad_code"]; got != tc.wantBad {
				t.Errorf("bad_code = %d, want %d", got, tc.wantBad)
			}
			// kazda zmiana zbioru (RAISED/CHANGED/CLEARED) daje ActiveFaults zgodny ze stanem
			if len(tc.wantEvents) > 0 {
				if active == nil || len(active.GetFaults()) != len(tc.wantActive) {
					t.Errorf("ActiveFaults after changes = %v, want %d faults", active, len(tc.wantActive))
				}
			}
		})
	}
}

func TestRepeatedFrameEmitsNoOutput(t *testing.T) {
	c := newCore(t)
	feed(t, c, errFrame("MPPT_NODE", 0x1234, 10*sec), 10*sec)
	r := feed(t, c, errFrame("MPPT_NODE", 0x1234, 11*sec), 11*sec)
	if len(r.events) != 0 || len(r.active) != 0 {
		t.Errorf("same code again produced %v / %v, want nothing (last_seen goes out with the 1 s tick)", r.events, r.active)
	}
	f := c.activeSnapshot()[0]
	if f.GetLastSeenUnixNs() != wallBase+11*sec || f.GetRaisedUnixNs() != wallBase+10*sec {
		t.Errorf("raised/last_seen = %d/%d, want %d/%d", f.GetRaisedUnixNs(), f.GetLastSeenUnixNs(), wallBase+10*sec, wallBase+11*sec)
	}
}

// Wiersz 6: EMCY bez Error_Code: kod z pierwszego sygnalu, wezel = nazwa bez sufiksu.
func TestEmcyFirstSignal(t *testing.T) {
	c := newCore(t)
	f := sigFrame("EngineLeft_STATIC_EMCY", 10*sec, &canGrpc.Signal{Name: "LeftMotorErrorMsg", Value: 7})
	r := feed(t, c, f, 10*sec)
	checkEvents(t, r.events, []wantEvent{{raised, 7, nil}})
	got := r.events[0].GetFault()
	if got.GetNode() != "EngineLeft_STATIC" || got.GetFrameName() != "EngineLeft_STATIC_EMCY" {
		t.Errorf("fault = %v, want node EngineLeft_STATIC frame EngineLeft_STATIC_EMCY", got)
	}
}

// Error_Code ma pierwszenstwo przed pierwszym sygnalem; Severity i Node_Execution_Halted trafiaja do usterki.
func TestErrorCodePreferredAndSeverity(t *testing.T) {
	c := newCore(t)
	f := sigFrame("BMSMaster_NODE", 10*sec,
		&canGrpc.Signal{Name: "Reserved", Value: 9},
		&canGrpc.Signal{Name: "Severity", Value: 3},
		&canGrpc.Signal{Name: "Error_Code", Value: 0x42},
		&canGrpc.Signal{Name: "Node_Execution_Halted", Value: 1})
	r := feed(t, c, f, 10*sec)
	checkEvents(t, r.events, []wantEvent{{raised, 0x42, nil}})
	got := r.events[0].GetFault()
	if got.GetSeverity() != 3 || !got.GetNodeHalted() {
		t.Errorf("severity/node_halted = %d/%v, want 3/true", got.GetSeverity(), got.GetNodeHalted())
	}
	if got.GetKind() != faultsGrpc.FaultKind_FAULT_KIND_REPORTED {
		t.Errorf("kind = %v, want REPORTED", got.GetKind())
	}
}

// Wiersz 7: ramka bez sygnalow, bajty 0-1 little-endian z raw_data.
func TestRawFallback(t *testing.T) {
	raw := func(b ...byte) *canGrpc.Frame {
		f := sigFrame("MPPT_NODE", 10*sec)
		f.RawData = b
		return f
	}
	t.Run("7 enabled", func(t *testing.T) {
		c := newCore(t)
		r := feed(t, c, raw(0x34, 0x12, 0xFF, 0xFF), 10*sec)
		checkEvents(t, r.events, []wantEvent{{raised, 0x1234, nil}})
	})
	t.Run("disabled counts empty_frames", func(t *testing.T) {
		c := newCore(t, func(cfg *Config) { cfg.RawFallback = false })
		r := feed(t, c, raw(0x34, 0x12), 10*sec)
		if len(r.events) != 0 || c.Stats()["empty_frames"] != 1 {
			t.Errorf("events %v empty_frames %d, want none and 1", r.events, c.Stats()["empty_frames"])
		}
	})
	t.Run("too short counts empty_frames", func(t *testing.T) {
		c := newCore(t)
		r := feed(t, c, raw(0x34), 10*sec)
		if len(r.events) != 0 || c.Stats()["empty_frames"] != 1 {
			t.Errorf("events %v empty_frames %d, want none and 1", r.events, c.Stats()["empty_frames"])
		}
	})
}

// Ramka spoza listy sufiksow nie jest ramka usterki.
func TestNonFaultFrameIgnored(t *testing.T) {
	c := newCore(t)
	r := feed(t, c, errFrame("Speed_Frame", 5, 10*sec), 10*sec)
	if len(r.events) != 0 || c.Stats()["error_frames"] != 0 {
		t.Errorf("events %v error_frames %d, want none", r.events, c.Stats()["error_frames"])
	}
	if r := feed(t, c, &canGrpc.Frame{Signals: []*canGrpc.Signal{{Name: "Error_Code", Value: 5}}, ReceivedMonoNs: 10 * sec}, 10*sec); len(r.events) != 0 {
		t.Errorf("frame without a name raised %v", r.events)
	}
}

// Wiersze 8 i 9: nazwa z errors.csv; brak tabeli to nie blad.
func TestNames(t *testing.T) {
	tab := Names{}
	tab.Add("MPPT_NODE", 0x1234, "Overvoltage")
	tab.Add("EngineLeft_STATIC", 7, "Overcurrent") // klucz (wezel, kod)
	tests := []struct {
		name      string
		names     Names
		frame     string
		code      float64
		wantName  string
		wantKnown bool
	}{
		{"8 by frame name", tab, "MPPT_NODE", 0x1234, "Overvoltage", true},
		{"8 by node fallback", tab, "EngineLeft_STATIC_EMCY", 7, "Overcurrent", true},
		{"8 unknown code", tab, "MPPT_NODE", 0x9999, "", false},
		{"9 no table", nil, "MPPT_NODE", 0x1234, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newCore(t, func(cfg *Config) { cfg.Names = tc.names })
			sig := "Error_Code"
			if tc.frame == "EngineLeft_STATIC_EMCY" {
				sig = "LeftMotorErrorMsg"
			}
			r := feed(t, c, sigFrame(tc.frame, 10*sec, &canGrpc.Signal{Name: sig, Value: tc.code}), 10*sec)
			if len(r.events) != 1 {
				t.Fatalf("events = %v, want one", r.events)
			}
			got := r.events[0].GetFault()
			if got.GetName() != tc.wantName || got.GetNameKnown() != tc.wantKnown {
				t.Errorf("name %q known %v, want %q %v", got.GetName(), got.GetNameKnown(), tc.wantName, tc.wantKnown)
			}
		})
	}
}

// Wiersz 10: ramka z cache can-bridge w oknie startowym daje zdarzenie z restored=true;
// po oknie zdarzenia sa zwykle.
func TestStartupGraceRestored(t *testing.T) {
	c := newCore(t) // tick w 0, okno [0, 5 s)
	cached := errFrame("MPPT_NODE", 0x1234, 1*sec/2)
	r := feed(t, c, cached, 1*sec)
	checkEvents(t, r.events, []wantEvent{{raised, 0x1234, nil}})
	if !r.events[0].GetRestored() {
		t.Error("RAISED in the startup grace has restored=false, want true")
	}
	// zmiana kodu w oknie tez jest "restored", po oknie nie
	r = feed(t, c, errFrame("MPPT_NODE", 0x2000, 4*sec), 4*sec)
	if len(r.events) != 1 || !r.events[0].GetRestored() {
		t.Errorf("CHANGED in grace = %v, want restored", r.events)
	}
	r = feed(t, c, errFrame("MPPT_NODE", 0x3000, 5*sec), 5*sec)
	if len(r.events) != 1 || r.events[0].GetRestored() {
		t.Errorf("CHANGED at the end of the grace = %v, want restored=false", r.events)
	}
	r = feed(t, c, errFrame("LightsRL_NODE", 1, 20*sec), 20*sec)
	if len(r.events) != 1 || r.events[0].GetRestored() {
		t.Errorf("RAISED after the grace = %v, want restored=false", r.events)
	}
}

func TestStartupGraceCountsFromFirstCall(t *testing.T) {
	c, err := New(Config{Suffixes: []string{"_NODE"}, StartupGrace: 5 * time.Second, MaxActive: 4})
	if err != nil {
		t.Fatal(err)
	}
	// pierwsze wywolanie (ramka) w chwili 100 s otwiera okno [100 s, 105 s)
	r := feed(t, c, errFrame("MPPT_NODE", 1, 100*sec), 100*sec)
	if len(r.events) != 1 || !r.events[0].GetRestored() {
		t.Errorf("first frame = %v, want restored", r.events)
	}
	r = feed(t, c, errFrame("LightsRL_NODE", 1, 106*sec), 106*sec)
	if len(r.events) != 1 || r.events[0].GetRestored() {
		t.Errorf("frame after grace = %v, want restored=false", r.events)
	}
}

// Wiersz 11: 65 roznych wezlow, limit 64: najstarsza usterka znika z listy, evicted=1.
func TestMaxActiveEvictsOldest(t *testing.T) {
	c := newCore(t)
	var last result
	for i := 0; i < 65; i++ {
		name := "N" + string(rune('A'+i/26)) + string(rune('a'+i%26)) + "_NODE"
		mono := (10 + int64(i)) * sec
		last = feed(t, c, errFrame(name, 1, mono), mono)
	}
	got := c.activeSnapshot()
	if len(got) != 64 {
		t.Fatalf("active = %d, want 64", len(got))
	}
	if st := c.Stats(); st["evicted"] != 1 || st["raised"] != 65 {
		t.Errorf("evicted %d raised %d, want 1 and 65", st["evicted"], st["raised"])
	}
	for _, f := range got {
		if f.GetFrameName() == "NAa_NODE" {
			t.Error("the oldest fault NAa_NODE is still active")
		}
	}
	if a := last.lastActive(); a == nil || len(a.GetFaults()) != 64 {
		t.Errorf("ActiveFaults after eviction = %v, want 64 faults", a)
	}
}

// Wiersz 12: ActiveFaults od najnowszego raised_unix_ns.
func TestActiveSortedNewestFirst(t *testing.T) {
	c := newCore(t)
	feed(t, c, errFrame("MPPT_NODE", 1, 10*sec), 10*sec)
	r := feed(t, c, errFrame("LightsRL_NODE", 2, 12*sec), 12*sec)
	a := r.lastActive()
	if a == nil || len(a.GetFaults()) != 2 {
		t.Fatalf("ActiveFaults = %v, want 2 faults", a)
	}
	if a.Faults[0].GetFrameName() != "LightsRL_NODE" || a.Faults[1].GetFrameName() != "MPPT_NODE" {
		t.Errorf("order = [%s %s], want [LightsRL_NODE MPPT_NODE]", a.Faults[0].GetFrameName(), a.Faults[1].GetFrameName())
	}
	if a.Faults[0].GetRaisedUnixNs() != wallBase+12*sec || a.Faults[1].GetRaisedUnixNs() != wallBase+10*sec {
		t.Errorf("raised_unix_ns = %d, %d", a.Faults[0].GetRaisedUnixNs(), a.Faults[1].GetRaisedUnixNs())
	}
}

// Naglowek niesie tylko source_*, z ramki, ktora wywolala zmiane.
func TestHeaderSource(t *testing.T) {
	c := newCore(t)
	r := feed(t, c, errFrame("MPPT_NODE", 1, 10*sec), 10*sec)
	for _, h := range []interface {
		GetSourceUnixNs() int64
		GetSourceMonoNs() int64
		GetService() string
		GetSeq() uint64
	}{r.events[0].GetHeader(), r.active[0].GetHeader()} {
		if h.GetSourceUnixNs() != wallBase+10*sec || h.GetSourceMonoNs() != 10*sec {
			t.Errorf("source = %d/%d, want %d/%d", h.GetSourceUnixNs(), h.GetSourceMonoNs(), wallBase+10*sec, 10*sec)
		}
		if h.GetService() != "" || h.GetSeq() != 0 {
			t.Errorf("core set service %q seq %d, the loop owns them", h.GetService(), h.GetSeq())
		}
	}
}

// ActiveFaults co 1 s (takze bez zmian), pierwszy od razu przy pierwszym ticku.
func TestPeriodicActiveFaults(t *testing.T) {
	c, err := New(Config{Suffixes: []string{"_NODE"}, StartupGrace: time.Second, MaxActive: 4})
	if err != nil {
		t.Fatal(err)
	}
	if r := tick(t, c, 0); len(r.active) != 1 || len(r.active[0].GetFaults()) != 0 {
		t.Fatalf("first tick = %v, want one empty ActiveFaults", r.active)
	}
	if r := tick(t, c, 25*sec/1000); len(r.active) != 0 {
		t.Errorf("tick after 25 ms published %v", r.active)
	}
	if r := tick(t, c, sec-1); len(r.active) != 0 {
		t.Errorf("tick just before 1 s published %v", r.active)
	}
	if r := tick(t, c, sec); len(r.active) != 1 {
		t.Errorf("tick at 1 s published %d, want 1", len(r.active))
	}
	// aktualizacja po zmianie przesuwa odliczanie
	feed(t, c, errFrame("MPPT_NODE", 1, sec+sec/2), sec+sec/2)
	if r := tick(t, c, 2*sec); len(r.active) != 0 {
		t.Errorf("tick 0.5 s after a change published %v", r.active)
	}
	r := tick(t, c, sec+sec/2+sec)
	if len(r.active) != 1 || len(r.active[0].GetFaults()) != 1 {
		t.Errorf("tick 1 s after the change = %v, want one ActiveFaults with the fault", r.active)
	}
}

// Rdzen nie zachowuje wskaznikow do wyjsc: pozniejsza zmiana nie rusza wczesniej zwroconych.
func TestOutputsAreImmutable(t *testing.T) {
	c := newCore(t)
	r1 := feed(t, c, errFrame("MPPT_NODE", 1, 10*sec), 10*sec)
	snap := r1.active[0].GetFaults()[0].GetCode()
	feed(t, c, errFrame("MPPT_NODE", 2, 11*sec), 11*sec)
	feed(t, c, errFrame("MPPT_NODE", 2, 12*sec), 12*sec)
	if r1.active[0].GetFaults()[0].GetCode() != snap || r1.events[0].GetFault().GetOccurrences() != 1 {
		t.Error("a returned output changed after later frames")
	}
}

// --- opcjonalne: auto-clear i cisza wezla (domyslnie wylaczone) ---

func TestAutoClear(t *testing.T) {
	c := newCore(t, func(cfg *Config) {
		cfg.AutoClear = []SuffixDuration{{Suffix: "_NODE", After: 3 * time.Second}}
	})
	feed(t, c, errFrame("MPPT_NODE", 1, 10*sec), 10*sec)
	feed(t, c, sigFrame("EngineLeft_STATIC_EMCY", 10*sec, &canGrpc.Signal{Name: "LeftMotorErrorMsg", Value: 7}), 10*sec)
	// potwierdzenie przesuwa termin
	feed(t, c, errFrame("MPPT_NODE", 1, 12*sec), 12*sec)
	if r := tick(t, c, 14*sec); len(r.events) != 0 {
		t.Fatalf("cleared at 14 s: %v", r.events)
	}
	r := tick(t, c, 15*sec+1)
	checkEvents(t, r.events, []wantEvent{{cleared, 1, nil}})
	if r.events[0].GetFault().GetFrameName() != "MPPT_NODE" {
		t.Errorf("cleared %v", r.events[0])
	}
	if a := r.lastActive(); a == nil || len(a.GetFaults()) != 1 || a.Faults[0].GetFrameName() != "EngineLeft_STATIC_EMCY" {
		t.Errorf("ActiveFaults = %v, want only the EMCY fault (no rule for _EMCY)", a)
	}
	if c.Stats()["cleared"] != 1 {
		t.Errorf("cleared = %d, want 1", c.Stats()["cleared"])
	}
}

func TestNodeSilence(t *testing.T) {
	c := newCore(t, func(cfg *Config) {
		cfg.NodeSilence = []FramePeriod{{Frame: "MPPT_NODE", Period: time.Second}}
	})
	feed(t, c, errFrame("MPPT_NODE", 0, 10*sec), 10*sec) // kod 0 tez jest oznaka zycia
	if r := tick(t, c, 12*sec+sec/2); len(r.events) != 0 {
		t.Fatalf("silent after 2.5 periods: %v", r.events)
	}
	r := tick(t, c, 13*sec)
	checkEvents(t, r.events, []wantEvent{{raised, 0, nil}})
	f := r.events[0].GetFault()
	if f.GetKind() != faultsGrpc.FaultKind_FAULT_KIND_NODE_SILENT || f.GetNode() != "MPPT" ||
		f.GetFrameName() != "MPPT_NODE" || f.GetName() == "" || !f.GetNameKnown() {
		t.Errorf("fault = %v, want NODE_SILENT for MPPT with a name", f)
	}
	if a := r.lastActive(); a == nil || len(a.GetFaults()) != 1 {
		t.Errorf("ActiveFaults = %v, want the silent fault", a)
	}
	if r := tick(t, c, 14*sec); len(r.events) != 0 {
		t.Errorf("silent fault raised twice: %v", r.events)
	}
	// pierwsza ramka kasuje; zgloszona usterka tej ramki zyje obok
	r = feed(t, c, errFrame("MPPT_NODE", 9, 15*sec), 15*sec)
	checkEvents(t, r.events, []wantEvent{{cleared, 0, nil}, {raised, 9, nil}})
	if r.events[0].GetFault().GetKind() != faultsGrpc.FaultKind_FAULT_KIND_NODE_SILENT {
		t.Errorf("first event %v, want the NODE_SILENT clear", r.events[0])
	}
	if got := c.activeSnapshot(); len(got) != 1 || got[0].GetCode() != 9 {
		t.Errorf("active = %v, want only the reported fault", got)
	}
}

// Wezel, ktory nie odezwal sie od startu, tez milczy (odliczanie od pierwszego wywolania rdzenia).
func TestNodeSilenceFromStart(t *testing.T) {
	c := newCore(t, func(cfg *Config) {
		cfg.NodeSilence = []FramePeriod{{Frame: "MPPT_NODE", Period: time.Second}}
	})
	if r := tick(t, c, 2*sec); len(r.events) != 0 {
		t.Fatalf("silent after 2 s: %v", r.events)
	}
	checkEvents(t, tick(t, c, 3*sec).events, []wantEvent{{raised, 0, nil}})
}

// --- konstrukcja ---

func TestNewValidation(t *testing.T) {
	base := Config{Suffixes: []string{"_NODE", "_EMCY"}, StartupGrace: 5 * time.Second, MaxActive: 64}
	tests := []struct {
		name string
		mut  func(*Config)
	}{
		{"max active zero", func(c *Config) { c.MaxActive = 0 }},
		{"negative grace", func(c *Config) { c.StartupGrace = -time.Second }},
		{"auto-clear suffix not a fault suffix", func(c *Config) {
			c.AutoClear = []SuffixDuration{{Suffix: "_OTHER", After: time.Second}}
		}},
		{"auto-clear non-positive", func(c *Config) {
			c.AutoClear = []SuffixDuration{{Suffix: "_NODE", After: 0}}
		}},
		{"silence frame without fault suffix", func(c *Config) {
			c.NodeSilence = []FramePeriod{{Frame: "Speed_Frame", Period: time.Second}}
		}},
		{"silence non-positive period", func(c *Config) {
			c.NodeSilence = []FramePeriod{{Frame: "MPPT_NODE", Period: 0}}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mut(&cfg)
			if _, err := New(cfg); err == nil {
				t.Error("New succeeded, want an error")
			}
		})
	}
	if _, err := New(base); err != nil {
		t.Errorf("valid config: %v", err)
	}
}

func TestRoles(t *testing.T) {
	var c core.Core = newCore(t)
	fc, ok := c.(core.FaultFrameCore)
	if !ok {
		t.Fatal("faults core does not implement FaultFrameCore")
	}
	if len(fc.Frames()) != 0 {
		t.Errorf("Frames() = %v, want none (fault frames come through the marker)", fc.Frames())
	}
	if _, ok := c.(core.TickCore); !ok {
		t.Error("faults core does not implement TickCore")
	}
	if c.Name() != "faults" {
		t.Errorf("Name() = %q, want faults", c.Name())
	}
}

func TestParseLists(t *testing.T) {
	d, err := ParseAutoClear(" _NODE=10s , _EMCY=1m ")
	if err != nil || len(d) != 2 || d[0] != (SuffixDuration{"_NODE", 10 * time.Second}) || d[1] != (SuffixDuration{"_EMCY", time.Minute}) {
		t.Errorf("ParseAutoClear = %v, %v", d, err)
	}
	if d, err := ParseAutoClear(""); err != nil || len(d) != 0 {
		t.Errorf("empty list = %v, %v", d, err)
	}
	p, err := ParseNodeSilence("MPPT_NODE=500ms")
	if err != nil || len(p) != 1 || p[0] != (FramePeriod{"MPPT_NODE", 500 * time.Millisecond}) {
		t.Errorf("ParseNodeSilence = %v, %v", p, err)
	}
	for _, bad := range []string{"_NODE", "_NODE=", "=5s", "_NODE=abc", "_NODE=-1s", "_NODE=5s,_NODE=6s", "_NODE=5s,,"} {
		if _, err := ParseAutoClear(bad); err == nil {
			t.Errorf("ParseAutoClear(%q) succeeded, want an error", bad)
		}
		if _, err := ParseNodeSilence(bad); err == nil {
			t.Errorf("ParseNodeSilence(%q) succeeded, want an error", bad)
		}
	}
}

// Stats zwraca stale klucze snake_case (takze zerowe) i nie zawiera poziomu "active":
// powloka dolicza tylko przyrosty licznikow, a liczba aktywnych usterek maleje.
func TestStatsKeys(t *testing.T) {
	c := newCore(t)
	want := []string{"error_frames", "raised", "changed", "cleared", "bad_code", "evicted", "empty_frames"}
	got := c.Stats()
	if len(got) != len(want) {
		t.Errorf("Stats() = %v, want exactly the keys %v", got, want)
	}
	for _, k := range want {
		if v, ok := got[k]; !ok || v != 0 {
			t.Errorf("Stats()[%q] = %d, present=%v, want 0 and present", k, v, ok)
		}
	}
	feed(t, c, errFrame("MPPT_NODE", 5, 10*sec), 10*sec)
	if st := c.Stats(); st["error_frames"] != 1 || st["raised"] != 1 {
		t.Errorf("after one error frame: %v, want error_frames=1 raised=1", st)
	}
}

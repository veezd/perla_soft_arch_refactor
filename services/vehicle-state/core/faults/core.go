// Package faults to rdzen cyklu zycia usterek zglaszanych przez wezly CAN w ramkach
// *_NODE i *_EMCY (zadanie 16, docs/plan/16-core-faults.md): usterka powstaje (RAISED),
// zmienia kod (CHANGED) i znika (CLEARED), a kod 0 ja kasuje, wiec ekran nie musi ich
// wygaszac na slepo (P5).
//
// Rdzen jest czysty (G8): nie czyta plikow (tabele nazw dostaje gotowa, patrz Names i
// ParseErrorsCSV), nie ma goroutyn ani time.Now(). "Teraz" to argument nowMono, a czas ramki
// pochodzi z jej pol. Wyjscia: FaultEvent przy kazdej zmianie i ActiveFaults przy kazdej
// zmianie zbioru oraz co 1 s.
package faults

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	faultsGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/faults/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

const (
	// activeEvery to okres "dowodu zycia" ActiveFaults, gdy zbior sie nie zmienia.
	activeEvery = int64(time.Second)
	// silentPeriods to liczba okresow ciszy wezla, po ktorych powstaje usterka NODE_SILENT.
	silentPeriods = 3
	// silentName to nazwa usterki ciszy wezla (kod 0, bo wezel nic nie zglosil).
	silentName = "No communication"

	signalErrorCode = "Error_Code"
	signalSeverity  = "Severity"
	signalHalted    = "Node_Execution_Halted"
)

// SuffixDuration to regula auto-clear: usterka ramki o danym sufiksie znika, gdy przez
// After nie przyszlo jej potwierdzenie.
type SuffixDuration struct {
	Suffix string
	After  time.Duration
}

// FramePeriod to regula ciszy wezla: oczekiwany okres ramki Frame; brak ramki przez 3 okresy
// tworzy usterke NODE_SILENT.
type FramePeriod struct {
	Frame  string
	Period time.Duration
}

// Config to parametry rdzenia (flagi -faults-*).
type Config struct {
	Suffixes     []string         // sufiksy nazw ramek usterek (z Env.FaultSuffixes())
	Names        Names            // tabela nazw z errors.csv, nil = brak
	RawFallback  bool             // ramka bez sygnalow: kod z bajtow 0-1 (little-endian) raw_data
	StartupGrace time.Duration    // okno od pierwszego zdarzenia, w ktorym zdarzenia maja restored=true
	MaxActive    int              // limit aktywnych usterek (>= 1)
	AutoClear    []SuffixDuration // opcjonalne, domyslnie puste (wylaczone)
	NodeSilence  []FramePeriod    // opcjonalne, domyslnie puste (wylaczone)
}

// counters to liczniki rdzenia (klucze Stats(): error_frames, raised, changed, cleared,
// bad_code, evicted, empty_frames). Cleared liczy kazde zdarzenie CLEARED, tez z auto-clear
// i z ciszy wezla.
type counters struct {
	ErrorFrames uint64 // ramki o nazwie z sufiksem usterki
	Raised      uint64
	Changed     uint64
	Cleared     uint64
	BadCode     uint64 // kod ujemny, niecalkowity albo spoza uint32: ramka zignorowana
	Evicted     uint64 // usterki usuniete z listy przez limit MaxActive
	EmptyFrames uint64 // ramka bez kodu do odczytania (bez sygnalow i bez fallbacku) albo bez nazwy
}

type key struct {
	frame  string
	silent bool // usterka ciszy wezla zyje obok zgloszonej usterki tej samej ramki
}

type fault struct {
	node, frame, suffix string
	code                uint32
	name                string
	nameKnown           bool
	raisedUnix          int64
	lastSeenUnix        int64
	lastSeenMono        int64
	occurrences         uint32
	severity            uint32
	halted              bool
	silent              bool
	seq                 uint64 // kolejnosc powstania (CHANGED ja odswieza); najmniejsza = najstarsza
}

type silenceRule struct {
	frame, suffix string
	limit         int64 // silentPeriods * okres, ns
	lastSeen      int64
}

// Core to rdzen usterek. Implementuje core.FaultFrameCore i core.TickCore.
type Core struct {
	suffixes    []string
	names       Names
	rawFallback bool
	grace       int64
	maxActive   int
	autoClear   map[string]int64 // sufiks -> ns
	silence     []silenceRule

	active map[key]*fault
	seq    uint64
	stats  counters

	started    bool
	startMono  int64
	published  bool
	lastPubMon int64

	// ostatnia ramka: zrodlo naglowka okresowego ActiveFaults i kotwica do oszacowania czasu
	// sciennego dla usterek, ktore nie pochodza z ramki (cisza wezla)
	srcUnix, srcMono int64
}

var _ core.FaultFrameCore = (*Core)(nil)
var _ core.TickCore = (*Core)(nil)
var _ core.StatsSource = (*Core)(nil)

// New waliduje konfiguracje i tworzy rdzen.
func New(cfg Config) (*Core, error) {
	if cfg.MaxActive < 1 {
		return nil, fmt.Errorf("faults: max active must be >= 1, got %d", cfg.MaxActive)
	}
	if cfg.StartupGrace < 0 {
		return nil, fmt.Errorf("faults: startup grace must not be negative, got %v", cfg.StartupGrace)
	}
	c := &Core{
		suffixes:    append([]string(nil), cfg.Suffixes...),
		names:       cfg.Names,
		rawFallback: cfg.RawFallback,
		grace:       int64(cfg.StartupGrace),
		maxActive:   cfg.MaxActive,
		autoClear:   make(map[string]int64),
		active:      make(map[key]*fault),
	}
	for _, r := range cfg.AutoClear {
		if !c.hasSuffix(r.Suffix) {
			return nil, fmt.Errorf("faults: auto-clear suffix %q is not one of the fault suffixes %v", r.Suffix, c.suffixes)
		}
		if r.After <= 0 {
			return nil, fmt.Errorf("faults: auto-clear for %q must be positive, got %v", r.Suffix, r.After)
		}
		if _, dup := c.autoClear[r.Suffix]; dup {
			return nil, fmt.Errorf("faults: auto-clear suffix %q listed twice", r.Suffix)
		}
		c.autoClear[r.Suffix] = int64(r.After)
	}
	seen := make(map[string]bool)
	for _, r := range cfg.NodeSilence {
		suffix, _, ok := c.split(r.Frame)
		if !ok {
			return nil, fmt.Errorf("faults: node-silence frame %q does not end with a fault suffix %v", r.Frame, c.suffixes)
		}
		if r.Period <= 0 {
			return nil, fmt.Errorf("faults: node-silence period for %q must be positive, got %v", r.Frame, r.Period)
		}
		if seen[r.Frame] {
			return nil, fmt.Errorf("faults: node-silence frame %q listed twice", r.Frame)
		}
		seen[r.Frame] = true
		c.silence = append(c.silence, silenceRule{frame: r.Frame, suffix: suffix, limit: silentPeriods * int64(r.Period)})
	}
	return c, nil
}

func (c *Core) Name() string { return "faults" }

// Frames: ramki usterek dochodza przez znacznik FaultFrameCore (flaga -faults-suffixes
// powloki), rdzen nie ma wlasnej listy nazw.
func (c *Core) Frames() []string { return nil }

// WantsFaultFrames oznacza, ze powloka dostarcza tez kazda ramke z sufiksem usterki.
func (c *Core) WantsFaultFrames() {}

// Stats zwraca narastajace liczniki (core.StatsSource, klucze snake_case jak w raporcie
// statusu). Liczba aktywnych usterek (poziom, nie licznik) swiadomie nie wchodzi do Stats:
// maleje przy CLEARED, a powloka dolicza tylko przyrosty. Wolane z goroutyny petli.
func (c *Core) Stats() map[string]uint64 {
	return map[string]uint64{
		"error_frames": c.stats.ErrorFrames,
		"raised":       c.stats.Raised,
		"changed":      c.stats.Changed,
		"cleared":      c.stats.Cleared,
		"bad_code":     c.stats.BadCode,
		"evicted":      c.stats.Evicted,
		"empty_frames": c.stats.EmptyFrames,
	}
}

func (c *Core) hasSuffix(s string) bool {
	for _, x := range c.suffixes {
		if x == s {
			return true
		}
	}
	return false
}

// split zwraca najdluzszy pasujacy sufiks i nazwe wezla (ramka bez sufiksu).
func (c *Core) split(frame string) (suffix, node string, ok bool) {
	for _, s := range c.suffixes {
		if s != "" && strings.HasSuffix(frame, s) && len(s) > len(suffix) {
			suffix, ok = s, true
		}
	}
	return suffix, strings.TrimSuffix(frame, suffix), ok
}

// touch zapamietuje chwile pierwszego wywolania: od niej liczy sie okno startowe i cisza wezlow.
func (c *Core) touch(now int64) {
	if c.started {
		return
	}
	c.started, c.startMono = true, now
	for i := range c.silence {
		c.silence[i].lastSeen = now
	}
}

func (c *Core) restored(now int64) bool { return now-c.startMono < c.grace }

// estUnix szacuje czas scienny chwili now z ostatniej ramki (0, gdy zadnej nie bylo).
func (c *Core) estUnix(now int64) int64 {
	if c.srcUnix == 0 {
		return 0
	}
	return c.srcUnix + (now - c.srcMono)
}

type decoded int

const (
	decodedOK decoded = iota
	decodedEmpty
	decodedBad
)

// decode czyta kod, severity i node_halted z ramki: sygnal Error_Code, inaczej pierwszy sygnal,
// inaczej (z -faults-raw-fallback) bajty 0-1 raw_data little-endian.
func (c *Core) decode(f *canGrpc.Frame) (code, severity uint32, halted bool, st decoded) {
	sigs := f.GetSignals()
	var value float64
	switch {
	case len(sigs) > 0:
		first := sigs[0]
		for _, s := range sigs {
			if s.GetName() == signalErrorCode {
				first = s
				break
			}
		}
		value = first.GetValue()
		for _, s := range sigs {
			switch s.GetName() {
			case signalSeverity:
				if v, ok := asCode(s.GetValue()); ok {
					severity = v
				}
			case signalHalted:
				halted = s.GetValue() != 0
			}
		}
	case c.rawFallback && len(f.GetRawData()) >= 2:
		raw := f.GetRawData()
		value = float64(uint32(raw[0]) | uint32(raw[1])<<8)
	default:
		return 0, 0, false, decodedEmpty
	}
	code, ok := asCode(value)
	if !ok {
		return 0, 0, false, decodedBad
	}
	return code, severity, halted, decodedOK
}

// asCode przyjmuje nieujemna liczbe calkowita (z tolerancja bledu zmiennoprzecinkowego) w zakresie uint32.
func asCode(v float64) (uint32, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > math.MaxUint32 {
		return 0, false
	}
	r := math.Round(v)
	if math.Abs(v-r) > 1e-6 {
		return 0, false
	}
	return uint32(r), true
}

// OnFrame obsluguje ramke usterki (inne ramki ignoruje).
func (c *Core) OnFrame(f *canGrpc.Frame, nowMono int64) []core.Output {
	c.touch(nowMono)
	name := f.GetName()
	suffix, node, ok := c.split(name)
	if !ok {
		if name == "" {
			c.stats.EmptyFrames++
		}
		return nil
	}
	mono := f.GetReceivedMonoNs()
	if mono <= 0 {
		mono = nowMono
	}
	unix := int64(0)
	if ts := f.GetTimestamp(); ts != nil {
		unix = ts.AsTime().UnixNano()
	}
	c.srcUnix, c.srcMono = unix, mono
	c.stats.ErrorFrames++

	var outs []core.Output
	changed := false
	hdr := func() *commonGrpc.Header { return &commonGrpc.Header{SourceUnixNs: unix, SourceMonoNs: mono} }
	restored := c.restored(nowMono)

	// Kazda ramka tego wezla dowodzi, ze zyje (takze z kodem 0 albo nieczytelnym).
	for i := range c.silence {
		if r := &c.silence[i]; r.frame == name {
			if mono > r.lastSeen {
				r.lastSeen = mono
			}
			if sf := c.active[key{name, true}]; sf != nil {
				outs = append(outs, c.clear(sf, restored, hdr()))
				changed = true
			}
		}
	}

	code, severity, halted, st := c.decode(f)
	switch st {
	case decodedEmpty:
		c.stats.EmptyFrames++
	case decodedBad:
		c.stats.BadCode++
	default:
		k := key{frame: name}
		cur := c.active[k]
		switch {
		case cur == nil && code == 0:
			// brak usterki i brak zgloszenia: nic
		case cur == nil:
			c.seq++
			nf := &fault{node: node, frame: name, suffix: suffix, code: code, raisedUnix: unix,
				lastSeenUnix: unix, lastSeenMono: mono, occurrences: 1, severity: severity, halted: halted, seq: c.seq}
			nf.name, nf.nameKnown = c.names.lookup(name, node, code)
			c.active[k] = nf
			c.stats.Raised++
			outs = append(outs, c.event(faultsGrpc.FaultEventType_FAULT_EVENT_TYPE_RAISED, nf, nil, restored, hdr()))
			c.evict(nf)
			changed = true
		case code == 0:
			outs = append(outs, c.clear(cur, restored, hdr()))
			changed = true
		case cur.code == code:
			cur.lastSeenUnix, cur.lastSeenMono = unix, mono
			cur.occurrences++
			cur.severity, cur.halted = severity, halted
		default:
			prev := cur.code
			c.seq++
			cur.code, cur.seq = code, c.seq
			cur.name, cur.nameKnown = c.names.lookup(name, node, code)
			cur.raisedUnix, cur.lastSeenUnix, cur.lastSeenMono = unix, unix, mono
			cur.occurrences, cur.severity, cur.halted = 1, severity, halted
			c.stats.Changed++
			outs = append(outs, c.event(faultsGrpc.FaultEventType_FAULT_EVENT_TYPE_CHANGED, cur, &prev, restored, hdr()))
			changed = true
		}
	}
	return c.finish(outs, changed, nowMono, hdr())
}

// OnTick wykonuje opcjonalne auto-clear i cisze wezla, a potem publikuje ActiveFaults
// przy zmianie albo co 1 s.
func (c *Core) OnTick(nowMono int64) []core.Output {
	c.touch(nowMono)
	var outs []core.Output
	changed := false
	hdr := func() *commonGrpc.Header {
		return &commonGrpc.Header{SourceUnixNs: c.estUnix(nowMono), SourceMonoNs: nowMono}
	}
	restored := c.restored(nowMono)

	if len(c.autoClear) > 0 {
		for _, f := range c.ordered() {
			if after, ok := c.autoClear[f.suffix]; ok && !f.silent && nowMono-f.lastSeenMono >= after {
				outs = append(outs, c.clear(f, restored, hdr()))
				changed = true
			}
		}
	}
	for i := range c.silence {
		r := &c.silence[i]
		if c.active[key{r.frame, true}] != nil || nowMono-r.lastSeen < r.limit {
			continue
		}
		c.seq++
		unix := c.estUnix(nowMono)
		nf := &fault{node: strings.TrimSuffix(r.frame, r.suffix), frame: r.frame, suffix: r.suffix, name: silentName,
			nameKnown: true, raisedUnix: unix, lastSeenUnix: unix, lastSeenMono: nowMono, occurrences: 1,
			silent: true, seq: c.seq}
		c.active[key{r.frame, true}] = nf
		c.stats.Raised++
		outs = append(outs, c.event(faultsGrpc.FaultEventType_FAULT_EVENT_TYPE_RAISED, nf, nil, restored, hdr()))
		c.evict(nf)
		changed = true
	}

	if !changed && c.published && nowMono-c.lastPubMon < activeEvery {
		return outs
	}
	// Zmiana albo uplynela sekunda (albo pierwszy tick): ActiveFaults ze zrodlem z ostatniej ramki.
	return append(outs, c.activeOutput(nowMono, &commonGrpc.Header{SourceUnixNs: c.srcUnix, SourceMonoNs: c.srcMono}))
}

// finish dokleja ActiveFaults do wyjsc, gdy zbior sie zmienil.
func (c *Core) finish(outs []core.Output, changed bool, nowMono int64, h *commonGrpc.Header) []core.Output {
	if !changed {
		return outs
	}
	return append(outs, c.activeOutput(nowMono, h))
}

// clear usuwa usterke i zwraca zdarzenie CLEARED.
func (c *Core) clear(f *fault, restored bool, h *commonGrpc.Header) core.Output {
	delete(c.active, key{f.frame, f.silent})
	c.stats.Cleared++
	return c.event(faultsGrpc.FaultEventType_FAULT_EVENT_TYPE_CLEARED, f, nil, restored, h)
}

// evict usuwa najstarsza usterke (poza keep), gdy lista przekracza limit. Bez zdarzenia:
// to ochrona przed zalaniem, nie koniec usterki.
func (c *Core) evict(keep *fault) {
	for len(c.active) > c.maxActive {
		var oldest *fault
		for _, f := range c.active {
			if f != keep && (oldest == nil || f.seq < oldest.seq) {
				oldest = f
			}
		}
		if oldest == nil {
			return
		}
		delete(c.active, key{oldest.frame, oldest.silent})
		c.stats.Evicted++
	}
}

// ordered zwraca aktywne usterki od najstarszej (kolejnosc powstania), dla powtarzalnych wyjsc.
func (c *Core) ordered() []*fault {
	out := make([]*fault, 0, len(c.active))
	for _, f := range c.active {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out
}

func (f *fault) proto() *faultsGrpc.Fault {
	kind := faultsGrpc.FaultKind_FAULT_KIND_REPORTED
	if f.silent {
		kind = faultsGrpc.FaultKind_FAULT_KIND_NODE_SILENT
	}
	return &faultsGrpc.Fault{
		Node: f.node, FrameName: f.frame, Code: f.code, Name: f.name,
		RaisedUnixNs: f.raisedUnix, LastSeenUnixNs: f.lastSeenUnix, Occurrences: f.occurrences,
		Kind: kind, Severity: f.severity, NodeHalted: f.halted, NameKnown: f.nameKnown,
	}
}

// activeSnapshot zwraca aktywne usterki jako nowe wiadomosci, od najnowszego raised_unix_ns
// (przy rownych od ostatnio powstalej).
func (c *Core) activeSnapshot() []*faultsGrpc.Fault {
	fs := make([]*fault, 0, len(c.active))
	for _, f := range c.active {
		fs = append(fs, f)
	}
	sort.Slice(fs, func(i, j int) bool {
		if fs[i].raisedUnix != fs[j].raisedUnix {
			return fs[i].raisedUnix > fs[j].raisedUnix
		}
		return fs[i].seq > fs[j].seq
	})
	out := make([]*faultsGrpc.Fault, len(fs))
	for i, f := range fs {
		out[i] = f.proto()
	}
	return out
}

func (c *Core) activeOutput(nowMono int64, h *commonGrpc.Header) core.Output {
	c.published, c.lastPubMon = true, nowMono
	return &stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_FaultsActive{
		FaultsActive: &faultsGrpc.ActiveFaults{Header: h, Faults: c.activeSnapshot()},
	}}
}

func (c *Core) event(t faultsGrpc.FaultEventType, f *fault, prev *uint32, restored bool, h *commonGrpc.Header) core.Output {
	return &stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_FaultEvent{
		FaultEvent: &faultsGrpc.FaultEvent{Header: h, Type: t, Fault: f.proto(), PreviousCode: prev, Restored: restored},
	}}
}

// ParseAutoClear parsuje wartosc -faults-auto-clear: lista sufiks=czas (np. "_NODE=10s,_EMCY=1m").
// Pusty tekst to pusta lista (wylaczone).
func ParseAutoClear(s string) ([]SuffixDuration, error) {
	kv, err := parseKV(s)
	if err != nil {
		return nil, fmt.Errorf("-faults-auto-clear: %w", err)
	}
	out := make([]SuffixDuration, len(kv))
	for i, p := range kv {
		out[i] = SuffixDuration{Suffix: p.key, After: p.d}
	}
	return out, nil
}

// ParseNodeSilence parsuje wartosc -faults-node-silence: lista ramka=okres (np. "MPPT_NODE=1s").
// Pusty tekst to pusta lista (wylaczone).
func ParseNodeSilence(s string) ([]FramePeriod, error) {
	kv, err := parseKV(s)
	if err != nil {
		return nil, fmt.Errorf("-faults-node-silence: %w", err)
	}
	out := make([]FramePeriod, len(kv))
	for i, p := range kv {
		out[i] = FramePeriod{Frame: p.key, Period: p.d}
	}
	return out, nil
}

type kvDur struct {
	key string
	d   time.Duration
}

// parseKV parsuje liste klucz=czas rozdzielona przecinkami: czas dodatni, klucze bez powtorzen,
// pusty element to blad.
func parseKV(s string) ([]kvDur, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var out []kvDur
	for _, part := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return nil, fmt.Errorf("%q is not key=duration", strings.TrimSpace(part))
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("%q: duration must be positive (e.g. 10s)", strings.TrimSpace(part))
		}
		for _, o := range out {
			if o.key == k {
				return nil, fmt.Errorf("%q listed twice", k)
			}
		}
		out = append(out, kvDur{k, d})
	}
	return out, nil
}

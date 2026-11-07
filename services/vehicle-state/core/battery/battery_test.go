package battery

import (
	"flag"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	batteryGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/battery/v1"
	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

const (
	sec  = int64(time.Second)
	base = 100 * sec // dowolny niezerowy czas monotoniczny (received_mono_ns = 0 znaczy "nieznany")
)

func testConfig() Config {
	return Config{
		Frame:             "BMSMaster_JK_Pack",
		SignalVoltage:     "BMSMaster_JK_PackVoltage",
		SignalCurrent:     "BMSMaster_JK_PackCurrent",
		SignalSOC:         "BMSMaster_JK_SOC",
		SignalSOH:         "BMSMaster_JK_SOH",
		SignalStatusFlags: "BMSMaster_JK_StatusFlags",
		CurrentSign:       -1,
		JKCommErrorBit:    6,
		StaleAfter:        3 * time.Second,
	}
}

// sig to jeden sygnal ramki: nazwa -> wartosc fizyczna.
type sig map[string]float64

// pack buduje ramke JK z podanych sygnalow (kolejnosc dowolna, bo rdzen czyta po nazwie).
func pack(mono int64, s sig) *canGrpc.Frame {
	f := &canGrpc.Frame{
		Id: 140, Name: "BMSMaster_JK_Pack", ReceivedMonoNs: mono,
		Timestamp: timestamppb.New(time.Unix(1_700_000_000, 0).Add(time.Duration(mono))),
	}
	for name, v := range s {
		f.Signals = append(f.Signals, &canGrpc.Signal{Name: name, Value: v})
	}
	return f
}

// jk to pelna ramka (V, I, SOC, flagi) z SOH = 95.
func jk(mono int64, v, i, soc, flags float64) *canGrpc.Frame {
	return pack(mono, sig{
		"BMSMaster_JK_PackVoltage": v,
		"BMSMaster_JK_PackCurrent": i,
		"BMSMaster_JK_SOC":         soc,
		"BMSMaster_JK_SOH":         95,
		"BMSMaster_JK_StatusFlags": flags,
	})
}

// one wyciaga jedyne BatteryPack z wyjsc.
func one(t *testing.T, outs []core.Output) *batteryGrpc.BatteryPack {
	t.Helper()
	if len(outs) != 1 {
		t.Fatalf("outputs = %d, want 1", len(outs))
	}
	b := outs[0].GetBattery()
	if b == nil {
		t.Fatalf("output is not a BatteryPack: %v", outs[0])
	}
	return b
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func wantPct(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil || !near(*got, want) {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func TestOnFrame(t *testing.T) {
	const (
		comm    = batteryGrpc.StaleReason_STALE_REASON_JK_COMM_ERROR
		badV    = batteryGrpc.StaleReason_STALE_REASON_INVALID_VOLTAGE
		missing = batteryGrpc.StaleReason_STALE_REASON_SIGNAL_MISSING
	)
	tests := []struct {
		name         string // numer wiersza z tabeli zadania 14
		frame        *canGrpc.Frame
		wantI, wantP float64
		wantStale    bool
		wantReason   batteryGrpc.StaleReason
		wantFlags    uint32
		wantSOC      *float64
		wantCounter  string
		wantV        float64
	}{
		{name: "1 discharge: -20 A -> +20 A, +1.96 kW", frame: jk(base, 98, -20, 80, 0),
			wantV: 98, wantI: 20, wantP: 1.96, wantSOC: ptr(80)},
		{name: "2 charging: +5 A -> -5 A, -0.49 kW", frame: jk(base, 98, 5, 80, 0),
			wantV: 98, wantI: -5, wantP: -0.49, wantSOC: ptr(80)},
		{name: "4 voltage 0 -> INVALID_VOLTAGE", frame: jk(base, 0, -20, 80, 0),
			wantStale: true, wantReason: badV, wantCounter: "stale_voltage"},
		{name: "4b negative voltage -> INVALID_VOLTAGE", frame: jk(base, -3, -20, 80, 0),
			wantStale: true, wantReason: badV, wantCounter: "stale_voltage"},
		{name: "5 no StatusFlags -> SIGNAL_MISSING", frame: pack(base, sig{
			"BMSMaster_JK_PackVoltage": 98, "BMSMaster_JK_PackCurrent": -20, "BMSMaster_JK_SOC": 80}),
			wantStale: true, wantReason: missing, wantCounter: "stale_missing"},
		{name: "5b no voltage -> SIGNAL_MISSING", frame: pack(base, sig{
			"BMSMaster_JK_PackCurrent": -20, "BMSMaster_JK_SOC": 80, "BMSMaster_JK_StatusFlags": 0}),
			wantStale: true, wantReason: missing, wantCounter: "stale_missing"},
		{name: "5c no current -> SIGNAL_MISSING", frame: pack(base, sig{
			"BMSMaster_JK_PackVoltage": 98, "BMSMaster_JK_SOC": 80, "BMSMaster_JK_StatusFlags": 0}),
			wantStale: true, wantReason: missing, wantCounter: "stale_missing"},
		{name: "6 SOC 150 -> soc unset", frame: jk(base, 98, -20, 150, 0),
			wantV: 98, wantI: 20, wantP: 1.96, wantCounter: "bad_soc"},
		{name: "6b SOC -1 -> soc unset", frame: jk(base, 98, -20, -1, 0),
			wantV: 98, wantI: 20, wantP: 1.96, wantCounter: "bad_soc"},
		{name: "9 flags 0xBF (all but bit 6) -> good", frame: jk(base, 98, -20, 80, 0xBF),
			wantV: 98, wantI: 20, wantP: 1.96, wantFlags: 0xBF, wantSOC: ptr(80)},
		{name: "9b only bit 6 -> JK_COMM_ERROR, first frame so no last good", frame: jk(base, 98, -20, 80, 0x40),
			wantStale: true, wantReason: comm, wantFlags: 0x40, wantCounter: "stale_jk_comm"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := New(testConfig())
			b := one(t, c.OnFrame(tc.frame, base))
			if b.Stale != tc.wantStale || b.StaleReason != tc.wantReason {
				t.Errorf("stale=%v reason=%v, want %v %v", b.Stale, b.StaleReason, tc.wantStale, tc.wantReason)
			}
			if !near(b.VoltageV, tc.wantV) || !near(b.CurrentA, tc.wantI) || !near(b.PowerKw, tc.wantP) {
				t.Errorf("V=%v I=%v P=%v, want %v %v %v", b.VoltageV, b.CurrentA, b.PowerKw, tc.wantV, tc.wantI, tc.wantP)
			}
			if b.StatusFlags != tc.wantFlags {
				t.Errorf("status_flags = %#x, want %#x", b.StatusFlags, tc.wantFlags)
			}
			if tc.wantSOC == nil && b.SocPct != nil {
				t.Errorf("soc_pct = %v, want unset", *b.SocPct)
			}
			if tc.wantSOC != nil {
				wantPct(t, "soc_pct", b.SocPct, *tc.wantSOC)
			}
			if tc.wantCounter != "" && c.Stats()[tc.wantCounter] != 1 {
				t.Errorf("counter %s = %d, want 1 (stats %v)", tc.wantCounter, c.Stats()[tc.wantCounter], c.Stats())
			}
		})
	}
}

// Wiersz 3: po dobrej ramce ramka z bitem 6 daje stale=true JK_COMM_ERROR, a wartosci
// (V, I, moc, SOC) zostaja z pierwszej ramki; flagi sa surowe z tej ramki.
func TestJKCommErrorKeepsLastGoodValues(t *testing.T) {
	c := New(testConfig())
	one(t, c.OnFrame(jk(base, 98, -20, 80, 0), base))

	b := one(t, c.OnFrame(jk(base+sec, 98, -30, 79, 0x40), base+sec))
	if !b.Stale || b.StaleReason != batteryGrpc.StaleReason_STALE_REASON_JK_COMM_ERROR {
		t.Errorf("stale=%v reason=%v", b.Stale, b.StaleReason)
	}
	if !near(b.VoltageV, 98) || !near(b.CurrentA, 20) || !near(b.PowerKw, 1.96) {
		t.Errorf("values changed: V=%v I=%v P=%v, want frame-1 values 98 20 1.96", b.VoltageV, b.CurrentA, b.PowerKw)
	}
	wantPct(t, "soc_pct", b.SocPct, 80)
	wantPct(t, "soh_pct", b.SohPct, 95)
	if b.StatusFlags != 0x40 {
		t.Errorf("status_flags = %#x, want 0x40", b.StatusFlags)
	}
	if got := b.Header.GetSourceMonoNs(); got != base+sec {
		t.Errorf("source_mono_ns = %d, want the comm-error frame's %d", got, base+sec)
	}

	// Po powrocie lacznosci odczyt jest znowu wiarygodny.
	b = one(t, c.OnFrame(jk(base+2*sec, 97, -10, 78, 0), base+2*sec))
	if b.Stale || b.StaleReason != batteryGrpc.StaleReason_STALE_REASON_UNSPECIFIED || !near(b.CurrentA, 10) {
		t.Errorf("after recovery: %v", b)
	}
}

// Reguly 2 i 4 dla pola wartosci: przy braku sygnalu zostaje ostatni wiarygodny odczyt.
func TestInvalidFramesKeepLastGoodValues(t *testing.T) {
	c := New(testConfig())
	one(t, c.OnFrame(jk(base, 98, -20, 80, 0), base))

	b := one(t, c.OnFrame(jk(base+sec, 0, -5, 70, 0), base+sec)) // INVALID_VOLTAGE
	if !b.Stale || !near(b.VoltageV, 98) || !near(b.CurrentA, 20) {
		t.Errorf("invalid voltage: %v", b)
	}
	b = one(t, c.OnFrame(pack(base+2*sec, sig{"BMSMaster_JK_PackVoltage": 90}), base+2*sec)) // SIGNAL_MISSING
	if !b.Stale || !near(b.VoltageV, 98) || !near(b.PowerKw, 1.96) {
		t.Errorf("missing signals: %v", b)
	}
	wantPct(t, "soc_pct", b.SocPct, 80)
}

// Wartosc fizyczna z ramki jest juz po skali DBC, rdzen nie dotyka jej poza znakiem pradu.
func TestCurrentSignPlus(t *testing.T) {
	cfg := testConfig()
	cfg.CurrentSign = 1
	b := one(t, New(cfg).OnFrame(jk(base, 98, 20, 80, 0), base))
	if !near(b.CurrentA, 20) || !near(b.PowerKw, 1.96) {
		t.Errorf("sign +1: I=%v P=%v", b.CurrentA, b.PowerKw)
	}
}

func TestJKCommErrorBitConfigurable(t *testing.T) {
	cfg := testConfig()
	cfg.JKCommErrorBit = 2
	c := New(cfg)
	if b := one(t, c.OnFrame(jk(base, 98, -20, 80, 0x40), base)); b.Stale {
		t.Errorf("bit 6 with comm error bit 2 must be good, got %v", b)
	}
	if b := one(t, c.OnFrame(jk(base+sec, 98, -20, 80, 0x04), base+sec)); !b.Stale {
		t.Errorf("bit 2 must be a comm error, got %v", b)
	}
}

func TestSOHAndHeader(t *testing.T) {
	c := New(testConfig())
	f := jk(base+5, 98, -20, 80, 0)
	b := one(t, c.OnFrame(f, base+5))
	wantPct(t, "soh_pct", b.SohPct, 95)
	if b.Header.GetSourceMonoNs() != base+5 || b.Header.GetSourceUnixNs() != f.Timestamp.AsTime().UnixNano() {
		t.Errorf("header = %v, want source_* of the frame", b.Header)
	}
	if b.Header.GetService() != "" || b.Header.GetSeq() != 0 || b.Header.GetPublishedMonoNs() != 0 {
		t.Errorf("core must not fill service/seq/published_*: %v", b.Header)
	}

	// SOH poza zakresem: pole puste i licznik; sygnal SOH nieobecny: pole puste bez licznika.
	b = one(t, c.OnFrame(pack(base+sec, sig{
		"BMSMaster_JK_PackVoltage": 98, "BMSMaster_JK_PackCurrent": -20, "BMSMaster_JK_SOC": 80,
		"BMSMaster_JK_SOH": 101, "BMSMaster_JK_StatusFlags": 0}), base+sec))
	if b.SohPct != nil || c.Stats()["bad_soh"] != 1 {
		t.Errorf("soh=%v bad_soh=%d", b.SohPct, c.Stats()["bad_soh"])
	}
	b = one(t, c.OnFrame(pack(base+2*sec, sig{
		"BMSMaster_JK_PackVoltage": 98, "BMSMaster_JK_PackCurrent": -20, "BMSMaster_JK_SOC": 80,
		"BMSMaster_JK_StatusFlags": 0}), base+2*sec))
	if b.SohPct != nil || b.Stale || c.Stats()["bad_soh"] != 1 {
		t.Errorf("absent soh: %v bad_soh=%d", b, c.Stats()["bad_soh"])
	}
}

// Ramka bez received_mono_ns (can-bridge nie podal czasu) jest liczona jako odebrana "teraz".
func TestFrameWithoutMonoUsesNow(t *testing.T) {
	c := New(testConfig())
	b := one(t, c.OnFrame(jk(0, 98, -20, 80, 0), base))
	if b.Stale || b.Header.GetSourceMonoNs() != base {
		t.Errorf("stale=%v source_mono_ns=%d, want fresh with %d", b.Stale, b.Header.GetSourceMonoNs(), base)
	}
}

// Wiersz 7: dobra ramka w t=0, ticki co 25 ms do t=3,1 s => jedno wyjscie NO_FRESH_FRAME
// z ostatnimi wartosciami, dopiero po 3 s ciszy; potem cisza, az przyjdzie nowa ramka.
func TestTickNoFreshFrame(t *testing.T) {
	c := New(testConfig())
	one(t, c.OnFrame(jk(base, 98, -20, 80, 0x3F), base))

	var got []core.Output
	var firstAt int64
	for now := base + 25*int64(time.Millisecond); now <= base+3100*int64(time.Millisecond); now += 25 * int64(time.Millisecond) {
		if outs := c.OnTick(now); len(outs) > 0 {
			if len(got) == 0 {
				firstAt = now - base
			}
			got = append(got, outs...)
		}
	}
	b := one(t, got)
	if firstAt < 3*sec {
		t.Errorf("NO_FRESH_FRAME after %v, want >= 3 s", time.Duration(firstAt))
	}
	if !b.Stale || b.StaleReason != batteryGrpc.StaleReason_STALE_REASON_NO_FRESH_FRAME {
		t.Errorf("stale=%v reason=%v", b.Stale, b.StaleReason)
	}
	if !near(b.VoltageV, 98) || !near(b.CurrentA, 20) || !near(b.PowerKw, 1.96) || b.StatusFlags != 0x3F {
		t.Errorf("values = V%v I%v P%v flags %#x, want last known", b.VoltageV, b.CurrentA, b.PowerKw, b.StatusFlags)
	}
	wantPct(t, "soc_pct", b.SocPct, 80)
	if b.Header.GetSourceMonoNs() != base {
		t.Errorf("source_mono_ns = %d, want the last frame's %d", b.Header.GetSourceMonoNs(), base)
	}

	// Dalsza cisza: nic wiecej, to nie jest ciagly strumien.
	for now := base + 3125*int64(time.Millisecond); now <= base+30*sec; now += 25 * int64(time.Millisecond) {
		if outs := c.OnTick(now); len(outs) != 0 {
			t.Fatalf("second NO_FRESH_FRAME at %v", time.Duration(now-base))
		}
	}
	if c.Stats()["stale_no_fresh"] != 1 {
		t.Errorf("stale_no_fresh = %d, want 1", c.Stats()["stale_no_fresh"])
	}

	// Nowa ramka przywraca stan, a nastepna cisza znowu daje jedno wyjscie.
	if b := one(t, c.OnFrame(jk(base+31*sec, 97, -10, 79, 0), base+31*sec)); b.Stale {
		t.Errorf("fresh frame after silence must be good: %v", b)
	}
	n := 0
	for now := base + 31*sec + 25*int64(time.Millisecond); now <= base+40*sec; now += 25 * int64(time.Millisecond) {
		n += len(c.OnTick(now))
	}
	if n != 1 {
		t.Errorf("NO_FRESH_FRAME outputs after second silence = %d, want 1", n)
	}
}

// Tick sprawdza wiek co 500 ms liczone z nowMono (a nie przy kazdym wywolaniu) i nic nie
// publikuje, gdy ramki plyna.
func TestTickPeriodAndFlowingFrames(t *testing.T) {
	c := New(testConfig())
	ms := int64(time.Millisecond)

	// Bez zadnej ramki nie ma czego publikowac.
	for now := base; now <= base+10*sec; now += 25 * ms {
		if outs := c.OnTick(now); len(outs) != 0 {
			t.Fatalf("tick without any frame published %v", outs)
		}
	}

	c = New(testConfig())
	// Ramki co 1 s, ticki co 25 ms: zadnych wyjsc z ticka.
	for now := base; now <= base+20*sec; now += 25 * ms {
		if now%sec == 0 {
			one(t, c.OnFrame(jk(now, 98, -20, 80, 0), now))
		}
		if outs := c.OnTick(now); len(outs) != 0 {
			t.Fatalf("tick published at %v although frames flow", time.Duration(now-base))
		}
	}

	// Ramka w t=0; pierwsze sprawdzenie ticka po 2,9 s ciszy i nastepne dopiero po 500 ms:
	// wiec NO_FRESH_FRAME wychodzi przy pierwszym sprawdzeniu >= 3 s, a nie przy kazdym ticku.
	c = New(testConfig())
	one(t, c.OnFrame(jk(base, 98, -20, 80, 0), base))
	if outs := c.OnTick(base + 2900*ms); len(outs) != 0 {
		t.Fatalf("tick at 2.9 s published")
	}
	if outs := c.OnTick(base + 3000*ms); len(outs) != 0 { // < 500 ms od poprzedniego sprawdzenia
		t.Errorf("tick 100 ms after the previous check must not check again")
	}
	if outs := c.OnTick(base + 3400*ms); len(outs) != 1 {
		t.Errorf("tick 500 ms after the previous check must publish, got %d outputs", len(outs))
	}
}

// Wiersz 8: ramka z migawki (cache can-bridge po starcie) starsza niz stale_after od razu
// daje NO_FRESH_FRAME, ale z jej wartosciami jako "ostatnimi znanymi". Potem tick nie dubluje.
func TestStartupCachedFrameIsStale(t *testing.T) {
	c := New(testConfig())
	b := one(t, c.OnFrame(jk(base, 98, -20, 80, 0), base+10*sec))
	if !b.Stale || b.StaleReason != batteryGrpc.StaleReason_STALE_REASON_NO_FRESH_FRAME {
		t.Errorf("stale=%v reason=%v", b.Stale, b.StaleReason)
	}
	if !near(b.VoltageV, 98) || !near(b.CurrentA, 20) || !near(b.PowerKw, 1.96) {
		t.Errorf("values = V%v I%v P%v, want the cached frame's", b.VoltageV, b.CurrentA, b.PowerKw)
	}
	wantPct(t, "soc_pct", b.SocPct, 80)
	if b.Header.GetSourceMonoNs() != base {
		t.Errorf("source_mono_ns = %d, want %d", b.Header.GetSourceMonoNs(), base)
	}
	for now := base + 10*sec; now <= base+20*sec; now += 25 * int64(time.Millisecond) {
		if outs := c.OnTick(now); len(outs) != 0 {
			t.Fatalf("tick duplicated NO_FRESH_FRAME at %v", time.Duration(now-base))
		}
	}
	// Kazda ramka o wieku tuz ponizej progu jest swieza.
	if b := one(t, New(testConfig()).OnFrame(jk(base, 98, -20, 80, 0), base+3*sec-1)); b.Stale {
		t.Errorf("frame younger than stale_after must be fresh: %v", b)
	}
}

// Powtorka tej samej (albo starszej) ramki po ponownym polaczeniu z can-bridge niczego
// nie publikuje.
func TestReplayedFrameIgnored(t *testing.T) {
	c := New(testConfig())
	one(t, c.OnFrame(jk(base, 98, -20, 80, 0), base))
	if outs := c.OnFrame(jk(base, 98, -20, 80, 0), base+sec); len(outs) != 0 {
		t.Errorf("replayed frame produced %d outputs", len(outs))
	}
	if outs := c.OnFrame(jk(base-sec, 50, -1, 10, 0), base+sec); len(outs) != 0 {
		t.Errorf("older frame produced %d outputs", len(outs))
	}
	if c.Stats()["old_frames"] != 2 || c.Stats()["frames"] != 1 {
		t.Errorf("stats = %v", c.Stats())
	}
}

func TestRoles(t *testing.T) {
	var c core.Core = New(testConfig())
	if c.Name() != "battery" {
		t.Errorf("name = %q", c.Name())
	}
	if _, ok := c.(core.FrameCore); !ok {
		t.Error("not a FrameCore")
	}
	if _, ok := c.(core.TickCore); !ok {
		t.Error("not a TickCore")
	}
	if got := c.(core.FrameCore).Frames(); len(got) != 1 || got[0] != "BMSMaster_JK_Pack" {
		t.Errorf("Frames() = %v", got)
	}
}

func TestFactoryDefaults(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	build := Factory(fs)
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	cr, err := build(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := cr.(*Core).cfg; got != testConfig() {
		t.Errorf("defaults = %+v, want %+v", got, testConfig())
	}
}

func TestFactoryOverridesAndValidation(t *testing.T) {
	build := func(args ...string) (core.Core, error) {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		b := Factory(fs)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		return b(nil)
	}
	cr, err := build("-battery-current-sign", "1", "-battery-jk-comm-error-bit", "3", "-battery-stale-after", "5s")
	if err != nil {
		t.Fatal(err)
	}
	if got := cr.(*Core).cfg; got.CurrentSign != 1 || got.JKCommErrorBit != 3 || got.StaleAfter != 5*time.Second {
		t.Errorf("config = %+v", got)
	}

	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"sign 0":            {[]string{"-battery-current-sign", "0"}, "-battery-current-sign"},
		"sign 2":            {[]string{"-battery-current-sign", "2"}, "-battery-current-sign"},
		"negative bit":      {[]string{"-battery-jk-comm-error-bit", "-1"}, "-battery-jk-comm-error-bit"},
		"bit too high":      {[]string{"-battery-jk-comm-error-bit", "32"}, "-battery-jk-comm-error-bit"},
		"zero stale after":  {[]string{"-battery-stale-after", "0s"}, "-battery-stale-after"},
		"empty frame":       {[]string{"-battery-frame", ""}, "-battery-frame"},
		"empty signal":      {[]string{"-battery-signal-voltage", ""}, "-battery-signal-voltage"},
		"signal not in DBC": {[]string{"-battery-signal-soc", "NoSuchSignal"}, "NoSuchSignal"},
	} {
		if _, err := build(tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, tc.want)
		}
	}
	// Nieznana ramka to blad powloki (nazwy rozwiazuje shell), nie rdzenia.
	if _, err := build("-battery-frame", "NoSuchFrame"); err != nil {
		t.Errorf("unknown frame must be left to the shell, got %v", err)
	}
}

func ptr(v float64) *float64 { return &v }

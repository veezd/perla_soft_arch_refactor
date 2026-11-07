package speed

import (
	"math"
	"testing"
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"

	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	ms        = int64(time.Millisecond)
	leftName  = "EngineLeft_STATIC_TPDO1"
	rightName = "EngineRight_STATIC_TPDO1"
	k         = 0.02199 // kmh_per_rpm z tabeli testow
	eps       = 1e-9
)

func newCore(t *testing.T, mutate ...func(*Config)) *Core {
	t.Helper()
	cfg := DefaultConfig()
	for _, m := range mutate {
		m(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func sig(name string, v float64) *canGrpc.Signal { return &canGrpc.Signal{Name: name, Value: v} }

// frameAt buduje ramke odebrana w chwili monoMs (ms, CLOCK_MONOTONIC).
func frameAt(name string, monoMs int64, signals ...*canGrpc.Signal) *canGrpc.Frame {
	return &canGrpc.Frame{Name: name, Signals: signals, ReceivedMonoNs: monoMs * ms}
}

func leftAt(monoMs int64, rpm float64) *canGrpc.Frame {
	return frameAt(leftName, monoMs, sig("LeftMotorRPM", rpm))
}

func rightAt(monoMs int64, rpm float64) *canGrpc.Frame {
	return frameAt(rightName, monoMs, sig("RightMotorRPM", rpm))
}

// feed podaje ramke rdzeniowi w chwili nowMs i zwraca wyjscia jako Speed.
func feed(t *testing.T, c *Core, nowMs int64, f *canGrpc.Frame) []*vehicleGrpc.Speed {
	t.Helper()
	return speeds(t, c.OnFrame(f, nowMs*ms))
}

func tick(t *testing.T, c *Core, nowMs int64) []*vehicleGrpc.Speed {
	t.Helper()
	return speeds(t, c.OnTick(nowMs*ms))
}

func speeds(t *testing.T, outs []core.Output) []*vehicleGrpc.Speed {
	t.Helper()
	var res []*vehicleGrpc.Speed
	for _, o := range outs {
		s := o.GetSpeed()
		if s == nil {
			t.Fatalf("output is not a Speed: %v", o)
		}
		res = append(res, s)
	}
	return res
}

func near(a, b float64) bool { return math.Abs(a-b) <= eps }

func wantSpeed(t *testing.T, got *vehicleGrpc.Speed, valid bool, src vehicleGrpc.SpeedSource, kmh float64) {
	t.Helper()
	if got == nil {
		t.Fatal("no output, want a Speed")
	}
	if got.GetValid() != valid || got.GetSource() != src || !near(got.GetSpeedKmh(), kmh) {
		t.Errorf("got valid=%v source=%v speed=%v, want valid=%v source=%v speed=%v",
			got.GetValid(), got.GetSource(), got.GetSpeedKmh(), valid, src, kmh)
	}
}

func last(s []*vehicleGrpc.Speed) *vehicleGrpc.Speed {
	if len(s) == 0 {
		return nil
	}
	return s[len(s)-1]
}

const (
	both  = vehicleGrpc.SpeedSource_SPEED_SOURCE_BOTH
	lonly = vehicleGrpc.SpeedSource_SPEED_SOURCE_LEFT_ONLY
	ronly = vehicleGrpc.SpeedSource_SPEED_SOURCE_RIGHT_ONLY
	none  = vehicleGrpc.SpeedSource_SPEED_SOURCE_NONE
)

// Wiersze 1-3 tabeli zadania 12 oraz przypadki z rpi_utilities/speed.py (w tests.py nie ma
// przypadkow predkosci: to generator ramek CAN, wiec przenosimy semantyke speed.py:
// wartosci bezwzgledne, jeden silnik = |X|*0.02199, dwa = (|L|+|R|)*0.010995).
func TestSpeedValues(t *testing.T) {
	type ev struct {
		tMs   int64
		right bool
		rpm   float64
	}
	for _, tc := range []struct {
		name   string
		events []ev
		src    vehicleGrpc.SpeedSource
		kmh    float64
	}{
		{"1 both fresh", []ev{{0, false, 1000}, {10, true, 1000}}, both, 21.99},
		{"2 left negative, abs values", []ev{{0, false, -1000}, {10, true, 1000}}, both, 21.99},
		{"3 only left", []ev{{0, false, 500}}, lonly, 10.995},
		{"py only right", []ev{{0, true, 500}}, ronly, 10.995},
		{"py only right negative", []ev{{0, true, -500}}, ronly, 10.995},
		{"py mean of different values", []ev{{0, false, 1000}, {10, true, 500}}, both, (1000 + 500) * 0.010995},
		{"py both negative", []ev{{0, false, -1000}, {10, true, -500}}, both, (1000 + 500) * 0.010995},
		{"py zero rpm is a valid speed", []ev{{0, false, 0}, {10, true, 0}}, both, 0},
		{"py later frame replaces the value", []ev{{0, false, 1000}, {10, true, 1000}, {100, false, 2000}}, both, (2000 + 1000) * 0.010995},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCore(t)
			var got *vehicleGrpc.Speed
			for _, e := range tc.events {
				f := leftAt(e.tMs, e.rpm)
				if e.right {
					f = rightAt(e.tMs, e.rpm)
				}
				if o := last(feed(t, c, e.tMs, f)); o != nil {
					got = o
				}
			}
			wantSpeed(t, got, true, tc.src, tc.kmh)
		})
	}
}

// Wiersz 4: L i R w t=0, L ponownie w t=400, tick w t=400 -> LEFT_ONLY (R nieswiezy w 400).
func TestRightGoesStaleWhileLeftKeepsComing(t *testing.T) {
	c := newCore(t)
	feed(t, c, 0, leftAt(0, 1000))
	feed(t, c, 0, rightAt(0, 1000))
	out := feed(t, c, 400, leftAt(400, 2000))
	wantSpeed(t, last(out), true, lonly, 2000*k)
	if extra := tick(t, c, 400); len(extra) != 0 {
		t.Errorf("tick after the frame published again: %v", extra)
	}
}

// Zrodlo zmienia sie tez na ticku, bez nowej ramki: R zestarzal sie, L jeszcze swiezy.
func TestSourceChangeOnTick(t *testing.T) {
	c := newCore(t)
	feed(t, c, 0, leftAt(0, 1000))
	feed(t, c, 0, rightAt(0, 1000))
	feed(t, c, 250, leftAt(250, 1000)) // BOTH, R w wieku 250 ms
	if o := tick(t, c, 300); len(o) != 0 {
		t.Fatalf("at 300 ms R is still fresh (age <= 300), got %v", o)
	}
	wantSpeed(t, last(tick(t, c, 301)), true, lonly, 1000*k)
}

// Wiersz 5: L i R w t=0, ticki do t=301 -> dokladnie jedno wyjscie valid=false, NONE,
// speed_kmh = ostatnia wazna wartosc.
func TestBothStalePublishesInvalidOnce(t *testing.T) {
	c := newCore(t)
	feed(t, c, 0, leftAt(0, 1000))
	feed(t, c, 0, rightAt(0, 1000))
	var all []*vehicleGrpc.Speed
	for now := int64(25); now <= 300; now += 25 {
		all = append(all, tick(t, c, now)...)
	}
	all = append(all, tick(t, c, 301)...)
	for now := int64(325); now <= 1000; now += 25 {
		all = append(all, tick(t, c, now)...)
	}
	var invalid []*vehicleGrpc.Speed
	for _, s := range all {
		if !s.GetValid() {
			invalid = append(invalid, s)
		}
	}
	if len(invalid) != 1 {
		t.Fatalf("got %d valid=false outputs, want exactly 1 (all: %d)", len(invalid), len(all))
	}
	wantSpeed(t, invalid[0], false, none, 1000*k)
	if invalid[0].GetLeftRpm() != 1000 || invalid[0].RightRpm == nil {
		t.Errorf("diagnostic rpm should stay known after the motors go stale: %v", invalid[0])
	}
}

// Wiersz 6: start z ramkami z cache can-bridge starszymi o 10 s -> valid=false, NONE.
func TestStartupWithOldCachedFrames(t *testing.T) {
	c := newCore(t)
	now := int64(20_000)
	var all []*vehicleGrpc.Speed
	all = append(all, feed(t, c, now, leftAt(now-10_000, 800))...)
	all = append(all, feed(t, c, now, rightAt(now-10_000, 900))...)
	all = append(all, tick(t, c, now+25)...)
	if len(all) == 0 {
		t.Fatal("no output for cached frames")
	}
	for _, s := range all {
		wantSpeed(t, s, false, none, 0)
	}
	// po swiezej ramce wracamy do valid=true natychmiast
	wantSpeed(t, last(feed(t, c, now+30, leftAt(now+30, 100))), true, lonly, 100*k)
}

// Wiersz 7: 10 ramek w 40 ms -> w tym oknie tylko pierwsze wyjscie (limit czestotliwosci);
// ostatnia wartosc serii jest domykana na ticku po 50 ms.
func TestRateLimit(t *testing.T) {
	c := newCore(t)
	var inWindow []*vehicleGrpc.Speed
	for i := range int64(10) {
		inWindow = append(inWindow, feed(t, c, i*4, leftAt(i*4, float64(100*(i+1))))...)
	}
	if len(inWindow) != 1 {
		t.Fatalf("got %d outputs in 40 ms, want 1 (the first)", len(inWindow))
	}
	wantSpeed(t, inWindow[0], true, lonly, 100*k)
	if o := tick(t, c, 49); len(o) != 0 {
		t.Errorf("tick before the interval elapsed published: %v", o)
	}
	trailing := tick(t, c, 50)
	if len(trailing) != 1 {
		t.Fatalf("tick at 50 ms: got %d outputs, want the trailing one", len(trailing))
	}
	wantSpeed(t, trailing[0], true, lonly, 1000*k) // 10. ramka
	if o := tick(t, c, 75); len(o) != 0 {
		t.Errorf("trailing output published twice: %v", o)
	}
}

func TestZeroMinPublishIntervalPublishesEveryFrame(t *testing.T) {
	c := newCore(t, func(c *Config) { c.MinPublishInterval = 0 })
	for i := range int64(5) {
		if got := len(feed(t, c, i, leftAt(i, 100))); got != 1 {
			t.Fatalf("frame %d: %d outputs, want 1", i, got)
		}
	}
}

// Wiersz 8: brak ramek przez 1 s po opublikowanym valid=false -> heartbeat po 1 s.
func TestHeartbeatAfterInvalid(t *testing.T) {
	c := newCore(t)
	feed(t, c, 0, leftAt(0, 1000))
	wantSpeed(t, last(tick(t, c, 301)), false, none, 1000*k) // publikacja valid=false w t=301
	for now := int64(325); now < 1301; now += 25 {
		if o := tick(t, c, now); len(o) != 0 {
			t.Fatalf("t=%d: unexpected output %v", now, o)
		}
	}
	hb := tick(t, c, 1301)
	if len(hb) != 1 {
		t.Fatalf("heartbeat missing at 1 s after the last publish: %v", hb)
	}
	wantSpeed(t, hb[0], false, none, 1000*k)
	if o := tick(t, c, 1326); len(o) != 0 {
		t.Errorf("second heartbeat too early: %v", o)
	}
	if len(tick(t, c, 2301)) != 1 {
		t.Error("no heartbeat one second later")
	}
}

// Heartbeat dziala tez przy dlugim limicie czestotliwosci: cisza na wyjsciu nie trwa dluzej niz 1 s.
func TestHeartbeatWhileValid(t *testing.T) {
	c := newCore(t, func(c *Config) { c.MinPublishInterval = time.Hour })
	if len(feed(t, c, 0, leftAt(0, 1000))) != 1 {
		t.Fatal("first frame must publish")
	}
	for now := int64(100); now < 1000; now += 100 {
		if o := feed(t, c, now, leftAt(now, 1000)); len(o) != 0 {
			t.Fatalf("t=%d: %v", now, o)
		}
	}
	wantSpeed(t, last(feed(t, c, 1000, leftAt(1000, 1000))), true, lonly, 1000*k)
}

// valid zmienia sie natychmiast, nawet w oknie limitu czestotliwosci.
func TestValidChangeIsImmediate(t *testing.T) {
	c := newCore(t)
	feed(t, c, 0, leftAt(0, 1000))
	wantSpeed(t, last(tick(t, c, 301)), false, none, 1000*k)
	wantSpeed(t, last(feed(t, c, 310, leftAt(310, 500))), true, lonly, 500*k) // 9 ms po poprzednim
}

// Wiersz 9: ramka bez LeftMotorRPM -> brak wyjscia, bad_frames=1, stan nietkniety.
func TestMissingSignal(t *testing.T) {
	c := newCore(t)
	if out := feed(t, c, 0, frameAt(leftName, 0, sig("LeftMotorCurrent", 5))); len(out) != 0 {
		t.Fatalf("output for a frame without the signal: %v", out)
	}
	if got := c.Stats()["bad_frames"]; got != 1 {
		t.Errorf("bad_frames = %d, want 1", got)
	}
	if got := c.Stats()["frames_left"]; got != 0 {
		t.Errorf("frames_left = %d, want 0", got)
	}
	wantSpeed(t, last(feed(t, c, 10, rightAt(10, 500))), true, ronly, 500*k)
}

// Wiersz 10: NaN (i +-Inf) -> ramka zignorowana (licznik bad_frames), poprzednia wartosc zostaje.
func TestNaNAndInfAreIgnored(t *testing.T) {
	for name, bad := range map[string]float64{"NaN": math.NaN(), "+Inf": math.Inf(1), "-Inf": math.Inf(-1)} {
		t.Run(name, func(t *testing.T) {
			c := newCore(t)
			if out := feed(t, c, 0, leftAt(0, bad)); len(out) != 0 {
				t.Fatalf("output for %s: %v", name, out)
			}
			if got := c.Stats()["bad_frames"]; got != 1 {
				t.Errorf("bad_frames = %d, want 1", got)
			}
			wantSpeed(t, last(feed(t, c, 10, leftAt(10, 1000))), true, lonly, 1000*k)
			if out := feed(t, c, 100, leftAt(100, bad)); len(out) != 0 {
				t.Errorf("output for a bad frame after a good one: %v", out)
			}
			if got := c.Stats()["bad_frames"]; got != 2 {
				t.Errorf("bad_frames = %d, want 2", got)
			}
			// poprzednia wartosc zostala: lewy nadal 1000 (R dolacza w t=120, L ma wtedy 110 ms)
			wantSpeed(t, last(feed(t, c, 120, rightAt(120, 1000))), true, both, 1000*k)
		})
	}
}

// Regula 4: left_rpm/right_rpm to surowe wartosci ze znakiem, gdy znane.
func TestRawRPMAreSigned(t *testing.T) {
	c := newCore(t)
	o := last(feed(t, c, 0, leftAt(0, -1000)))
	if o.LeftRpm == nil || *o.LeftRpm != -1000 || o.RightRpm != nil {
		t.Errorf("left only: left_rpm=%v right_rpm=%v, want -1000 and unset", o.LeftRpm, o.RightRpm)
	}
	o = last(feed(t, c, 10, rightAt(10, 500)))
	if o.LeftRpm == nil || *o.LeftRpm != -1000 || o.RightRpm == nil || *o.RightRpm != 500 {
		t.Errorf("both: left_rpm=%v right_rpm=%v", o.LeftRpm, o.RightRpm)
	}
}

// Regula 7: header.source_* = czas najnowszej uzytej ramki silnika.
func TestHeaderSourceTimes(t *testing.T) {
	withTime := func(f *canGrpc.Frame, unixNs int64) *canGrpc.Frame {
		f.Timestamp = timestamppb.New(time.Unix(0, unixNs))
		return f
	}
	c := newCore(t)
	o := last(feed(t, c, 0, withTime(leftAt(0, 1000), 7_000_000_000_123)))
	if h := o.GetHeader(); h.GetSourceMonoNs() != 0 || h.GetSourceUnixNs() != 7_000_000_000_123 {
		t.Errorf("left only: header = %v", h)
	}
	o = last(feed(t, c, 10, withTime(rightAt(10, 1000), 7_000_010_000_456)))
	if h := o.GetHeader(); h.GetSourceMonoNs() != 10*ms || h.GetSourceUnixNs() != 7_000_010_000_456 {
		t.Errorf("both: header = %v, want the newer (right) frame", h)
	}
	// L nieswiezy: uzyta jest tylko R
	o = last(feed(t, c, 400, withTime(rightAt(400, 1000), 7_000_400_000_789)))
	if o.GetSource() != ronly {
		t.Fatalf("source = %v", o.GetSource())
	}
	if h := o.GetHeader(); h.GetSourceMonoNs() != 400*ms || h.GetSourceUnixNs() != 7_000_400_000_789 {
		t.Errorf("right only: header = %v", h)
	}
	// oba nieswieze: najnowsza znana ramka (informacyjnie)
	o = last(tick(t, c, 800))
	wantSpeed(t, o, false, none, 1000*k)
	if h := o.GetHeader(); h.GetSourceMonoNs() != 400*ms {
		t.Errorf("none: header = %v, want newest known frame", h)
	}
}

// Ramka bez received_mono_ns jest traktowana jako odebrana "teraz" (jak w petli).
func TestFrameWithoutMonoIsNow(t *testing.T) {
	c := newCore(t)
	f := &canGrpc.Frame{Name: leftName, Signals: []*canGrpc.Signal{sig("LeftMotorRPM", 1000)}}
	wantSpeed(t, last(feed(t, c, 5000, f)), true, lonly, 1000*k)
	if h := last(tick(t, c, 5000+1000)).GetHeader(); h.GetSourceMonoNs() != 5000*ms {
		t.Errorf("source_mono_ns = %d, want %d", h.GetSourceMonoNs(), 5000*ms)
	}
}

// Starsza ramka (np. migawka can-bridge po ponownym polaczeniu) nie cofa nowszej wartosci.
func TestOlderFrameDoesNotOverrideNewer(t *testing.T) {
	c := newCore(t)
	feed(t, c, 1000, leftAt(1000, 1000))
	if out := feed(t, c, 1010, leftAt(500, 5000)); len(out) != 0 {
		t.Errorf("older frame published: %v", out)
	}
	if got := c.Stats()["bad_frames"]; got != 0 {
		t.Errorf("an older frame is not a bad frame, bad_frames = %d", got)
	}
	// lewy nadal 1000 (gdyby przyjal 5000, srednia dalaby 3000*k)
	wantSpeed(t, last(feed(t, c, 1050, rightAt(1050, 1000))), true, both, 1000*k)
}

func TestIgnoresOtherFrames(t *testing.T) {
	c := newCore(t)
	if out := feed(t, c, 0, frameAt("Some_Other_Frame", 0, sig("LeftMotorRPM", 1000))); len(out) != 0 {
		t.Errorf("output for an unrelated frame: %v", out)
	}
	if got := c.Stats()["bad_frames"]; got != 0 {
		t.Errorf("bad_frames = %d, want 0", got)
	}
	if out := tick(t, c, 1500); len(out) != 0 {
		t.Errorf("tick without any motor frame published: %v", out)
	}
}

// Oba sygnaly w jednej ramce (inna konfiguracja flag) tez dzialaja.
func TestBothSignalsInOneFrame(t *testing.T) {
	c := newCore(t, func(c *Config) {
		c.LeftFrame, c.RightFrame = "Motors", "Motors"
		c.LeftSignal, c.RightSignal = "L", "R"
	})
	if got := c.Frames(); len(got) != 1 || got[0] != "Motors" {
		t.Errorf("Frames() = %v", got)
	}
	out := feed(t, c, 0, frameAt("Motors", 0, sig("L", 1000), sig("R", -500)))
	wantSpeed(t, last(out), true, both, (1000+500)*0.010995)
}

func TestFramesAndName(t *testing.T) {
	c := newCore(t)
	if got := c.Frames(); len(got) != 2 || got[0] != leftName || got[1] != rightName {
		t.Errorf("Frames() = %v", got)
	}
	if c.Name() != "speed" {
		t.Errorf("Name() = %q", c.Name())
	}
}

func TestStats(t *testing.T) {
	c := newCore(t)
	feed(t, c, 0, leftAt(0, 1000))
	feed(t, c, 10, rightAt(10, 1000))
	feed(t, c, 20, rightAt(20, math.NaN()))
	want := map[string]uint64{"frames_left": 1, "frames_right": 1, "published": 2, "bad_frames": 1}
	for name, v := range want {
		if got := c.Stats()[name]; got != v {
			t.Errorf("%s = %d, want %d", name, got, v)
		}
	}
}

func TestConfigValidate(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"empty left frame":    func(c *Config) { c.LeftFrame = "" },
		"empty left signal":   func(c *Config) { c.LeftSignal = "" },
		"empty right frame":   func(c *Config) { c.RightFrame = "" },
		"empty right signal":  func(c *Config) { c.RightSignal = "" },
		"zero kmh per rpm":    func(c *Config) { c.KmhPerRPM = 0 },
		"negative kmh":        func(c *Config) { c.KmhPerRPM = -0.02 },
		"NaN kmh":             func(c *Config) { c.KmhPerRPM = math.NaN() },
		"Inf kmh":             func(c *Config) { c.KmhPerRPM = math.Inf(1) },
		"zero stale":          func(c *Config) { c.MotorStaleAfter = 0 },
		"negative interval":   func(c *Config) { c.MinPublishInterval = -time.Millisecond },
		"negative stale time": func(c *Config) { c.MotorStaleAfter = -time.Second },
	} {
		cfg := DefaultConfig()
		mutate(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: New accepted the config", name)
		}
	}
	if err := DefaultConfig().Validate(); err != nil {
		t.Errorf("defaults rejected: %v", err)
	}
}

// Wyjscie jest nowym, niezaleznym obiektem: zmiana go przez konsumenta nie psuje stanu rdzenia.
func TestOutputsAreIndependent(t *testing.T) {
	c := newCore(t)
	a := last(feed(t, c, 0, leftAt(0, 1000)))
	a.SpeedKmh = 999
	*a.LeftRpm = 999
	b := last(tick(t, c, 1000))
	if b == nil || b.GetSpeedKmh() == 999 || b.GetLeftRpm() == 999 {
		t.Errorf("a published output aliases core state: %v", b)
	}
}

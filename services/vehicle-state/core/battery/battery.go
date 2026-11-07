// Package battery to rdzen baterii (JK) vehicle-state: zamienia ramke BMSMaster_JK_Pack na
// zweryfikowany battery.v1.BatteryPack. To jedyne miejsce w systemie, ktore zna reguly pakietu
// JK (bit bledu komunikacji, znak pradu, niepoprawne napiecie). Rdzen jest czysty (G8): zadnej
// sieci, dysku, goroutyn ani time.Now(); "teraz" to argument nowMono.
//
// Wszystkie sygnaly przychodza w jednej ramce, wiec opisuja jeden moment pomiaru i nic nie
// jest buforowane miedzy ramkami. Wartosci ostatniego wiarygodnego odczytu rdzen pamieta tylko
// po to, zeby przy niewiarygodnej ramce (stale=true) nie publikowac zer, ktore wygladalyby jak
// pusta bateria.
package battery

import (
	"math"
	"time"

	batteryGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/battery/v1"
	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// tickPeriod to okres sprawdzania braku ramek; powloka daje tick co 25 ms, rdzen odmierza
// swoje 500 ms z nowMono.
const tickPeriod = 500 * time.Millisecond

// Config to ustawienia rdzenia (flagi -battery-*, patrz Factory).
type Config struct {
	Frame             string        // nazwa ramki z DBC
	SignalVoltage     string        // [V]
	SignalCurrent     string        // [A], znak wg JK (wg DBC: + ladowanie, - rozladowanie)
	SignalSOC         string        // [%]
	SignalSOH         string        // [%]
	SignalStatusFlags string        // maska bitowa
	CurrentSign       int           // +1 albo -1: current_a = CurrentSign * PackCurrent, dodatni = rozladowanie
	JKCommErrorBit    int           // numer bitu bledu komunikacji w StatusFlags
	StaleAfter        time.Duration // brak ramki tak dlugo = NO_FRESH_FRAME
}

// reading to ostatni wiarygodny odczyt.
type reading struct {
	voltageV, currentA, powerKw float64
	soc, soh                    *float64
}

// Core to rdzen baterii. Implementuje core.FrameCore i core.TickCore.
type Core struct {
	cfg Config

	last reading // ostatni wiarygodny odczyt (wartosci dla wyjsc stale)

	// Ostatnia przyjeta ramka: do wieku (tick) i do naglowka source_* wyjsc z ticka.
	seen          bool
	lastMono      int64
	lastUnixNs    int64
	lastFlags     uint32
	noFreshSent   bool  // NO_FRESH_FRAME juz opublikowane dla tej ciszy: publikujemy raz
	nextCheckMono int64 // od kiedy tick znow sprawdza wiek ramki

	frames, staleJKComm, staleVoltage, staleMissing, staleNoFresh uint64
	badSOC, badSOH, oldFrames                                     uint64
}

// New tworzy rdzen; cfg musi byc zwalidowane (patrz Factory).
func New(cfg Config) *Core { return &Core{cfg: cfg} }

func (c *Core) Name() string { return "battery" }

// Frames zwraca ramke pakietu JK.
func (c *Core) Frames() []string { return []string{c.cfg.Frame} }

// Stats zwraca liczniki (nazwy jak w perlakit/status): frames, stale_jk_comm, stale_voltage,
// stale_missing, stale_no_fresh, bad_soc, bad_soh, old_frames. Wolane z goroutyny petli.
func (c *Core) Stats() map[string]uint64 {
	return map[string]uint64{
		"frames":         c.frames,
		"stale_jk_comm":  c.staleJKComm,
		"stale_voltage":  c.staleVoltage,
		"stale_missing":  c.staleMissing,
		"stale_no_fresh": c.staleNoFresh,
		"bad_soc":        c.badSOC,
		"bad_soh":        c.badSOH,
		"old_frames":     c.oldFrames,
	}
}

// OnFrame weryfikuje ramke i zwraca dokladnie jedno BatteryPack. Wyjatek: ramka nie nowsza niz
// juz przyjeta (powtorka migawki po ponownym polaczeniu z can-bridge) jest pomijana.
func (c *Core) OnFrame(f *canGrpc.Frame, nowMono int64) []core.Output {
	mono := f.GetReceivedMonoNs()
	if mono <= 0 {
		mono = nowMono // can-bridge nie podal czasu: ramka przyszla "teraz" (jak w petli)
	}
	if c.seen && mono <= c.lastMono {
		c.oldFrames++
		return nil
	}
	c.frames++
	var unixNs int64
	if ts := f.GetTimestamp(); ts != nil {
		unixNs = ts.AsTime().UnixNano()
	}

	sig := make(map[string]float64, len(f.GetSignals()))
	for _, s := range f.GetSignals() {
		sig[s.GetName()] = s.GetValue()
	}
	voltage, hasV := sig[c.cfg.SignalVoltage]
	current, hasI := sig[c.cfg.SignalCurrent]
	rawFlags, hasF := sig[c.cfg.SignalStatusFlags]
	hasV = hasV && !math.IsNaN(voltage)
	hasI = hasI && !math.IsNaN(current) && !math.IsInf(current, 0)
	hasF = hasF && rawFlags >= 0 && rawFlags <= math.MaxUint32 // NaN odpada na porownaniu
	var flags uint32
	if hasF {
		flags = uint32(math.Round(rawFlags))
	}

	c.seen, c.lastMono, c.lastUnixNs, c.lastFlags = true, mono, unixNs, flags

	// Jedna przyczyna na ramke; kolejnosc: brak sygnalu, blad komunikacji JK, napiecie.
	reason := batteryGrpc.StaleReason_STALE_REASON_UNSPECIFIED
	switch {
	case !hasV || !hasI || !hasF:
		reason = batteryGrpc.StaleReason_STALE_REASON_SIGNAL_MISSING
		c.staleMissing++
	case flags&(1<<uint(c.cfg.JKCommErrorBit)) != 0:
		// BMS Master gubi lacznosc z JK: napiecie, prad i SOC sa zamrozone, a nie zmierzone.
		reason = batteryGrpc.StaleReason_STALE_REASON_JK_COMM_ERROR
		c.staleJKComm++
	case !(voltage > 0):
		reason = batteryGrpc.StaleReason_STALE_REASON_INVALID_VOLTAGE
		c.staleVoltage++
	}
	if reason != batteryGrpc.StaleReason_STALE_REASON_UNSPECIFIED {
		c.noFreshSent = false // ramki plyna, tylko niewiarygodne: to nie jest cisza
		return c.out(c.last, true, reason, flags)
	}

	// Odczyt wiarygodny.
	currentA := float64(c.cfg.CurrentSign) * current
	c.last = reading{
		voltageV: voltage,
		currentA: currentA,
		powerKw:  voltage * currentA / 1000, // + pobor, - ladowanie/rekuperacja/MPPT
		soc:      percent(sig, c.cfg.SignalSOC, &c.badSOC),
		soh:      percent(sig, c.cfg.SignalSOH, &c.badSOH),
	}

	if time.Duration(nowMono-mono) >= c.cfg.StaleAfter {
		// Ramka z migawki starsza niz stale_after: jej wartosci to "ostatnie znane".
		c.noFreshSent = true
		c.staleNoFresh++
		return c.out(c.last, true, batteryGrpc.StaleReason_STALE_REASON_NO_FRESH_FRAME, flags)
	}
	c.noFreshSent = false
	return c.out(c.last, false, batteryGrpc.StaleReason_STALE_REASON_UNSPECIFIED, flags)
}

// OnTick co 500 ms sprawdza wiek ostatniej ramki: po StaleAfter ciszy publikuje raz
// stale=true, NO_FRESH_FRAME z ostatnimi znanymi wartosciami. Bez zadnej ramki nie publikuje
// nic (nie ma czego pokazac jako "ostatnie znane"; brak stanu widzi konsument).
func (c *Core) OnTick(nowMono int64) []core.Output {
	if nowMono < c.nextCheckMono {
		return nil
	}
	c.nextCheckMono = nowMono + int64(tickPeriod)
	if !c.seen || c.noFreshSent || time.Duration(nowMono-c.lastMono) < c.cfg.StaleAfter {
		return nil
	}
	c.noFreshSent = true
	c.staleNoFresh++
	return c.out(c.last, true, batteryGrpc.StaleReason_STALE_REASON_NO_FRESH_FRAME, c.lastFlags)
}

// percent zwraca wartosc sygnalu z zakresu 0..100 albo nil: brak sygnalu to nil bez licznika,
// wartosc poza zakresem (albo NaN) to nil i licznik bad.
func percent(sig map[string]float64, name string, bad *uint64) *float64 {
	v, ok := sig[name]
	if !ok {
		return nil
	}
	if !(v >= 0 && v <= 100) {
		*bad++
		return nil
	}
	return &v
}

// out sklada BatteryPack z odczytu r; naglowek source_* pochodzi z ostatniej przyjetej ramki.
// Wyjscie jest niemutowalne, wiec wskazniki soc/soh kopiujemy (rdzen trzyma r dalej).
func (c *Core) out(r reading, stale bool, reason batteryGrpc.StaleReason, flags uint32) []core.Output {
	b := &batteryGrpc.BatteryPack{
		Header:      &commonGrpc.Header{SourceUnixNs: c.lastUnixNs, SourceMonoNs: c.lastMono},
		VoltageV:    r.voltageV,
		CurrentA:    r.currentA,
		PowerKw:     r.powerKw,
		SocPct:      cloneFloat(r.soc),
		SohPct:      cloneFloat(r.soh),
		Stale:       stale,
		StaleReason: reason,
		StatusFlags: flags,
	}
	return []core.Output{&stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_Battery{Battery: b}}}
}

func cloneFloat(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// Package vehiclestatus to rdzen statusu pojazdu vehicle-state: zamienia sygnaly sterowania
// (bieg PRND, swiatla, kierunkowskazy, awaryjne) z wartosci liczbowych CAN na
// vehicle.v1.VehicleStatus z enumami semantycznymi. Nie wybiera ikon (to prezentacja)
// i nie ma logiki swiatel: tylko odzwierciedla stan. Rdzen jest czysty (G8): zadnej sieci,
// dysku, goroutyn ani time.Now(); "teraz" to argument nowMono.
//
// Dwie ramki, dwie natury:
//   - Dashboard_Control (PRND, cykl 100 ms): bieg ma swiezosc (gear_freshness) liczona z wieku
//     ramki wzgledem -status-gear-stale-after; przed pierwsza ramka MISSING.
//   - Dashboard_Lights (zdarzeniowa, GenMsgCycleTime 0): wiek ramki nic nie znaczy, wiec swiatla
//     nie maja swiezosci; lights_known=false dopoki nie przyszla pierwsza ramka (takze z cache
//     can-bridge). Waznosc lacza CAN dokleja rdzen wyswietlacza.
//
// Publikacja: przy kazdej zmianie ktoregokolwiek pola oraz co 1 s (heartbeat); tick ocenia
// swiezosc biegu na nowo.
package vehiclestatus

import (
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// heartbeatPeriod to najdluzszy odstep miedzy publikacjami, gdy nic sie nie zmienia.
const heartbeatPeriod = time.Second

// Sygnaly ramki swiatel. Zadanie 17 daje flagi tylko dla biegu i nazw ramek, wiec te cztery
// nazwy sa stale (walidowane z DBC przy starcie).
const (
	sigHeadlights = "Headlights"
	sigTurnLeft   = "TurnSignal_Left"
	sigTurnRight  = "TurnSignal_Right"
	sigEmergency  = "Emergency"
)

// Config to ustawienia rdzenia (flagi -status-*, patrz Factory).
type Config struct {
	ControlFrame   string        // nazwa ramki z biegiem w DBC (Dashboard_Control)
	GearSignal     string        // sygnal biegu (PRND)
	LightsFrame    string        // nazwa ramki swiatel w DBC (Dashboard_Lights)
	GearStaleAfter time.Duration // ramka biegu starsza niz to = gear_freshness STALE
}

// view to pola publikowanego statusu; porownywalna, zeby wykryc zmiane.
type view struct {
	gear        vehicleGrpc.Gear
	freshness   commonGrpc.Freshness
	headlights  vehicleGrpc.Headlights
	turnLeft    vehicleGrpc.TurnSignal
	turnRight   vehicleGrpc.TurnSignal
	hazard      bool
	lightsKnown bool
}

// Core to rdzen statusu pojazdu. Implementuje core.FrameCore i core.TickCore.
type Core struct {
	cfg Config

	// Ostatnie przyjete wartosci (przed pierwsza ramka: UNSPECIFIED).
	gear        vehicleGrpc.Gear
	headlights  vehicleGrpc.Headlights
	turnLeft    vehicleGrpc.TurnSignal
	turnRight   vehicleGrpc.TurnSignal
	hazard      bool
	lightsKnown bool

	controlSeen bool
	controlMono int64 // received_mono_ns ostatniej przyjetej ramki biegu
	lightsSeen  bool
	lightsMono  int64 // received_mono_ns ostatniej przyjetej ramki swiatel

	// Naglowek source_*: najnowsza przyjeta ramka (obu rodzajow).
	srcMono, srcUnixNs int64

	published   bool
	lastView    view  // to, co poszlo w ostatniej publikacji
	lastPubMono int64 // nowMono ostatniej publikacji (heartbeat)

	framesControl, framesLights, unknownValue, missingSignal, oldFrames uint64
}

// New tworzy rdzen; cfg musi byc zwalidowane (patrz Factory).
func New(cfg Config) *Core { return &Core{cfg: cfg} }

func (c *Core) Name() string { return "vehiclestatus" }

// Frames zwraca ramke biegu i ramke swiatel.
func (c *Core) Frames() []string { return []string{c.cfg.ControlFrame, c.cfg.LightsFrame} }

// Stats zwraca liczniki (nazwy jak w perlakit/status): frames_control, frames_lights,
// unknown_value, missing_signal, old_frames. Wolane z goroutyny petli.
func (c *Core) Stats() map[string]uint64 {
	return map[string]uint64{
		"frames_control": c.framesControl,
		"frames_lights":  c.framesLights,
		"unknown_value":  c.unknownValue,
		"missing_signal": c.missingSignal,
		"old_frames":     c.oldFrames,
	}
}

// OnFrame przyjmuje ramke biegu albo swiatel i publikuje status, gdy cos sie zmienilo
// (takze swiezosc biegu: np. po ramce po dlugiej ciszy STALE -> FRESH). Pomijane sa:
// ramka nie nowsza niz juz przyjeta tego rodzaju (powtorka migawki po ponownym polaczeniu
// z can-bridge, old_frames) oraz ramka bez ktoregos ze swoich sygnalow (missing_signal).
func (c *Core) OnFrame(f *canGrpc.Frame, nowMono int64) []core.Output {
	mono := f.GetReceivedMonoNs()
	if mono <= 0 {
		mono = nowMono // can-bridge nie podal czasu: ramka przyszla "teraz" (jak w petli)
	}
	switch f.GetName() {
	case c.cfg.ControlFrame:
		return c.onControl(f, mono, nowMono)
	case c.cfg.LightsFrame:
		return c.onLights(f, mono, nowMono)
	}
	return nil
}

func (c *Core) onControl(f *canGrpc.Frame, mono, nowMono int64) []core.Output {
	if c.controlSeen && mono <= c.controlMono {
		c.oldFrames++
		return nil
	}
	sig := signals(f)
	raw, ok := sig[c.cfg.GearSignal]
	if !ok {
		c.missingSignal++
		return nil
	}
	c.framesControl++
	c.controlSeen, c.controlMono = true, mono
	c.noteSource(f, mono)

	g, known := lookup(gearTable, raw)
	if !known {
		g = vehicleGrpc.Gear_GEAR_UNKNOWN
		c.unknownValue++
	}
	c.gear = g
	return c.publishIfChanged(nowMono)
}

func (c *Core) onLights(f *canGrpc.Frame, mono, nowMono int64) []core.Output {
	if c.lightsSeen && mono <= c.lightsMono {
		c.oldFrames++
		return nil
	}
	sig := signals(f)
	hl, okH := sig[sigHeadlights]
	tl, okL := sig[sigTurnLeft]
	tr, okR := sig[sigTurnRight]
	em, okE := sig[sigEmergency]
	if !okH || !okL || !okR || !okE {
		c.missingSignal++ // ramka swiatel jest atomowa: czesciowej nie przyjmujemy
		return nil
	}
	c.framesLights++
	c.lightsSeen, c.lightsMono, c.lightsKnown = true, mono, true
	c.noteSource(f, mono)

	var known bool
	if c.headlights, known = lookup(headlightsTable, hl); !known {
		c.headlights = vehicleGrpc.Headlights_HEADLIGHTS_UNKNOWN
		c.unknownValue++
	}
	if c.turnLeft, known = lookup(turnSignalTable, tl); !known {
		c.turnLeft = vehicleGrpc.TurnSignal_TURN_SIGNAL_UNKNOWN
		c.unknownValue++
	}
	if c.turnRight, known = lookup(turnSignalTable, tr); !known {
		c.turnRight = vehicleGrpc.TurnSignal_TURN_SIGNAL_UNKNOWN
		c.unknownValue++
	}
	// Emergency nie ma wartosci "UNKNOWN" w proto (bool): wartosc spoza tabeli liczy sie
	// w unknown_value i daje hazard=false.
	if c.hazard, known = lookup(hazardTable, em); !known {
		c.hazard = false
		c.unknownValue++
	}
	return c.publishIfChanged(nowMono)
}

// OnTick ocenia swiezosc biegu na nowo: zmiana (np. FRESH -> STALE po przekroczeniu
// gear-stale-after) jest publikowana od razu, a gdy nic sie nie zmienia, status idzie co 1 s.
// Pierwszy tick publikuje stan poczatkowy (gear_freshness MISSING, lights_known=false), jesli
// przedtem nic nie wyszlo: cisza na magistrali ma byc widoczna jako MISSING, a nie jako brak statusu.
func (c *Core) OnTick(nowMono int64) []core.Output {
	if !c.published || c.view(nowMono) != c.lastView || nowMono-c.lastPubMono >= int64(heartbeatPeriod) {
		return c.publish(nowMono)
	}
	return nil
}

// publishIfChanged publikuje, gdy to pierwsza publikacja albo zmienilo sie ktores pole.
func (c *Core) publishIfChanged(nowMono int64) []core.Output {
	if c.published && c.view(nowMono) == c.lastView {
		return nil
	}
	return c.publish(nowMono)
}

// freshness: MISSING przed pierwsza ramka biegu, FRESH gdy ramka ma najwyzej gear-stale-after,
// inaczej STALE. Wiek liczony z received_mono_ns ramki (cache z mostka moze byc stary).
func (c *Core) freshness(nowMono int64) commonGrpc.Freshness {
	switch {
	case !c.controlSeen:
		return commonGrpc.Freshness_FRESHNESS_MISSING
	case time.Duration(nowMono-c.controlMono) <= c.cfg.GearStaleAfter:
		return commonGrpc.Freshness_FRESHNESS_FRESH
	}
	return commonGrpc.Freshness_FRESHNESS_STALE
}

func (c *Core) view(nowMono int64) view {
	return view{
		gear: c.gear, freshness: c.freshness(nowMono),
		headlights: c.headlights, turnLeft: c.turnLeft, turnRight: c.turnRight,
		hazard: c.hazard, lightsKnown: c.lightsKnown,
	}
}

// publish ssklada wyjscie z biezacego stanu. Wyjscie jest niemutowalne, wiec za kazdym razem
// powstaje nowa wiadomosc.
func (c *Core) publish(nowMono int64) []core.Output {
	v := c.view(nowMono)
	c.published, c.lastView, c.lastPubMono = true, v, nowMono
	vs := &vehicleGrpc.VehicleStatus{
		Header:        &commonGrpc.Header{SourceUnixNs: c.srcUnixNs, SourceMonoNs: c.srcMono},
		Gear:          v.gear,
		GearFreshness: v.freshness,
		Headlights:    v.headlights,
		TurnLeft:      v.turnLeft,
		TurnRight:     v.turnRight,
		Hazard:        v.hazard,
		LightsKnown:   v.lightsKnown,
	}
	return []core.Output{&stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_VehicleStatus{VehicleStatus: vs}}}
}

// noteSource zapamietuje czas najnowszej przyjetej ramki dla naglowka source_*.
func (c *Core) noteSource(f *canGrpc.Frame, mono int64) {
	if mono < c.srcMono {
		return
	}
	c.srcMono = mono
	c.srcUnixNs = 0
	if ts := f.GetTimestamp(); ts != nil {
		c.srcUnixNs = ts.AsTime().UnixNano()
	}
}

// signals indeksuje sygnaly ramki po nazwie (mapowanie jest po wartosci liczbowej, label z mostka
// sluzy tylko do logow).
func signals(f *canGrpc.Frame) map[string]float64 {
	m := make(map[string]float64, len(f.GetSignals()))
	for _, s := range f.GetSignals() {
		m[s.GetName()] = s.GetValue()
	}
	return m
}

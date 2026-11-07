// Package speed to rdzen predkosci vehicle-state (plan: docs/plan/12-core-speed.md): liczy
// predkosc pojazdu z obrotow obu silnikow, z osobna swiezoscia kazdego z nich.
//
// Rdzen jest czysty (G8): zadnej sieci, dysku, goroutyn ani time.Now(); "teraz" to argument
// nowMono, wiek ramki liczony jest z f.ReceivedMonoNs. Flagi i konstruktor dla powloki sa w
// factory.go.
package speed

import (
	"math"
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	commonGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/common/v1"
	stateGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/state/v1"
	vehicleGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/vehicle/v1"

	"github.com/Eko-Energia/Perla-main/services/vehicle-state/core"
)

// Name to nazwa rdzenia w logach i komunikatach o bledach konfiguracji.
const Name = "speed"

// HeartbeatInterval: gdy nic sie nie zmienia, wyjscie i tak idzie co tyle (regula 5 zadania 12).
// Stala, nie flaga: konsumenci (wyswietlacz, odometr) zakladaja ten rytm.
const HeartbeatInterval = time.Second

// Config to parametry rdzenia (flagi z factory.go, domyslne wartosci w DefaultConfig).
type Config struct {
	LeftFrame, LeftSignal   string        // ramka i sygnal obrotow lewego silnika
	RightFrame, RightSignal string        // ramka i sygnal obrotow prawego silnika
	KmhPerRPM               float64       // km/h na 1 obr/min silnika (geometria kola i przelozenie)
	MotorStaleAfter         time.Duration // silnik jest swiezy, gdy wiek jego ramki <= tyle
	MinPublishInterval      time.Duration // minimalny odstep miedzy kolejnymi wyjsciami (limit czestotliwosci)
}

// DefaultConfig zwraca domyslne wartosci z zadania 12 (te same co w flagach i perla.yaml).
func DefaultConfig() Config {
	return Config{
		LeftFrame:          "EngineLeft_STATIC_TPDO1",
		LeftSignal:         "LeftMotorRPM",
		RightFrame:         "EngineRight_STATIC_TPDO1",
		RightSignal:        "RightMotorRPM",
		KmhPerRPM:          0.02199, // 2*pi*0.35*60/(1000*6), jak w rpi_utilities/speed.py
		MotorStaleAfter:    300 * time.Millisecond,
		MinPublishInterval: 50 * time.Millisecond,
	}
}

// Validate sprawdza konfiguracje; blad konczy start usluge kodem 2 (G10).
func (c Config) Validate() error {
	for _, n := range []struct{ flag, value string }{
		{"-speed-left-frame", c.LeftFrame}, {"-speed-left-signal", c.LeftSignal},
		{"-speed-right-frame", c.RightFrame}, {"-speed-right-signal", c.RightSignal},
	} {
		if n.value == "" {
			return errConfig(n.flag + " must not be empty")
		}
	}
	if !(c.KmhPerRPM > 0) || math.IsInf(c.KmhPerRPM, 0) { // !(>0) lapie tez NaN
		return errConfig("-kmh-per-rpm must be a positive finite number")
	}
	if c.MotorStaleAfter <= 0 {
		return errConfig("-motor-stale-after must be positive")
	}
	if c.MinPublishInterval < 0 {
		return errConfig("-speed-min-publish-interval must not be negative")
	}
	return nil
}

type configError string

func (e configError) Error() string { return string(e) }

func errConfig(msg string) error { return configError(msg) }

// motor pamieta ostatnia ramke jednego silnika.
type motor struct {
	frame, signal string
	known         bool
	rpm           float64 // ze znakiem, jak w ramce
	mono          int64   // received_mono_ns ramki
	unixNs        int64   // Frame.timestamp ramki (czas scienny), 0 gdy brak
	frames, bad   uint64  // liczniki: przyjete ramki, ramki odrzucone (brak sygnalu, NaN/Inf)
}

// fresh: silnik jest swiezy, gdy jego ramka nie jest starsza niz stale. Ramki z migawki
// can-bridge po (ponownym) polaczeniu podlegaja tej samej regule: stare po prostu nie sa swieze.
func (m *motor) fresh(now int64, stale time.Duration) bool {
	return m.known && now-m.mono <= int64(stale)
}

// Core liczy predkosc. Implementuje core.FrameCore i core.TickCore.
type Core struct {
	cfg         Config
	left, right motor

	lastValidKmh float64 // ostatnia predkosc przy valid=true, pokazywana (informacyjnie) przy valid=false

	// co ostatnio opublikowano
	published bool
	pubValid  bool
	pubSource vehicleGrpc.SpeedSource
	pubMono   int64
	// dirty: od ostatniego wyjscia przyszla przyjeta ramka, ktorej limit czestotliwosci nie
	// pozwolil jeszcze opublikowac (domykamy ja na ticku albo nastepnej ramce).
	dirty bool

	nPublished uint64
}

var (
	_ core.FrameCore = (*Core)(nil)
	_ core.TickCore  = (*Core)(nil)
)

// New tworzy rdzen z zwalidowanej konfiguracji.
func New(cfg Config) (*Core, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Core{
		cfg:   cfg,
		left:  motor{frame: cfg.LeftFrame, signal: cfg.LeftSignal},
		right: motor{frame: cfg.RightFrame, signal: cfg.RightSignal},
	}, nil
}

func (c *Core) Name() string { return Name }

// Frames zwraca nazwy ramek obu silnikow (bez powtorzen, gdy oba sygnaly sa w jednej ramce).
func (c *Core) Frames() []string {
	if c.cfg.LeftFrame == c.cfg.RightFrame {
		return []string{c.cfg.LeftFrame}
	}
	return []string{c.cfg.LeftFrame, c.cfg.RightFrame}
}

// Stats zwraca narastajace liczniki rdzenia (nazwy jak w statusie uslugi):
// frames_left, frames_right (przyjete ramki silnikow), published (wyjscia), bad_frames
// (brak sygnalu w ramce albo NaN/Inf, ramka zignorowana).
func (c *Core) Stats() map[string]uint64 {
	return map[string]uint64{
		"frames_left":  c.left.frames,
		"frames_right": c.right.frames,
		"published":    c.nPublished,
		"bad_frames":   c.left.bad + c.right.bad,
	}
}

// OnFrame zapamietuje obroty z ramki silnika i decyduje, czy publikowac.
func (c *Core) OnFrame(f *canGrpc.Frame, nowMono int64) []core.Output {
	mono := f.GetReceivedMonoNs()
	if mono <= 0 {
		mono = nowMono // can-bridge nie podal czasu: ramka przyszla "teraz" (jak w petli)
	}
	var unix int64
	if ts := f.GetTimestamp(); ts != nil {
		unix = ts.GetSeconds()*int64(time.Second) + int64(ts.GetNanos())
	}

	accepted := c.apply(&c.left, f, mono, unix)
	accepted = c.apply(&c.right, f, mono, unix) || accepted
	if !accepted {
		return nil
	}
	c.dirty = true
	return c.maybePublish(nowMono)
}

// apply wczytuje sygnal motora z ramki, jesli to ramka tego silnika. true = wartosc przyjeta.
func (c *Core) apply(m *motor, f *canGrpc.Frame, mono, unix int64) bool {
	if f.GetName() != m.frame {
		return false
	}
	var (
		value float64
		found bool
	)
	for _, s := range f.GetSignals() {
		if s.GetName() == m.signal {
			value, found = s.GetValue(), true
			break
		}
	}
	if !found || math.IsNaN(value) || math.IsInf(value, 0) {
		m.bad++
		return false
	}
	if m.known && mono < m.mono {
		// starsza ramka niz trzymana (np. migawka can-bridge po ponownym polaczeniu): nie cofamy
		// stanu, ale nie jest to blad ramki
		return false
	}
	m.known, m.rpm, m.mono, m.unixNs = true, value, mono, unix
	m.frames++
	return true
}

// OnTick sprawdza starzenie sie silnikow (publikuje valid=false, gdy oba zestarzaly sie bez
// nowej ramki), domyka ramke wstrzymana limitem czestotliwosci i wysyla heartbeat.
func (c *Core) OnTick(nowMono int64) []core.Output {
	if !c.left.known && !c.right.known {
		return nil // jeszcze zadnej ramki silnika: nic do powiedzenia
	}
	return c.maybePublish(nowMono)
}

// snapshot to wynik obliczen dla chwili now.
type snapshot struct {
	kmh                float64
	valid              bool
	source             vehicleGrpc.SpeedSource
	srcMono, srcUnixNs int64
}

// compute liczy predkosc dla chwili now i zapamietuje ostatnia wazna wartosc.
func (c *Core) compute(now int64) snapshot {
	lf := c.left.fresh(now, c.cfg.MotorStaleAfter)
	rf := c.right.fresh(now, c.cfg.MotorStaleAfter)
	s := snapshot{valid: lf || rf}
	// Obroty maja znak (charakterystyka ramek i przeciwne kierunki silnikow), liczymy z
	// wartosci bezwzglednych (rpi_utilities/speed.py).
	switch {
	case lf && rf:
		s.kmh = (math.Abs(c.left.rpm) + math.Abs(c.right.rpm)) / 2 * c.cfg.KmhPerRPM
		s.source = vehicleGrpc.SpeedSource_SPEED_SOURCE_BOTH
	case lf:
		s.kmh = math.Abs(c.left.rpm) * c.cfg.KmhPerRPM
		s.source = vehicleGrpc.SpeedSource_SPEED_SOURCE_LEFT_ONLY
	case rf:
		s.kmh = math.Abs(c.right.rpm) * c.cfg.KmhPerRPM
		s.source = vehicleGrpc.SpeedSource_SPEED_SOURCE_RIGHT_ONLY
	default:
		s.kmh = c.lastValidKmh // tylko informacyjnie
		s.source = vehicleGrpc.SpeedSource_SPEED_SOURCE_NONE
	}
	if s.valid {
		c.lastValidKmh = s.kmh
	}
	// header.source_*: najnowsza uzyta ramka silnika; bez swiezych silnikow najnowsza znana.
	picked := false
	for _, p := range []struct {
		m    *motor
		used bool
	}{{&c.left, lf}, {&c.right, rf}} {
		if !p.m.known || (s.valid && !p.used) {
			continue
		}
		if !picked || p.m.mono > s.srcMono {
			s.srcMono, s.srcUnixNs, picked = p.m.mono, p.m.unixNs, true
		}
	}
	return s
}

// maybePublish stosuje reguly publikacji (regula 5 i 6 zadania 12):
//   - pierwsze wyjscie, zmiana valid albo zrodla (BOTH/LEFT_ONLY/...): od razu,
//   - przyjeta ramka: nie czesciej niz co MinPublishInterval (ramka wstrzymana limitem jest
//     domykana na ticku albo nastepnej ramce, wiec ostatnia wartosc serii nie ginie),
//   - cisza: heartbeat co HeartbeatInterval.
func (c *Core) maybePublish(now int64) []core.Output {
	s := c.compute(now)
	elapsed := now - c.pubMono
	due := !c.published || s.valid != c.pubValid || s.source != c.pubSource ||
		(c.dirty && elapsed >= int64(c.cfg.MinPublishInterval)) ||
		elapsed >= int64(HeartbeatInterval)
	if !due {
		return nil
	}
	return []core.Output{c.publish(s, now)}
}

func (c *Core) publish(s snapshot, now int64) core.Output {
	c.published, c.pubValid, c.pubSource, c.pubMono, c.dirty = true, s.valid, s.source, now, false
	c.nPublished++
	msg := &vehicleGrpc.Speed{
		Header:   &commonGrpc.Header{SourceUnixNs: s.srcUnixNs, SourceMonoNs: s.srcMono},
		SpeedKmh: s.kmh,
		Valid:    s.valid,
		Source:   s.source,
	}
	if c.left.known {
		v := c.left.rpm
		msg.LeftRpm = &v
	}
	if c.right.known {
		v := c.right.rpm
		msg.RightRpm = &v
	}
	return &stateGrpc.StateUpdate{Value: &stateGrpc.StateUpdate_Speed{Speed: msg}}
}

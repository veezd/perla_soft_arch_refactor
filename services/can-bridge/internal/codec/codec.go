// Package codec tlumaczy ramki CAN na wiadomosci gRPC i z powrotem na podstawie DBC.
package codec

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"go.einride.tech/can"
	"go.einride.tech/can/pkg/descriptor"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var ErrUnknownFrame = errors.New("unknown frame id")

type message struct {
	desc    *descriptor.Message
	signals map[string]*descriptor.Signal
}

// Codec jest tylko do odczytu po utworzeniu, wiec mozna go uzywac z wielu goroutine.
type Codec struct {
	messages map[uint32]*message
}

func New(db *descriptor.Database) *Codec {
	c := &Codec{messages: make(map[uint32]*message, len(db.Messages))}
	for _, desc := range db.Messages {
		m := &message{desc: desc, signals: make(map[string]*descriptor.Signal, len(desc.Signals))}
		for _, sig := range desc.Signals {
			m.signals[sig.Name] = sig
		}
		c.messages[desc.ID] = m
	}
	return c
}

// Len zwraca liczbe wiadomosci w DBC.
func (c *Codec) Len() int {
	return len(c.messages)
}

// IDs zwraca rosnaco posortowane ID wszystkich wiadomosci w DBC.
func (c *Codec) IDs() []uint32 {
	return slices.Sorted(maps.Keys(c.messages))
}

// Known mowi czy ramka o danym ID jest zdefiniowana w DBC.
func (c *Codec) Known(id uint32) bool {
	_, ok := c.messages[id]
	return ok
}

// Decode tlumaczy ramke z magistrali. receivedAt to czas scienny odbioru (Frame.timestamp),
// receivedMonoNs to CLOCK_MONOTONIC w tym samym momencie (Frame.received_mono_ns).
func (c *Codec) Decode(f can.Frame, receivedAt time.Time, receivedMonoNs int64) (*canGrpc.Frame, error) {
	m, ok := c.messages[f.ID]
	if !ok {
		return nil, fmt.Errorf("%w: 0x%X", ErrUnknownFrame, f.ID)
	}
	if f.IsExtended != m.desc.IsExtended || f.Length != m.desc.Length {
		return nil, fmt.Errorf("frame 0x%X (%s): got extended=%t length=%d, DBC expects extended=%t length=%d",
			f.ID, m.desc.Name, f.IsExtended, f.Length, m.desc.IsExtended, m.desc.Length)
	}

	// Jedna alokacja na wszystkie sygnaly ramki zamiast osobnej na kazdy (goraca sciezka,
	// do ~4000 ramek/s). Pola ustawiane w miejscu, wartosci Signal nigdy nie sa kopiowane.
	backing := make([]canGrpc.Signal, len(m.desc.Signals))
	signals := make([]*canGrpc.Signal, len(m.desc.Signals))
	for i, sig := range m.desc.Signals {
		s := &backing[i]
		s.Name = sig.Name
		s.Value = sig.UnmarshalPhysical(f.Data)
		s.Unit = sig.Unit
		if label, ok := sig.UnmarshalValueDescription(f.Data); ok {
			s.Label = label
		}
		signals[i] = s
	}

	return &canGrpc.Frame{
		Id:             f.ID,
		Name:           m.desc.Name,
		Signals:        signals,
		RawData:        append([]byte(nil), f.Data[:f.Length]...),
		Timestamp:      timestamppb.New(receivedAt),
		ReceivedMonoNs: receivedMonoNs,
	}, nil
}

// Encode buduje ramke z wartosci fizycznych sygnalow. Sygnaly pominiete przez klienta
// dostaja wartosc domyslna z DBC. Wartosci poza zakresem sa odrzucane (nie przycinane),
// zeby klient nie wyslal po cichu czegos innego niz chcial.
func (c *Codec) Encode(f *canGrpc.Frame) (can.Frame, error) {
	if f == nil {
		return can.Frame{}, errors.New("frame is required")
	}
	m, ok := c.messages[f.GetId()]
	if !ok {
		return can.Frame{}, fmt.Errorf("%w: 0x%X", ErrUnknownFrame, f.GetId())
	}
	if f.GetName() != "" && f.GetName() != m.desc.Name {
		return can.Frame{}, fmt.Errorf("frame 0x%X is %q in DBC, not %q", f.GetId(), m.desc.Name, f.GetName())
	}

	var data can.Data
	for _, sig := range m.desc.Signals {
		marshalRaw(sig, &data, float64(sig.DefaultValue))
	}

	seen := make(map[string]bool, len(f.GetSignals()))
	for _, s := range f.GetSignals() {
		sig, ok := m.signals[s.GetName()]
		if !ok {
			return can.Frame{}, fmt.Errorf("frame %s has no signal %q", m.desc.Name, s.GetName())
		}
		if seen[sig.Name] {
			return can.Frame{}, fmt.Errorf("signal %s.%s given more than once", m.desc.Name, sig.Name)
		}
		seen[sig.Name] = true

		raw, err := physicalToRaw(sig, s.GetValue())
		if err != nil {
			return can.Frame{}, fmt.Errorf("signal %s.%s: %w", m.desc.Name, sig.Name, err)
		}
		marshalRaw(sig, &data, raw)
	}

	return can.Frame{
		ID:         m.desc.ID,
		Length:     m.desc.Length,
		IsExtended: m.desc.IsExtended,
		Data:       data,
	}, nil
}

func physicalToRaw(sig *descriptor.Signal, value float64) (float64, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("value %v is not a finite number", value)
	}
	// zakres [0|0] w DBC oznacza brak ograniczenia
	if (sig.Min != 0 || sig.Max != 0) && (value < sig.Min || value > sig.Max) {
		return 0, fmt.Errorf("value %v outside DBC range [%v, %v]", value, sig.Min, sig.Max)
	}

	raw := math.Round((value - sig.Offset) / sig.Scale)
	lo, hi := 0.0, math.Ldexp(1, int(sig.Length)) // hi jest wylaczne
	if sig.IsSigned {
		lo, hi = -math.Ldexp(1, int(sig.Length)-1), math.Ldexp(1, int(sig.Length)-1)
	}
	if raw < lo || raw >= hi {
		return 0, fmt.Errorf("value %v does not fit in %d-bit raw field", value, sig.Length)
	}
	return raw, nil
}

// marshalRaw jest lustrem descriptor.Signal.UnmarshalPhysical po stronie zapisu.
func marshalRaw(sig *descriptor.Signal, data *can.Data, raw float64) {
	switch {
	case sig.Length == 1:
		sig.MarshalBool(data, raw != 0)
	case sig.IsSigned:
		sig.MarshalSigned(data, int64(raw))
	default:
		sig.MarshalUnsigned(data, uint64(raw))
	}
}

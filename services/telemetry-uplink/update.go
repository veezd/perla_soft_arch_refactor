package main

import (
	"log/slog"
	"math"
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
)

// Format wiadomosci "update" ze starego API WebSocket, ktore czyta telemetria w pitstopie.
// Nie zmieniac nazw ani ksztaltu pol bez zmiany po stronie pitstopu.
//
//	{"type":"update","message_name":"BMS_Status",
//	 "entry":{"signals":[{"name":"Battery_Voltage","value":48.5,"unit":"V"}],
//	          "timestamp":"2026-01-12T14:23:45.123456789+01:00"}}
type update struct {
	Type        string `json:"type"`
	MessageName string `json:"message_name"`
	Entry       entry  `json:"entry"`
}

type entry struct {
	Signals   []jsonSignal `json:"signals"`
	Timestamp string       `json:"timestamp"`
}

type jsonSignal struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

// RFC 3339 z zawsze pelnymi nanosekundami, jak w starym API.
const timestampLayout = "2006-01-02T15:04:05.000000000Z07:00"

// toUpdate zamienia zdekodowana ramke z can-bridge na wiadomosc "update".
// Timestamp to czas odebrania przez can-bridge w strefie loc, a gdy ramka go nie ma, fallback.
// Signal.label nie istnieje w starym formacie i jest pomijany.
func toUpdate(f *canGrpc.Frame, fallback time.Time, loc *time.Location) update {
	ts := fallback
	if f.GetTimestamp() != nil {
		ts = f.GetTimestamp().AsTime()
	}

	// pusta lista, nie null, gdy ramka nie ma sygnalow
	signals := make([]jsonSignal, 0, len(f.GetSignals()))
	for _, s := range f.GetSignals() {
		v := s.GetValue()
		// JSON nie ma NaN/Inf, jedna taka wartosc zepsulaby cala paczke
		if math.IsNaN(v) || math.IsInf(v, 0) {
			slog.Debug("skipping non-finite signal value", "frame", f.GetName(), "signal", s.GetName(), "value", v)
			continue
		}
		signals = append(signals, jsonSignal{Name: s.GetName(), Value: v, Unit: s.GetUnit()})
	}

	return update{
		Type:        "update",
		MessageName: f.GetName(),
		Entry: entry{
			Signals:   signals,
			Timestamp: ts.In(loc).Format(timestampLayout),
		},
	}
}

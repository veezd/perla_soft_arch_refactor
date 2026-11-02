package main

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestBatchMatchesOldWebSocketFormat(t *testing.T) {
	loc := time.FixedZone("CET", 3600)
	ts := time.Date(2026, 1, 12, 13, 23, 45, 123456789, time.UTC)
	frames := []*canGrpc.Frame{
		{
			Id:   0x100,
			Name: "BMS_Status",
			Signals: []*canGrpc.Signal{
				{Name: "Battery_Voltage", Value: 48.5, Unit: "V", Label: "ignored"},
				{Name: "Battery_Current", Value: 12.3, Unit: "A"},
			},
			RawData:   []byte{1, 2},
			Timestamp: timestamppb.New(ts),
		},
		{
			Id:        0x200,
			Name:      "Motor_Speed",
			Signals:   []*canGrpc.Signal{{Name: "RPM", Value: 3500}},
			Timestamp: timestamppb.New(ts.Add(time.Second)),
		},
	}

	var batch []update
	for _, f := range frames {
		batch = append(batch, toUpdate(f, time.Time{}, loc))
	}
	got, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}

	want := `[` +
		`{"type":"update","message_name":"BMS_Status","entry":{"signals":[` +
		`{"name":"Battery_Voltage","value":48.5,"unit":"V"},` +
		`{"name":"Battery_Current","value":12.3,"unit":"A"}],` +
		`"timestamp":"2026-01-12T14:23:45.123456789+01:00"}},` +
		`{"type":"update","message_name":"Motor_Speed","entry":{"signals":[` +
		`{"name":"RPM","value":3500,"unit":""}],` +
		`"timestamp":"2026-01-12T14:23:46.123456789+01:00"}}` +
		`]`
	if string(got) != want {
		t.Errorf("batch JSON\n got: %s\nwant: %s", got, want)
	}
}

func TestTimestampAlwaysHasNanoseconds(t *testing.T) {
	ts := time.Date(2026, 1, 12, 13, 23, 45, 0, time.UTC)
	u := toUpdate(&canGrpc.Frame{Name: "X", Timestamp: timestamppb.New(ts)}, time.Time{}, time.UTC)
	if want := "2026-01-12T13:23:45.000000000Z"; u.Entry.Timestamp != want {
		t.Errorf("timestamp = %q, want %q", u.Entry.Timestamp, want)
	}
}

func TestMissingTimestampUsesFallback(t *testing.T) {
	fallback := time.Date(2026, 3, 1, 10, 0, 0, 5, time.UTC)
	u := toUpdate(&canGrpc.Frame{Name: "X"}, fallback, time.UTC)
	if want := "2026-03-01T10:00:00.000000005Z"; u.Entry.Timestamp != want {
		t.Errorf("timestamp = %q, want %q", u.Entry.Timestamp, want)
	}
}

func TestNoSignalsEncodeAsEmptyList(t *testing.T) {
	got, err := json.Marshal(toUpdate(&canGrpc.Frame{Name: "X"}, time.Unix(0, 0), time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"update","message_name":"X","entry":{"signals":[],"timestamp":"1970-01-01T00:00:00.000000000Z"}}`
	if string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestNonFiniteValuesAreSkipped(t *testing.T) {
	f := &canGrpc.Frame{Name: "X", Signals: []*canGrpc.Signal{
		{Name: "nan", Value: math.NaN()},
		{Name: "inf", Value: math.Inf(1)},
		{Name: "ok", Value: 1},
	}}
	u := toUpdate(f, time.Unix(0, 0), time.UTC)
	if len(u.Entry.Signals) != 1 || u.Entry.Signals[0].Name != "ok" {
		t.Fatalf("signals = %+v, want only \"ok\"", u.Entry.Signals)
	}
	if _, err := json.Marshal([]update{u}); err != nil {
		t.Fatalf("batch must stay encodable: %v", err)
	}
}

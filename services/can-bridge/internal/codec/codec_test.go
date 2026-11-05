package codec

import (
	"errors"
	"slices"
	"testing"
	"time"

	dbcGen "github.com/Eko-Energia/Perla-main/services/can-bridge/internal/can-dbc-gen"
	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"

	"go.einride.tech/can"
	"go.einride.tech/can/pkg/descriptor"
)

func newCodec() *Codec {
	return New(dbcGen.Messages().Database())
}

// Encode musi dawac te same bajty co setery wygenerowane przez cantool.
func TestEncodeMatchesGenerated(t *testing.T) {
	tests := []struct {
		name    string
		want    can.Frame
		signals []*canGrpc.Signal
	}{
		{
			name:    "SafeState_AccVal",
			want:    dbcGen.NewSafeState_AccVal().SetAccVal_TrueVal(7.25).Frame(),
			signals: []*canGrpc.Signal{{Name: "AccVal_TrueVal", Value: 7.25}},
		},
		{
			name: "Dashboard_Control",
			want: dbcGen.NewDashboard_Control().
				SetAbsolute_Encoder(540).
				SetPRND(dbcGen.Dashboard_Control_PRND_D).
				SetMode(dbcGen.Dashboard_Control_Mode_Special).
				Frame(),
			signals: []*canGrpc.Signal{
				{Name: "Absolute_Encoder", Value: 540},
				{Name: "PRND", Value: 3},
				{Name: "Mode", Value: 1},
			},
		},
	}
	c := newCodec()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := c.Encode(&canGrpc.Frame{Id: tt.want.ID, Name: tt.name, Signals: tt.signals})
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("Encode() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEncodeExtendedFrame(t *testing.T) {
	desc := dbcGen.Messages().Charger1_STATIC_OUT
	got, err := newCodec().Encode(&canGrpc.Frame{Id: desc.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsExtended || got.ID != desc.ID || got.Length != desc.Length {
		t.Fatalf("Encode() = %v, want extended frame 0x%X", got, desc.ID)
	}
}

func TestDecodeRoundTrip(t *testing.T) {
	c := newCodec()
	f, err := c.Encode(&canGrpc.Frame{
		Id:      dbcGen.Messages().Dashboard_Control.ID,
		Signals: []*canGrpc.Signal{{Name: "PRND", Value: 1}, {Name: "Absolute_Encoder", Value: 540}},
	})
	if err != nil {
		t.Fatal(err)
	}

	at := time.Unix(1700000000, 0)
	decoded, err := c.Decode(f, at)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.GetName() != "Dashboard_Control" || !decoded.GetTimestamp().AsTime().Equal(at) {
		t.Fatalf("unexpected frame header: %v", decoded)
	}
	if len(decoded.GetRawData()) != int(f.Length) {
		t.Fatalf("raw data length = %d, want %d", len(decoded.GetRawData()), f.Length)
	}

	byName := map[string]*canGrpc.Signal{}
	for _, s := range decoded.GetSignals() {
		byName[s.GetName()] = s
	}
	if s := byName["PRND"]; s.GetValue() != 1 || s.GetLabel() != "R" {
		t.Errorf("PRND = %v, want value 1 label R", s)
	}
	if s := byName["Absolute_Encoder"]; s.GetValue() != 540 || s.GetUnit() != "deg" {
		t.Errorf("Absolute_Encoder = %v, want 540 deg", s)
	}
}

func TestEncodeRejects(t *testing.T) {
	id := dbcGen.Messages().Dashboard_Control.ID
	tests := map[string]*canGrpc.Frame{
		"nil frame":      nil,
		"unknown id":     {Id: 0x7FF},
		"name mismatch":  {Id: id, Name: "Pedals_NODE"},
		"unknown signal": {Id: id, Signals: []*canGrpc.Signal{{Name: "Nope"}}},
		"duplicate":      {Id: id, Signals: []*canGrpc.Signal{{Name: "PRND", Value: 1}, {Name: "PRND", Value: 2}}},
		"above range":    {Id: id, Signals: []*canGrpc.Signal{{Name: "PRND", Value: 4}}},
		"below range":    {Id: id, Signals: []*canGrpc.Signal{{Name: "Absolute_Encoder", Value: -541}}},
	}
	c := newCodec()
	for name, frame := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := c.Encode(frame); err == nil {
				t.Fatal("Encode() succeeded, want error")
			}
		})
	}
}

func TestIDsSorted(t *testing.T) {
	db := &descriptor.Database{Messages: []*descriptor.Message{
		{ID: 0x30, Name: "C", Length: 8},
		{ID: 0x10, Name: "A", Length: 8},
		{ID: 0x20, Name: "B", Length: 8},
	}}
	c := New(db)
	got := c.IDs()
	if want := []uint32{0x10, 0x20, 0x30}; !slices.Equal(got, want) {
		t.Fatalf("IDs() = %v, want %v", got, want)
	}
	if len(got) != c.Len() {
		t.Fatalf("len(IDs()) = %d, want Len() = %d", len(got), c.Len())
	}
}

func TestDecodeUnknown(t *testing.T) {
	f, _ := newCodec().Encode(&canGrpc.Frame{Id: dbcGen.Messages().Dashboard_Control.ID})
	f.ID = 0x7FF
	if _, err := newCodec().Decode(f, time.Now()); !errors.Is(err, ErrUnknownFrame) {
		t.Fatalf("Decode() err = %v, want ErrUnknownFrame", err)
	}
}

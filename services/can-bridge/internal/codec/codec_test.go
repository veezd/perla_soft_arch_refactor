package codec

import (
	"errors"
	"slices"
	"testing"
	"time"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	dbcGen "github.com/Eko-Energia/Perla-main/services/internal/candb/gen"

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
	decoded, err := c.Decode(f, at, 0)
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
	if _, err := newCodec().Decode(f, time.Now(), 0); !errors.Is(err, ErrUnknownFrame) {
		t.Fatalf("Decode() err = %v, want ErrUnknownFrame", err)
	}
}

func dashboardControlFrame(t testing.TB) can.Frame {
	t.Helper()
	f, err := newCodec().Encode(&canGrpc.Frame{
		Id:      dbcGen.Messages().Dashboard_Control.ID,
		Signals: []*canGrpc.Signal{{Name: "PRND", Value: 1}, {Name: "Absolute_Encoder", Value: 540}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// Dekodowanie jest na goracej sciezce: Frame, slice wskaznikow, jedna tablica sygnalow,
// RawData i Timestamp, niezaleznie od liczby sygnalow.
func TestDecodeAllocations(t *testing.T) {
	c := newCodec()
	f := dashboardControlFrame(t)
	if n := len(dbcGen.Messages().Dashboard_Control.Signals); n < 3 {
		t.Fatalf("test assumes Dashboard_Control has at least 3 signals, DBC has %d", n)
	}
	at := time.Unix(1700000000, 0)
	allocs := testing.AllocsPerRun(200, func() {
		if _, err := c.Decode(f, at, 1); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 5 {
		t.Fatalf("Decode allocations = %v, want <= 5", allocs)
	}
}

func BenchmarkDecode(b *testing.B) {
	c := newCodec()
	f := dashboardControlFrame(b)
	at := time.Unix(1700000000, 0)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := c.Decode(f, at, 1); err != nil {
			b.Fatal(err)
		}
	}
}

// received_mono_ns jest przepisywany bez zmian, a timestamp zostaje czasem sciennym.
func TestDecodeMonotonicTime(t *testing.T) {
	c := newCodec()
	f, err := c.Encode(&canGrpc.Frame{Id: dbcGen.Messages().Dashboard_Control.ID})
	if err != nil {
		t.Fatal(err)
	}

	wall := time.Unix(1700000000, 42)
	decoded, err := c.Decode(f, wall, 123456789)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.GetReceivedMonoNs() != 123456789 {
		t.Errorf("received_mono_ns = %d, want 123456789", decoded.GetReceivedMonoNs())
	}
	if !decoded.GetTimestamp().AsTime().Equal(wall) {
		t.Errorf("timestamp = %v, want %v", decoded.GetTimestamp().AsTime(), wall)
	}
}

// Wiadomosci bez sygnalow w DBC (wszystkie *_NODE) maja trafiac do klientow z pustym
// signals i danymi w raw_data.
func TestDecodeMessageWithoutSignals(t *testing.T) {
	desc := dbcGen.Messages().MPPT_NODE
	if len(desc.Signals) != 0 {
		t.Fatalf("test assumes %s has no signals, DBC has %d", desc.Name, len(desc.Signals))
	}
	f := can.Frame{ID: desc.ID, Length: desc.Length, IsExtended: desc.IsExtended, Data: can.Data{1, 2, 3, 4, 5, 6, 7, 8}}

	decoded, err := newCodec().Decode(f, time.Unix(1700000000, 0), 1)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.GetName() != desc.Name || decoded.GetId() != desc.ID {
		t.Errorf("header = %d %q, want %d %q", decoded.GetId(), decoded.GetName(), desc.ID, desc.Name)
	}
	if len(decoded.GetSignals()) != 0 {
		t.Errorf("signals = %v, want none", decoded.GetSignals())
	}
	if want := []byte{1, 2, 3, 4, 5, 6, 7, 8}; !slices.Equal(decoded.GetRawData(), want) {
		t.Errorf("raw_data = %v, want %v", decoded.GetRawData(), want)
	}
}

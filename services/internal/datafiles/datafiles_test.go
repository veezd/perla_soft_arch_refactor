package datafiles

import (
	"testing"
	"time"
)

func TestFormatParseTimeRoundTripsAtMicrosecondPrecisionInUTC(t *testing.T) {
	warsaw := time.FixedZone("CET", 3600)
	tests := []struct {
		name     string
		in       time.Time
		wantText string
	}{
		{"ns are cut to us", time.Date(2026, 11, 2, 8, 15, 0, 123456789, time.UTC), "2026-11-02T08:15:00.123456Z"},
		{"non-UTC zone is converted", time.Date(2026, 11, 2, 9, 15, 0, 123456789, warsaw), "2026-11-02T08:15:00.123456Z"},
		{"always 6 fractional digits", time.Date(2026, 11, 2, 8, 15, 0, 0, time.UTC), "2026-11-02T08:15:00.000000Z"},
		{"trailing zeros are kept", time.Date(2026, 11, 2, 8, 15, 0, 120000000, time.UTC), "2026-11-02T08:15:00.120000Z"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			text := FormatTime(tc.in)
			if text != tc.wantText {
				t.Fatalf("FormatTime = %q, want %q", text, tc.wantText)
			}
			got, err := ParseTime(text)
			if err != nil {
				t.Fatal(err)
			}
			if want := tc.in.UTC().Truncate(time.Microsecond); !got.Equal(want) {
				t.Fatalf("ParseTime(%q) = %v, want %v", text, got, want)
			}
			if got.Location() != time.UTC {
				t.Fatalf("ParseTime location = %v, want UTC", got.Location())
			}
		})
	}
}

func TestFormatParseIDRoundTrip(t *testing.T) {
	if got := FormatID(0x18FF50E5); got != "0x18FF50E5" {
		t.Fatalf("FormatID = %q, want 0x18FF50E5", got)
	}
	for _, id := range []uint32{0, 0x41, 0x18FF50E5, 0x1FFFFFFF, 0xFFFFFFFF} {
		got, err := ParseID(FormatID(id))
		if err != nil {
			t.Fatalf("ParseID(FormatID(%#x)): %v", id, err)
		}
		if got != id {
			t.Fatalf("round trip of %#x = %#x", id, got)
		}
	}
	got, err := ParseID("0x18FF50E5")
	if err != nil || got != 0x18FF50E5 {
		t.Fatalf("ParseID(0x18FF50E5) = %#x, %v", got, err)
	}
}

func TestParseIDRejectsGarbage(t *testing.T) {
	for _, s := range []string{"zz", "", "0x", "0x1FFFFFFFF", "-1"} {
		if id, err := ParseID(s); err == nil {
			t.Errorf("ParseID(%q) = %#x, want an error", s, id)
		}
	}
}

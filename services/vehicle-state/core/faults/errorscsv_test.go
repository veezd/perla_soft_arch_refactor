package faults

import (
	"strings"
	"testing"
)

func TestParseErrorsCSV(t *testing.T) {
	const doc = "\ufeff" + "frame_name,code,name\n" +
		"MPPT_NODE,0x1234,Overvoltage\n" +
		"MPPT_NODE,4660,Same code in decimal\n" + // pozniejszy wiersz nadpisuje
		"EngineLeft_STATIC,7,\"Overcurrent, left\"\n" +
		" BMSMaster_NODE , 0X10 , Cell fault \n" +
		"MPPT_NODE,010,Decimal ten (no octal)\n"
	names, skipped, err := ParseErrorsCSV(strings.NewReader(doc))
	if err != nil || skipped != 0 {
		t.Fatalf("ParseErrorsCSV: skipped %d, err %v", skipped, err)
	}
	for _, tc := range []struct {
		frame string
		code  uint32
		want  string
	}{
		{"MPPT_NODE", 0x1234, "Same code in decimal"},
		{"EngineLeft_STATIC", 7, "Overcurrent, left"},
		{"BMSMaster_NODE", 0x10, "Cell fault"},
		{"MPPT_NODE", 10, "Decimal ten (no octal)"},
	} {
		if got, ok := names[nameKey{tc.frame, tc.code}]; !ok || got != tc.want {
			t.Errorf("(%s, %#x) = %q, %v, want %q", tc.frame, tc.code, got, ok, tc.want)
		}
	}
	if len(names) != 4 {
		t.Errorf("table has %d entries, want 4", len(names))
	}
}

func TestParseErrorsCSVSkipsBadRows(t *testing.T) {
	const doc = "frame_name,code,name\n" +
		"MPPT_NODE,1,Good\n" +
		"MPPT_NODE,notanumber,Bad code\n" +
		"MPPT_NODE,-1,Negative\n" +
		"MPPT_NODE,5\n" + // za malo kolumn
		",6,No frame\n" +
		"MPPT_NODE,7,\n" + // pusta nazwa
		"\n"
	names, skipped, err := ParseErrorsCSV(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("err = %v, want rows skipped without an error", err)
	}
	if skipped != 5 || len(names) != 1 {
		t.Errorf("skipped %d entries %d, want 5 and 1", skipped, len(names))
	}
}

func TestParseErrorsCSVHeader(t *testing.T) {
	if names, skipped, err := ParseErrorsCSV(strings.NewReader("")); err != nil || len(names) != 0 || skipped != 0 {
		t.Errorf("empty file = %v, %d, %v, want an empty table", names, skipped, err)
	}
	if _, _, err := ParseErrorsCSV(strings.NewReader("frame,code,description\nMPPT_NODE,1,x\n")); err == nil {
		t.Error("wrong header accepted")
	}
	if _, _, err := ParseErrorsCSV(strings.NewReader("MPPT_NODE,1,x\n")); err == nil {
		t.Error("file without a header accepted (first row would be lost silently)")
	}
	if _, _, err := ParseErrorsCSV(strings.NewReader("Frame_Name, Code ,NAME\nMPPT_NODE,1,x\n")); err != nil {
		t.Errorf("header is case/space tolerant, got %v", err)
	}
}

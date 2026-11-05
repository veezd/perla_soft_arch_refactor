package candb

import (
	"reflect"
	"slices"
	"testing"
)

// Testy dzialaja na prawdziwym DBC (can-db/CAN_DB.dbc) przez wygenerowany pakiet gen/.
// Bez `scripts/generate.sh` pakiet gen/ nie istnieje i ten pakiet sie nie kompiluje.

func TestIDByName(t *testing.T) {
	tests := []struct {
		name    string
		frame   string
		wantID  uint32
		checkID bool
		wantOK  bool
	}{
		{"1 BMS JK pack has id 140", "BMSMaster_JK_Pack", 140, true, true},
		{"2 engine TPDO1 is known", "EngineLeft_STATIC_TPDO1", 0, false, true},
		{"3 unknown frame", "NoSuchFrame", 0, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, ok := IDByName(tc.frame)
			if ok != tc.wantOK {
				t.Fatalf("IDByName(%q) ok = %v, want %v", tc.frame, ok, tc.wantOK)
			}
			if tc.checkID && id != tc.wantID {
				t.Fatalf("IDByName(%q) id = %d, want %d", tc.frame, id, tc.wantID)
			}
		})
	}
}

func TestMessageByName(t *testing.T) {
	m, ok := MessageByName("BMSMaster_JK_Pack")
	if !ok || m.ID != 140 || m.Name != "BMSMaster_JK_Pack" {
		t.Fatalf("MessageByName = (%+v, %v), want id 140", m, ok)
	}
	if m, ok := MessageByName("NoSuchFrame"); ok || m != nil {
		t.Fatalf("MessageByName(unknown) = (%v, %v), want (nil, false)", m, ok)
	}
}

func TestDatabaseIsShared(t *testing.T) {
	db := Database()
	if db == nil || len(db.Messages) == 0 {
		t.Fatal("Database() is empty")
	}
	if m, ok := db.Message(140); !ok || m.Name != "BMSMaster_JK_Pack" {
		t.Fatalf("Database().Message(140) = (%v, %v)", m, ok)
	}
}

func TestHasSignal(t *testing.T) {
	tests := []struct {
		name            string
		message, signal string
		want            bool
	}{
		{"4 motor rpm exists", "EngineLeft_STATIC_TPDO1", "LeftMotorRPM", true},
		{"unknown signal", "EngineLeft_STATIC_TPDO1", "NoSuchSignal", false},
		{"unknown message", "NoSuchFrame", "LeftMotorRPM", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := HasSignal(tc.message, tc.signal); got != tc.want {
				t.Fatalf("HasSignal(%q, %q) = %v, want %v", tc.message, tc.signal, got, tc.want)
			}
		})
	}
}

func TestIDsWithSuffix(t *testing.T) {
	ids := IDsWithSuffix("_NODE", "_EMCY")
	if len(ids) != 23 {
		t.Fatalf("len = %d, want 23: %v", len(ids), ids)
	}
	for _, want := range []uint32{1120, 166} { // MPPT_NODE, EngineLeft_STATIC_EMCY
		if !slices.Contains(ids, want) {
			t.Errorf("missing id %d in %v", want, ids)
		}
	}
	if !slices.IsSorted(ids) {
		t.Errorf("ids not sorted: %v", ids)
	}
	if len(slices.Compact(slices.Clone(ids))) != len(ids) {
		t.Errorf("duplicate ids: %v", ids)
	}
}

func TestIDsWithSuffixNoMatch(t *testing.T) {
	if ids := IDsWithSuffix("_NO_SUCH_SUFFIX"); len(ids) != 0 {
		t.Fatalf("got %v, want none", ids)
	}
	if ids := IDsWithSuffix(); len(ids) != 0 {
		t.Fatalf("no suffixes: got %v, want none", ids)
	}
}

func TestValueTable(t *testing.T) {
	want := map[int64]string{0: "P", 1: "R", 2: "N", 3: "D"}
	if got := ValueTable("Dashboard_Control", "PRND"); !reflect.DeepEqual(got, want) {
		t.Fatalf("6 ValueTable(Dashboard_Control, PRND) = %v, want %v", got, want)
	}
}

func TestValueTableNil(t *testing.T) {
	for _, tc := range [][2]string{
		{"EngineLeft_STATIC_TPDO1", "LeftMotorRPM"}, // sygnal bez VAL_
		{"EngineLeft_STATIC_TPDO1", "NoSuchSignal"},
		{"NoSuchFrame", "PRND"},
	} {
		if got := ValueTable(tc[0], tc[1]); got != nil {
			t.Errorf("ValueTable(%q, %q) = %v, want nil", tc[0], tc[1], got)
		}
	}
}

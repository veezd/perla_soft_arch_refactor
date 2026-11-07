package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"
)

func writeCSV(t *testing.T, root string, kind datafiles.Kind, name string, rows ...string) {
	t.Helper()
	dir := kind.Dir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := ""
	for i, h := range kind.Header {
		if i > 0 {
			content += ","
		}
		content += h
	}
	content += "\n"
	for _, r := range rows {
		content += r + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunReturnsWhatItArchived(t *testing.T) {
	logs, archiveDir := t.TempDir(), t.TempDir()
	writeCSV(t, logs, datafiles.Raw, "raw_20261102-0800.csv",
		"2026-11-02T08:15:00.123456Z,0x41,2A00", "2026-11-02T08:15:01.123456Z,0x41,2B00")
	writeCSV(t, logs, datafiles.Signals, "signals_20261102-0800.csv",
		"2026-11-02T08:15:00.123456Z,0x41,F,A,1,V,",
		"2026-11-02T08:15:00.123456Z,0x41,F,B,2,V,",
		"2026-11-02T08:15:01.123456Z,0x41,F,A,3,V,")

	res, err := run(logs, archiveDir, retention{})
	if err != nil {
		t.Fatal(err)
	}
	want := runResult{files: 2, rows: 5, parquetWritten: 2}
	if res != want {
		t.Fatalf("run() = %+v, want %+v", res, want)
	}
}

func TestRunWithNothingToArchiveReturnsZero(t *testing.T) {
	res, err := run(t.TempDir(), t.TempDir(), retention{})
	if err != nil {
		t.Fatal(err)
	}
	if res != (runResult{}) {
		t.Fatalf("run() = %+v, want zero", res)
	}
}

type stateLog struct {
	state  healthGrpc.HealthState
	reason string
	calls  int
}

func (s *stateLog) set(st healthGrpc.HealthState, reason string) {
	s.state, s.reason = st, reason
	s.calls++
}

func TestReportOKCarriesCountersAndDuration(t *testing.T) {
	rep := status.New("data-archiver", "test", status.Options{})
	log := &stateLog{}

	reportRun(rep, log.set, runResult{files: 2, rows: 5, parquetWritten: 2}, nil, 1500*time.Millisecond)

	if log.state != healthGrpc.HealthState_HEALTH_STATE_OK || log.reason != "" {
		t.Fatalf("state = %v %q, want OK", log.state, log.reason)
	}
	for name, want := range map[string]uint64{"files_in": 2, "rows": 5, "parquet_written": 2} {
		if got := rep.Counter(name).Load(); got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}
	if got := rep.Gauge("duration_s").Load(); got != 1.5 {
		t.Errorf("duration_s = %v, want 1.5", got)
	}
}

func TestReportFailedCarriesReasonAndWhatWasDone(t *testing.T) {
	rep := status.New("data-archiver", "test", status.Options{})
	log := &stateLog{}

	reportRun(rep, log.set, runResult{files: 1, rows: 3, parquetWritten: 1}, errors.New("disk full"), time.Second)

	if log.state != healthGrpc.HealthState_HEALTH_STATE_FAILED || log.reason != "disk full" {
		t.Fatalf("state = %v %q, want FAILED \"disk full\"", log.state, log.reason)
	}
	if got := rep.Counter("parquet_written").Load(); got != 1 {
		t.Errorf("parquet_written = %d, want 1 (partial success is still reported)", got)
	}
}

// Gdy inny archiwizator trzyma blokade, ten przebieg nic nie zrobil i nie moze wygladac
// jak udany (health-monitor ocenia zadanie po czasie od ostatniego OK).
func TestReportSkippedRunIsNotAnOKReport(t *testing.T) {
	rep := status.New("data-archiver", "test", status.Options{})
	log := &stateLog{}

	reportRun(rep, log.set, runResult{skipped: true}, nil, time.Second)

	if log.calls != 0 {
		t.Fatalf("state set %d times (%v), want none for a skipped run", log.calls, log.state)
	}
}

func TestRunWhileAnotherArchiverHoldsTheLockIsSkipped(t *testing.T) {
	logs, archiveDir := t.TempDir(), t.TempDir()
	unlock, err := lock(archiveDir)
	if err != nil || unlock == nil {
		t.Fatalf("lock = %v, %v", unlock != nil, err)
	}
	defer unlock()

	res, err := run(logs, archiveDir, retention{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.skipped {
		t.Fatalf("run() = %+v, want skipped", res)
	}
}

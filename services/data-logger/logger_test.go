package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/datafiles"
	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/status"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
	healthGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/health/v1"

	"google.golang.org/protobuf/types/known/timestamppb"
)

type stateLog struct {
	state  healthGrpc.HealthState
	reason string
}

func (s *stateLog) set(st healthGrpc.HealthState, reason string) { s.state, s.reason = st, reason }

func newTestLogger(t *testing.T, queue int) (*logger, *status.Reporter, *stateLog) {
	t.Helper()
	dir := t.TempDir()
	for _, k := range datafiles.Kinds {
		if err := os.MkdirAll(k.Dir(dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rep := status.New("data-logger", "test", status.Options{})
	log := &stateLog{}
	cfg := config{dir: dir, fsyncInterval: 20 * time.Millisecond, rotateInterval: time.Hour, rotateSizeMB: 512}
	return newLogger(cfg, rep, log.set, queue), rep, log
}

func frameResp(id uint32, signals ...string) *canGrpc.SubscribeResponse {
	f := &canGrpc.Frame{Id: id, Name: "F", RawData: []byte{1, 2}, Timestamp: timestamppb.Now()}
	for _, s := range signals {
		f.Signals = append(f.Signals, &canGrpc.Signal{Name: s, Value: 1})
	}
	return &canGrpc.SubscribeResponse{Frame: f}
}

func TestEnqueueCountsFramesAndIgnoresResponsesWithoutFrame(t *testing.T) {
	l, rep, _ := newTestLogger(t, 8)

	l.onResponse(frameResp(0x41))
	l.onResponse(&canGrpc.SubscribeResponse{}) // bez ramki: nie liczy sie i nie trafia do kolejki
	l.onResponse(frameResp(0x42))

	if got := rep.Counter("frames_in").Load(); got != 2 {
		t.Fatalf("frames_in = %d, want 2", got)
	}
	if got := rep.Gauge("queue_depth").Load(); got != 2 {
		t.Fatalf("queue_depth = %v, want 2", got)
	}
}

func TestFullQueueDropsAndCountsInsteadOfBlocking(t *testing.T) {
	l, rep, _ := newTestLogger(t, 2)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 5 {
			l.onResponse(frameResp(uint32(i)))
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("onResponse blocked on a full queue")
	}

	if got := rep.Counter("frames_in").Load(); got != 5 {
		t.Fatalf("frames_in = %d, want 5 (dropped frames were still received)", got)
	}
	if got := rep.Counter("dropped_queue").Load(); got != 3 {
		t.Fatalf("dropped_queue = %d, want 3", got)
	}
	if got := rep.Gauge("queue_depth").Load(); got != 2 {
		t.Fatalf("queue_depth = %v, want 2", got)
	}
}

func TestStateFollowsBridgeConnection(t *testing.T) {
	l, _, log := newTestLogger(t, 8)

	l.onDisconnect()
	if log.state != healthGrpc.HealthState_HEALTH_STATE_DEGRADED || log.reason == "" {
		t.Fatalf("disconnected: state=%v reason=%q, want DEGRADED with a reason", log.state, log.reason)
	}
	l.onConnect()
	if log.state != healthGrpc.HealthState_HEALTH_STATE_OK {
		t.Fatalf("connected: state=%v, want OK", log.state)
	}
	l.onDisconnect()
	if log.state != healthGrpc.HealthState_HEALTH_STATE_DEGRADED {
		t.Fatalf("disconnected again: state=%v, want DEGRADED", log.state)
	}
}

func TestLoopWritesRowsCountsThemAndBeatsWatchdog(t *testing.T) {
	l, rep, _ := newTestLogger(t, 8)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- l.loop(ctx) }()

	l.onResponse(frameResp(0x41, "A", "B"))
	l.onResponse(frameResp(0x42, "C"))

	deadline := time.Now().Add(2 * time.Second)
	for rep.Counter("rows_signals").Load() < 3 || rep.Counter("fsyncs").Load() < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("rows_signals=%d fsyncs=%d after 2 s", rep.Counter("rows_signals").Load(), rep.Counter("fsyncs").Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := rep.Counter("rows_raw").Load(); got != 2 {
		t.Fatalf("rows_raw = %d, want 2", got)
	}
	if !l.hb.Alive() {
		t.Fatal("writer loop did not beat the watchdog")
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("loop after cancel = %v, want nil", err)
	}
	parts, _ := filepath.Glob(filepath.Join(l.cfg.dir, "*", "*"+datafiles.PartExt))
	if len(parts) != 0 {
		t.Fatalf("leftover .part files after clean stop: %v", parts)
	}
}

func TestLoopDrainsQueuedFramesOnShutdown(t *testing.T) {
	l, rep, _ := newTestLogger(t, 8)
	l.onResponse(frameResp(0x41, "A"))
	l.onResponse(frameResp(0x42, "B"))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := l.loop(ctx); err != nil {
		t.Fatal(err)
	}
	if got := rep.Counter("rows_raw").Load(); got != 2 {
		t.Fatalf("rows_raw = %d, want 2 queued frames written before exit", got)
	}
}

func TestRotationIsCounted(t *testing.T) {
	l, rep, _ := newTestLogger(t, 8)
	l.raw.maxSize, l.signals.maxSize = 1, 1

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- l.loop(ctx) }()
	for i := range 3 {
		l.onResponse(frameResp(uint32(0x41+i), "A"))
	}
	deadline := time.Now().Add(2 * time.Second)
	for rep.Counter("rows_raw").Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatal("rows not written")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	// 3 wiersze po 1 na plik: dwie rotacje na kazdy z dwoch logow (ostatni plik zamyka shutdown, to nie rotacja)
	if got := rep.Counter("rotations").Load(); got != 4 {
		t.Fatalf("rotations = %d, want 4", got)
	}
}

func TestWriteErrorSetsFailedAndReturnsError(t *testing.T) {
	l, _, log := newTestLogger(t, 8)
	if err := os.RemoveAll(filepath.Join(l.cfg.dir, "raw")); err != nil { // zapis nie ma gdzie otworzyc pliku
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.onResponse(frameResp(0x41, "A"))

	err := l.loop(ctx)
	if err == nil {
		t.Fatal("loop = nil, want the write error")
	}
	if log.state != healthGrpc.HealthState_HEALTH_STATE_FAILED || log.reason == "" {
		t.Fatalf("state=%v reason=%q, want FAILED with a reason", log.state, log.reason)
	}
}

func TestRecoverPartsReturnsNumberOfRecoveredFiles(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "raw_20261102-0800.csv.part")
	if err := os.WriteFile(good, []byte("timestamp,id,data\nrow1\nrow2-partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "raw_20261102-0900.csv.part")
	if err := os.WriteFile(empty, []byte("timestamp,id,data\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	n, err := recoverParts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("recovered = %d, want 1 (a part without data rows is removed, not recovered)", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "raw_20261102-0800.csv")); err != nil {
		t.Fatalf("recovered file missing: %v", err)
	}
}

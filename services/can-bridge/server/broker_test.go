package server

import (
	"context"
	"log/slog"
	"sync"
	"testing"

	canGrpc "github.com/Eko-Energia/Perla-main/services/grpc-gen/can/v1"
)

// lockProbe to handler slog, ktory przy kazdym wpisie sprawdza, czy mutex brokera jest wolny.
type lockProbe struct {
	mu       *sync.Mutex
	messages []string
	freeLock []bool
}

func (p *lockProbe) Enabled(context.Context, slog.Level) bool { return true }
func (p *lockProbe) Handle(_ context.Context, r slog.Record) error {
	free := p.mu.TryLock()
	if free {
		p.mu.Unlock()
	}
	p.messages = append(p.messages, r.Message)
	p.freeLock = append(p.freeLock, free)
	return nil
}
func (p *lockProbe) WithAttrs([]slog.Attr) slog.Handler { return p }
func (p *lockProbe) WithGroup(string) slog.Handler      { return p }

// Zapis do journala moze blokowac, wiec ostrzezenie o wolnym kliencie nie moze byc
// logowane pod mutexem brokera (zatrzymaloby petle odbioru z CAN).
func TestSlowSubscriberWarningLoggedOutsideLock(t *testing.T) {
	b := newBroker(2)
	probe := &lockProbe{mu: &b.mu}
	prev := slog.Default()
	slog.SetDefault(slog.New(probe))
	t.Cleanup(func() { slog.SetDefault(prev) })

	slow := b.add("slow")
	b.subscribe(slow, []uint32{0x100}, maskAll)
	f := &canGrpc.Frame{Id: 0x100}
	for range cap(slow.frames) + 1 {
		b.publish(f, canGrpc.FrameSource_FRAME_SOURCE_RECEIVED)
	}

	if len(probe.messages) != 1 || probe.messages[0] != "subscriber too slow, dropping frames" {
		t.Fatalf("logged %q, want one slow-subscriber warning", probe.messages)
	}
	if !probe.freeLock[0] {
		t.Fatal("slow-subscriber warning was logged while broker.mu was held")
	}
}

package logging

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
)

func TestLimiter(t *testing.T) {
	var clk clock.Manual
	clk.Set(time.Unix(1000, 0), int64(100*time.Second))
	l := NewLimiter(&clk)

	if ok, sup := l.Allow("a"); !ok || sup != 0 {
		t.Fatalf("pierwsze Allow = %v,%d", ok, sup)
	}
	clk.Advance(3 * time.Second)
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("drugie Allow w oknie 10 s powinno byc odrzucone")
	}
	if ok, sup := l.Allow("b"); !ok || sup != 0 {
		t.Fatalf("inny klucz ma wlasne okno, got %v,%d", ok, sup)
	}
	clk.Advance(7 * time.Second) // lacznie 10 s od pierwszego
	ok, sup := l.Allow("a")
	if !ok || sup != 1 {
		t.Fatalf("po 10 s Allow = %v,%d, want true,1", ok, sup)
	}
	clk.Advance(10 * time.Second)
	if ok, sup := l.Allow("a"); !ok || sup != 0 {
		t.Fatalf("licznik pominietych powinien byc wyzerowany, got %v,%d", ok, sup)
	}
}

func TestSetupSetsDefaultLevel(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })

	if err := Setup("warn"); err != nil {
		t.Fatal(err)
	}
	if slog.Default().Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("poziom warn nie powinien wlaczac info")
	}
	if !slog.Default().Enabled(context.Background(), slog.LevelWarn) {
		t.Fatal("poziom warn powinien wlaczac warn")
	}
	if err := Setup("nonsense"); err == nil {
		t.Fatal("niepoprawny poziom powinien zwrocic blad")
	}
}

func TestJournalHandlerPrefixesPriority(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(newJournalHandler(&out, slog.LevelDebug))
	log.Warn("uwaga", "k", 1)
	log.Error("blad")
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "<4>") || !strings.HasPrefix(lines[1], "<3>") {
		t.Fatalf("niepoprawne prefiksy: %q", out.String())
	}
	if strings.Contains(lines[0], "time=") {
		t.Fatalf("czas powinien byc pominiety: %q", lines[0])
	}
}

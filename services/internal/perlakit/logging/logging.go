// Package logging konfiguruje slog pod journald (usluga systemd) albo terminal.
package logging

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/Eko-Energia/Perla-main/services/internal/perlakit/clock"
)

// levelVar przechowuje bieżący poziom logowania używany przez domyślny logger.
// Zmiana wartości przy Setup (wywołany np. przez startowe flagi) bez tworzenia nowego loggera.
// Domyślna wartość slog.LevelInfo.
var levelVar slog.LevelVar

// LogInit tworzy domyślny logger o poziomie INFO na starcie aplikacji.
// Ma to na celu zachowanie spójności formatu logów przed faktycznym Setupem i walidacją flag.
func LogInit() {
	slog.SetDefault(slog.New(New(&levelVar)))
}

// New zwraca handler dla journald, jesli stderr jest podpiety pod journal,
// w przeciwnym razie zwykly TextHandler.
func New(level slog.Leveler) slog.Handler {
	if stderrIsJournal() {
		return newJournalHandler(os.Stderr, level)
	}
	return slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})
}

// stderrIsJournal to funkcją sprawdzająca gdzie podpięty jest standardowy strumień błędów (stderr).
// Gdy wyjściem jest journald (usługa działa jako systemd service) zwraca true.
// Gdy wyjściem jest coś innego (np. nasz terminal) zwraca false.
func stderrIsJournal() bool {
	var dev, ino uint64
	if _, err := fmt.Sscanf(os.Getenv("JOURNAL_STREAM"), "%d:%d", &dev, &ino); err != nil {
		return false
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(int(os.Stderr.Fd()), &st); err != nil {
		return false
	}
	return uint64(st.Dev) == dev && uint64(st.Ino) == ino
}

// journalHandler poprzedza kazda linie prefiksem "<N>" (priorytet syslog), ktory
// journald zamienia na priorytet wpisu, wiec dziala `journalctl -p warning`.
// Czas jest pomijany, bo journald dodaje wlasny.
type journalHandler struct {
	inner slog.Handler
	mu    *sync.Mutex // wspolny dla handlerow z WithAttrs/WithGroup, chroni buf
	buf   *bytes.Buffer
	out   io.Writer
}

// newJournalHandler tworzy slog handler dla programu uruchomionego jako usługa systemd.
// Od zwyczajnego textHandler różni się formatem, nie zapisuje czasu i godziny (journald to robi) oraz loguje linie logów jednym zapisem.
func newJournalHandler(out io.Writer, level slog.Leveler) *journalHandler {
	buf := &bytes.Buffer{}
	inner := slog.NewTextHandler(buf, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	})
	return &journalHandler{inner: inner, mu: &sync.Mutex{}, buf: buf, out: out}
}

func (h *journalHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *journalHandler) Handle(ctx context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.buf.Reset()
	h.buf.WriteString(syslogPriority(r.Level))
	if err := h.inner.Handle(ctx, r); err != nil {
		return err
	}
	_, err := h.out.Write(h.buf.Bytes())
	return err
}

func (h *journalHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &journalHandler{inner: h.inner.WithAttrs(attrs), mu: h.mu, buf: h.buf, out: h.out}
}

func (h *journalHandler) WithGroup(name string) slog.Handler {
	return &journalHandler{inner: h.inner.WithGroup(name), mu: h.mu, buf: h.buf, out: h.out}
}

func syslogPriority(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "<3>"
	case l >= slog.LevelWarn:
		return "<4>"
	case l >= slog.LevelInfo:
		return "<6>"
	default:
		return "<7>"
	}
}

// Setup parsuje wartosc flagi -log-level (debug|info|warn|error) i ustawia slog.Default.
// Wywolujacy przy bledzie konczy proces z kodem 2 (ADR 0008).
func Setup(levelFlag string) error {
	var level slog.Level
	if err := level.UnmarshalText([]byte(levelFlag)); err != nil {
		return fmt.Errorf("invalid log-level [%s]", levelFlag)

	}
	levelVar.Set(level)
	return nil
}

// limiterWindow to minimalny odstep miedzy dwoma przepuszczonymi wpisami z tym samym kluczem.
const limiterWindow = 10 * time.Second

// Limiter ogranicza czestotliwosc ostrzezen: 1 na klucz na 10 s (zegar monotoniczny).
// Bezpieczny dla wielu goroutyn.
type Limiter struct {
	clk clock.Clock

	mu      sync.Mutex
	entries map[string]*limiterEntry
}

type limiterEntry struct {
	last       int64 // Mono() ostatniego przepuszczonego wpisu
	suppressed int   // ile wpisow odrzucono od tamtej pory
}

// NewLimiter tworzy limiter na zegarze clk (nil = zegar systemowy).
func NewLimiter(clk clock.Clock) *Limiter {
	if clk == nil {
		clk = clock.Real()
	}
	return &Limiter{clk: clk, entries: make(map[string]*limiterEntry)}
}

// Allow zwraca ok=true, gdy wpis dla key mozna zalogowac. Wtedy suppressed to liczba wpisow
// z tym kluczem odrzuconych od poprzedniego przepuszczonego (do dopisania do logu).
func (l *Limiter) Allow(key string) (ok bool, suppressed int) {
	now := l.clk.Mono()
	l.mu.Lock()
	defer l.mu.Unlock()

	e, found := l.entries[key]
	if !found {
		l.entries[key] = &limiterEntry{last: now}
		return true, 0
	}
	if now-e.last < int64(limiterWindow) {
		e.suppressed++
		return false, 0
	}
	suppressed = e.suppressed
	e.last, e.suppressed = now, 0
	return true, suppressed
}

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
)

// New zwraca handler dla journald, jesli stderr jest podpiety pod journal,
// w przeciwnym razie zwykly TextHandler.
func New(level slog.Leveler) slog.Handler {
	if stderrIsJournal() {
		return newJournalHandler(os.Stderr, level)
	}
	return slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})
}

// systemd ustawia JOURNAL_STREAM="<dev>:<inode>" strumienia journala. Zmienna jest
// dziedziczona przez procesy potomne (np. terminal z sesji systemd), wiec trzeba
// porownac ja z faktycznym stderr, tak jak zaleca systemd.exec(5).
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

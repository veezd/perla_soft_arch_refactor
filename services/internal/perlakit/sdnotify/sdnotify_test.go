package sdnotify

import (
	"context"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeNotify to gniazdo unixgram udajace systemd; zbiera odebrane datagramy.
type fakeNotify struct {
	conn *net.UnixConn
	mu   sync.Mutex
	got  []string
}

func newFakeNotify(t *testing.T) *fakeNotify {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notify.sock")
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeNotify{conn: conn}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("NOTIFY_SOCKET", path)
	go func() {
		buf := make([]byte, 1024)
		for {
			n, _, err := conn.ReadFromUnix(buf)
			if err != nil {
				return
			}
			f.mu.Lock()
			f.got = append(f.got, string(buf[:n]))
			f.mu.Unlock()
		}
	}()
	return f
}

func (f *fakeNotify) count(msg string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, g := range f.got {
		if g == msg {
			n++
		}
	}
	return n
}

func (f *fakeNotify) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.got)
}

func TestReady(t *testing.T) {
	f := newFakeNotify(t)
	Ready()
	waitFor(t, func() bool { return f.count("READY=1") == 1 })
}

func TestStoppingAndStatus(t *testing.T) {
	f := newFakeNotify(t)
	Status("pracuje")
	Stopping()
	waitFor(t, func() bool { return f.count("STATUS=pracuje") == 1 && f.count("STOPPING=1") == 1 })
}

func TestWatchdogPingsWhileAlive(t *testing.T) {
	f := newFakeNotify(t)
	t.Setenv("WATCHDOG_USEC", "300000") // ping co 100 ms
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	Watchdog(ctx, func() bool { return true })
	time.Sleep(50 * time.Millisecond)
	if n := f.count("WATCHDOG=1"); n < 3 {
		t.Fatalf("WATCHDOG=1 x%d, want >= 3", n)
	}
}

func TestWatchdogStopsWhenNotAlive(t *testing.T) {
	f := newFakeNotify(t)
	t.Setenv("WATCHDOG_USEC", "300000")
	ctx, cancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
	defer cancel()
	first := true
	var mu sync.Mutex
	// alive jest odpytywane przed kazdym pingiem; pierwszy raz true, potem false.
	Watchdog(ctx, func() bool {
		mu.Lock()
		defer mu.Unlock()
		ok := first
		first = false
		return ok
	})
	time.Sleep(50 * time.Millisecond)
	if n := f.count("WATCHDOG=1"); n != 1 {
		t.Fatalf("WATCHDOG=1 x%d, want exactly 1", n)
	}
}

func TestNoNotifySocketIsNoop(t *testing.T) {
	t.Setenv("NOTIFY_SOCKET", "")
	t.Setenv("WATCHDOG_USEC", "300000")
	Ready()
	Stopping()
	Status("x")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() { Watchdog(ctx, func() bool { return true }); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Watchdog powinien wrocic po ctx")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("warunek niespelniony w 1 s")
}

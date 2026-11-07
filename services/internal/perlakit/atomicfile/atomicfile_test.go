package atomicfile

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func listTmp(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestWriteThenRead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	data := []byte("hello")
	if err := Write(p, data, 0o640); err != nil {
		t.Fatal(err)
	}
	got, err := Read(p)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("Read = %q, %v", got, err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o640 {
		t.Fatalf("perm = %v, want 0640", st.Mode().Perm())
	}
}

func TestOverwriteLeavesNoTmp(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x")
	if err := Write(p, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(p, []byte("new content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := Read(p); string(got) != "new content" {
		t.Fatalf("got %q", got)
	}
	if tmp := listTmp(t, dir); len(tmp) != 0 {
		t.Fatalf("zostaly pliki tmp: %v", tmp)
	}
}

func TestStaleTmpIsRemoved(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x")
	if err := os.WriteFile(p+".tmp", []byte("polowiczny zapis po crashu"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Read(p); err == nil {
		t.Fatalf("Read nie moze czytac z .tmp, got %q", got)
	}
	if err := Write(p, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := Read(p); string(got) != "ok" {
		t.Fatalf("got %q", got)
	}
	if tmp := listTmp(t, dir); len(tmp) != 0 {
		t.Fatalf("stary tmp nie zostal usuniety: %v", tmp)
	}
}

func TestUnwritableDirKeepsOriginal(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignoruje uprawnienia katalogu")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "x")
	if err := Write(p, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := Write(p, []byte("nowe"), 0o600); err == nil {
		t.Fatal("oczekiwany blad zapisu do katalogu tylko do odczytu")
	}
	if got, err := Read(p); err != nil || string(got) != "original" {
		t.Fatalf("oryginal naruszony: %q, %v", got, err)
	}
}

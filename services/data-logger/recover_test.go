package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const (
	partName = "raw_20261102-0800.csv.part"
	csvName  = "raw_20261102-0800.csv"

	rawHeaderLine = "timestamp,id,data\n"
	completeRows  = "2026-11-02T08:15:00.000001Z,0x41,0102\n2026-11-02T08:15:01.000002Z,0x42,0304\n"
	lastRow       = "2026-11-02T08:15:02.123456Z,0x18FF50E5,0102A0FF\n"
)

// writePart zapisuje plik .csv.part o podanej tresci i zwraca katalog.
func writePart(t *testing.T, content []byte) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, partName), content, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// padded dokleja n bajtow zerowych: po utracie zasilania system plikow potrafi zostawic
// po urwanym zapisie wyzerowany ogon.
func padded(s string, n int) []byte {
	return append([]byte(s), make([]byte, n)...)
}

func TestRecoverKeepsCompleteRowsWhereverTheLastRowIsTorn(t *testing.T) {
	for _, pad := range []int{0, 9} {
		// cut == len(lastRow) to wiersz zapisany w calosci (z '\n'): zostaje
		for cut := 0; cut <= len(lastRow); cut++ {
			t.Run(fmt.Sprintf("cut%02d_pad%d", cut, pad), func(t *testing.T) {
				dir := writePart(t, padded(rawHeaderLine+completeRows+lastRow[:cut], pad))

				n, err := recoverParts(dir)
				if err != nil {
					t.Fatal(err)
				}
				if n != 1 {
					t.Fatalf("recovered = %d, want 1", n)
				}
				want := rawHeaderLine + completeRows
				if cut == len(lastRow) {
					want += lastRow
				}
				got, err := os.ReadFile(filepath.Join(dir, csvName))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, []byte(want)) {
					t.Fatalf("recovered content = %q, want %q", got, want)
				}
				expectFiles(t, dir, csvName) // .part zniknal
			})
		}
	}
}

// Gdy jedyny wiersz danych jest urwany, nie ma czego odzyskiwac: plik jest usuwany.
func TestRecoverRemovesFileWhoseOnlyDataRowIsTorn(t *testing.T) {
	for _, pad := range []int{0, 9} {
		for cut := 0; cut <= len(lastRow); cut++ {
			t.Run(fmt.Sprintf("cut%02d_pad%d", cut, pad), func(t *testing.T) {
				dir := writePart(t, padded(rawHeaderLine+lastRow[:cut], pad))

				n, err := recoverParts(dir)
				if err != nil {
					t.Fatal(err)
				}
				if cut == len(lastRow) {
					if n != 1 {
						t.Fatalf("recovered = %d, want 1 for a complete row", n)
					}
					expectFiles(t, dir, csvName)
					return
				}
				if n != 0 {
					t.Fatalf("recovered = %d, want 0", n)
				}
				expectFiles(t, dir)
			})
		}
	}
}

func TestRecoverRemovesPartWithHeaderOnly(t *testing.T) {
	// takze naglowek urwany w dowolnym miejscu i pusty plik
	for cut := 0; cut <= len(rawHeaderLine); cut++ {
		t.Run(fmt.Sprintf("cut%02d", cut), func(t *testing.T) {
			dir := writePart(t, []byte(rawHeaderLine[:cut]))

			n, err := recoverParts(dir)
			if err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Fatalf("recovered = %d, want 0 (removed files do not count)", n)
			}
			expectFiles(t, dir)
		})
	}
}

func TestRecoverLeavesClosedFilesAndOtherKindsOfNamesAlone(t *testing.T) {
	dir := t.TempDir()
	closed := []byte(rawHeaderLine + completeRows + "torn-but-closed")
	if err := os.WriteFile(filepath.Join(dir, csvName), closed, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	n, err := recoverParts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("recovered = %d, want 0", n)
	}
	expectFiles(t, dir, csvName, "notes.txt")
	got, err := os.ReadFile(filepath.Join(dir, csvName))
	if err != nil || !bytes.Equal(got, closed) {
		t.Fatalf("closed file was modified: %q, %v", got, err)
	}
}

func TestRecoverHandlesSeveralPartsInOneDirectory(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"raw_20261102-0700.csv.part":   rawHeaderLine + completeRows + lastRow[:10],
		"raw_20261102-0800.csv.part":   rawHeaderLine,
		"raw_20261102-0900.csv.part":   rawHeaderLine + completeRows,
		"raw_20261102-0900_1.csv.part": rawHeaderLine + lastRow[:3],
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	n, err := recoverParts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("recovered = %d, want 2", n)
	}
	expectFiles(t, dir, "raw_20261102-0700.csv", "raw_20261102-0900.csv")
	for _, name := range []string{"raw_20261102-0700.csv", "raw_20261102-0900.csv"} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != rawHeaderLine+completeRows {
			t.Fatalf("%s = %q, %v", name, got, err)
		}
	}
}

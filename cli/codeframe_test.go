package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/diogofranco85/tsx-vm/compiler"
)

func TestCodeFrame(t *testing.T) {
	f := filepath.Join(t.TempDir(), "a.tsv")
	if err := os.WriteFile(f, []byte("let a = 1\n\tlet é = x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := codeFrame(&compiler.Error{File: f, Line: 2, Col: 11, Detail: "x"})
	want := "  1 | let a = 1\n  2 | \tlet é = x\n    | \t        ^\n"
	if got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
	if codeFrame(&compiler.Error{File: f + "nope", Line: 1}) != "" {
		t.Fatal("missing file should give no frame")
	}
}

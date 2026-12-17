package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFixCommand(t *testing.T) {
	d := project(t, map[string]string{
		"a.tsv":        "import { readFileSync } from 'node:fs'\nconst s = \"node:path\"\n",
		"bad.tsv":      "import { x from \"node:fs\"\n",
		"vendor/v.tsv": "import \"node:fs\"\n",
		"sub/ok.tsv":   "import \"tsv:fs\"\n",
		"sub/b.tsv":    "export { x } from \"node:path\"\n",
		"sub/bare.tsv": "import \"fs\"\n",
	})
	if err := os.Chmod(filepath.Join(d, "a.tsv"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(n string) string { b, _ := os.ReadFile(filepath.Join(d, n)); return string(b) }
	out, errs, code := inDirFail(t, d, "fix", "--check")
	if code != 1 || !strings.Contains(out, "a.tsv") || !strings.Contains(errs, "bad.tsv") || read("a.tsv") != "import { readFileSync } from 'node:fs'\nconst s = \"node:path\"\n" {
		t.Fatalf("--check: %d %q %q", code, out, errs)
	}
	_, errs, code = inDirFail(t, d, "fix")
	if code != 0 || !strings.Contains(errs, "bad.tsv") { // the broken file is reported, the rest is written
		t.Fatalf("fix: %d %q", code, errs)
	}
	if read("a.tsv") != "import { readFileSync } from 'tsv:fs'\nconst s = \"node:path\"\n" ||
		read("sub/b.tsv") != "export { x } from \"tsv:path\"\n" || read("bad.tsv") != "import { x from \"node:fs\"\n" ||
		read("vendor/v.tsv") != "import \"node:fs\"\n" || read("sub/bare.tsv") != "import \"fs\"\n" {
		t.Error("unexpected contents")
	}
	if info, _ := os.Stat(filepath.Join(d, "a.tsv")); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode())
	}
	if err := os.Remove(filepath.Join(d, "bad.tsv")); err != nil {
		t.Fatal(err)
	}
	inDir(t, d, "fix", "--check") // idempotent: nothing left
	inDir(t, d, "fix", "--bare")
	if read("sub/bare.tsv") != "import \"tsv:fs\"\n" {
		t.Error("--bare")
	}
}

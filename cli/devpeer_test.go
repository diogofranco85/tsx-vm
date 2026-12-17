package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// tsvIn runs the CLI in dir.
func tsvIn(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(tsvBinary, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	code := 0
	if e, ok := err.(*exec.ExitError); ok {
		code = e.ExitCode()
	}
	return string(out), code
}

func TestAddFlagsAndPeerRange(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "tsv.package.json"), []byte(`{ "tsv": { "peerDependencies": { "github.com/u/r": "^1" } } }`), 0o644)
	if out, code := tsvIn(t, dir, "add", "--peer", "github.com/u/r@nope"); code == 0 || !strings.Contains(out, "invalid version range") {
		t.Errorf("bad range: %d %s", code, out)
	}
	if out, code := tsvIn(t, dir, "add", "-D"); code == 0 || !strings.Contains(out, "no module given") {
		t.Errorf("no module: %d %s", code, out)
	}
	if out, code := tsvIn(t, dir, "add", "--bogus", "github.com/u/r"); code == 0 || !strings.Contains(out, "usage: tsv add") {
		t.Errorf("flag: %d %s", code, out)
	}
	if out, code := tsvIn(t, dir, "remove", "github.com/u/r"); code != 0 || !strings.Contains(out, "removed github.com/u/r") {
		t.Errorf("remove peer: %d %s", code, out)
	}
	if out, code := tsvIn(t, dir, "list"); code != 0 {
		t.Errorf("list: %d %s", code, out)
	}
}

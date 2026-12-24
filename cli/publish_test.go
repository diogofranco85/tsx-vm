package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublishDryRun(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "tsv.package.json"), []byte(`{"name":"o/p","type":"library","version":"0.1.0","repository":"ghcr.io/o/p"}`), 0o644)
	os.WriteFile(filepath.Join(dir, "index.tsv"), []byte("export function id(n: number): number { return n }\n"), 0o644)
	cmd := exec.Command(tsvBinary, "publish", "--dry-run")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GITHUB_TOKEN=")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "application/vnd.tsv.package.v1") || !strings.Contains(string(out), "nothing was pushed") {
		t.Fatalf("%v\n%s", err, out)
	}
	cmd = exec.Command(tsvBinary, "publish", "--bogus")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "usage: tsv publish") {
		t.Errorf("%v %s", err, out)
	}
}

package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cacheProject(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func cacheEntries(t *testing.T, dir string) int {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, ".tsv-cache", "*.tsvb"))
	return len(m)
}

func TestBuildCacheFlagsAndCommands(t *testing.T) {
	dir := cacheProject(t, map[string]string{"main.tsv": "console.log(\"hi\")\n"})
	main, out := filepath.Join(dir, "main.tsv"), filepath.Join(dir, "out.tsvc")

	runOK(t, "build", "--no-cache", main, "-o", out)
	if n := cacheEntries(t, dir); n != 0 {
		t.Errorf("--no-cache stored %d entries", n)
	}
	runOK(t, "build", main, "-o", out)
	if n := cacheEntries(t, dir); n != 1 {
		t.Fatalf("a build stored %d entries, want 1", n)
	}
	cold, _ := os.ReadFile(out)
	os.Remove(out)
	_, stderr, code := tsv(t, "build", "--timings", main, "-o", out)
	if code != 0 || !strings.Contains(stderr, "cache hit") {
		t.Errorf("second build: exit %d, stderr %q", code, stderr)
	}
	if warm, _ := os.ReadFile(out); string(warm) != string(cold) {
		t.Error("the cached build wrote a different image")
	}
	runOK(t, "build", "--release", main, "-o", out)
	if n := cacheEntries(t, dir); n != 2 {
		t.Errorf("--release shares the debug entry: %d entries", n)
	}
	if got := strings.TrimSpace(runOK(t, "cache", "dir", main)); got != filepath.Join(dir, ".tsv-cache") {
		t.Errorf("cache dir = %q", got)
	}
	runOK(t, "cache", "clean", main)
	if _, err := os.Stat(filepath.Join(dir, ".tsv-cache")); err == nil {
		t.Error("cache clean left the folder")
	}
	runOK(t, "run", "--no-cache", main)
	if n := cacheEntries(t, dir); n != 0 {
		t.Errorf("run --no-cache stored %d entries", n)
	}
}

// A program prints the same cold (compiled in this process) and warm (the
// image from the cache, unmarshaled and verified).
func TestRunFromCacheMatchesColdRun(t *testing.T) {
	for _, name := range []string{"fib", "classes", "closures", "collections", "generics", "unions", "async", "errors", "destructuring"} {
		src, err := os.ReadFile("../examples/" + name + ".tsv")
		if err != nil {
			t.Fatal(err)
		}
		dir := cacheProject(t, map[string]string{"main.tsv": string(src)})
		main := filepath.Join(dir, "main.tsv")
		coldOut, _, coldCode := tsv(t, "run", main)
		if cacheEntries(t, dir) != 1 {
			t.Fatalf("%s: the cold run stored nothing", name)
		}
		warmOut, _, warmCode := tsv(t, "run", main)
		if coldOut != warmOut || coldCode != warmCode {
			t.Errorf("%s: cold (%d) %q != warm (%d) %q", name, coldCode, coldOut, warmCode, warmOut)
		}
	}
}

func TestUnsafeCacheDirIsReportedAndSkipped(t *testing.T) {
	dir := cacheProject(t, map[string]string{"main.tsv": "console.log(\"ok\")\n"})
	cache := filepath.Join(dir, ".tsv-cache")
	os.Mkdir(cache, 0o700)
	os.Chmod(cache, 0o777)
	stdout, stderr, code := tsv(t, "run", filepath.Join(dir, "main.tsv"))
	if code != 0 || stdout != "ok\n" || !strings.Contains(stderr, "writable by everyone") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if n := cacheEntries(t, dir); n != 0 {
		t.Errorf("an unsafe folder was written to: %d entries", n)
	}
}

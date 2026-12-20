package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "tsv-home")
	if err != nil {
		panic(err)
	}
	os.Setenv("TSV_HOME", home) // tests never touch the real ~/.tsv
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

func vendorEnv(t *testing.T) (hub, home string) {
	hub = remoteEnv(t)
	home = t.TempDir()
	t.Setenv("TSV_HOME", home)
	return
}

func TestAddAlwaysVendors(t *testing.T) {
	hub, home := vendorEnv(t)
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const x = 1;\n"})
	dir := t.TempDir()
	if _, _, err := AddWith(dir, "github.com/u/lib", "v1.0.0", SecDeps, AddOptions{}); err != nil {
		t.Fatal(err)
	}
	v := filepath.Join(dir, "vendor", "github.com", "u", "lib@v1.0.0", "index.tsv")
	if _, err := os.Stat(v); err != nil {
		t.Fatalf("add did not vendor: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "vendor")); err == nil {
		t.Error("a local add touched ~/.tsv/vendor")
	}
	// remove drops the stale entry.
	if err := Remove(dir, []string{"github.com/u/lib"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(v)); err == nil {
		t.Error("remove left the vendored copy")
	}
}

func TestAddGlobalAndPriority(t *testing.T) {
	hub, home := vendorEnv(t)
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const x = 1;\n"})
	dir := t.TempDir()
	if _, _, err := AddWith(dir, "github.com/u/lib", "v1.0.0", SecDeps, AddOptions{Global: true}); err != nil {
		t.Fatal(err)
	}
	g := filepath.Join(home, "vendor", "github.com", "u", "lib@v1.0.0")
	if _, err := os.Stat(g); err != nil {
		t.Fatalf("no global copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor")); err == nil {
		t.Fatal("--global created ./vendor")
	}
	r := newRemoteSet(mustManifest(t, dir), false)
	n := node{mod: "github.com/u/lib", ver: "v1.0.0"}
	got, err := r.tree(n)
	if err != nil || got != g {
		t.Fatalf("want global copy %s, got %s (%v)", g, got, err)
	}
	// Tampering with the global copy is an error.
	f := filepath.Join(g, "index.tsv")
	os.Chmod(filepath.Dir(g), 0o755)
	os.Chmod(g, 0o755)
	os.Chmod(f, 0o644)
	if err := os.WriteFile(f, []byte("export const x = 2;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := newRemoteSet(mustManifest(t, dir), false).tree(n); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("tampered global copy: %v", err)
	}
	// A project copy wins over the global one (and is checked on its own).
	if _, err := Vendor(dir, false); err == nil {
		t.Fatal("vendor must read the tampered global copy and fail")
	}
	os.RemoveAll(g)
	if _, err := InstallWith(dir, false, false, false); err != nil {
		t.Fatal(err)
	}
	loc := filepath.Join(dir, "vendor", "github.com", "u", "lib@v1.0.0")
	if got, err := newRemoteSet(mustManifest(t, dir), false).tree(n); err != nil || got != loc {
		t.Fatalf("want project copy %s, got %s (%v)", loc, got, err)
	}
}

func mustManifest(t *testing.T, dir string) *Manifest {
	t.Helper()
	p, err := FindProject(dir)
	if err != nil || p.Manifest == nil {
		t.Fatalf("manifest: %v", err)
	}
	return p.Manifest
}

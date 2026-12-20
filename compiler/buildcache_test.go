package compiler

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, dir, name, text string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// cached builds the entry through the cache and says whether it was a hit.
func cached(t *testing.T, c *BuildCache, entry string, release bool, o BuildOptions) ([]byte, bool) {
	t.Helper()
	r, err := c.Build(entry, release, o)
	if err != nil {
		t.Fatal(err)
	}
	return r.Image, r.Hit
}

func newCache(t *testing.T, dir string) *BuildCache {
	t.Helper()
	c, err := OpenBuildCache(filepath.Join(dir, "main.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func expect(t *testing.T, what string, hit, want bool) {
	t.Helper()
	if hit != want {
		t.Errorf("%s: hit = %v, want %v", what, hit, want)
	}
}

func TestBuildCacheHitMissAndSources(t *testing.T) {
	dir := t.TempDir()
	main := put(t, dir, "main.tsv", "import { f } from \"./lib.tsv\"\nconsole.log(f())\n")
	lib := put(t, dir, "lib.tsv", "export function f(): number { return 1 }\n")
	c := newCache(t, dir)
	first, hit := cached(t, c, main, false, BuildOptions{})
	expect(t, "first build", hit, false)
	second, hit := cached(t, c, main, false, BuildOptions{})
	expect(t, "unchanged", hit, true)
	if !bytes.Equal(first, second) {
		t.Error("the cached image differs from the cold one")
	}
	put(t, dir, "lib.tsv", "export function f(): number { return 2 }\n")
	third, hit := cached(t, c, main, false, BuildOptions{})
	expect(t, "edited import", hit, false)
	if bytes.Equal(first, third) {
		t.Error("an edited source gave the old image")
	}
	_, hit = cached(t, c, main, false, BuildOptions{})
	expect(t, "after rebuild", hit, true)
	os.Remove(lib)
	if _, err := c.Build(main, false, BuildOptions{}); err == nil {
		t.Error("a deleted import still built from the cache")
	}
}

func TestBuildCacheFlagsAreKeyed(t *testing.T) {
	dir := t.TempDir()
	main := put(t, dir, "main.tsv", "const x: number = 1\nconsole.log(x)\n")
	c := newCache(t, dir)
	dbg, _ := cached(t, c, main, false, BuildOptions{})
	rel, hit := cached(t, c, main, true, BuildOptions{})
	expect(t, "--release after debug", hit, false)
	if bytes.Equal(dbg, rel) {
		t.Error("release and debug images are the same")
	}
	_, hit = cached(t, c, main, false, BuildOptions{})
	expect(t, "debug again", hit, true)
	_, hit = cached(t, c, main, true, BuildOptions{})
	expect(t, "release again", hit, true)
	_, hit = cached(t, c, main, false, BuildOptions{Import: &ImportPolicy{Restrict: true}})
	expect(t, "other import policy", hit, false)
	_, hit = cached(t, c, main, false, BuildOptions{AllowDev: true})
	expect(t, "AllowDev", hit, false)
}

func TestBuildCacheExtensionlessResolution(t *testing.T) {
	dir := t.TempDir()
	main := put(t, dir, "main.tsv", "import { f } from \"./dep\"\nconsole.log(f())\n")
	put(t, dir, "dep/index.tsv", "export function f(): number { return 1 }\n")
	c := newCache(t, dir)
	first, _ := cached(t, c, main, false, BuildOptions{})
	_, hit := cached(t, c, main, false, BuildOptions{})
	expect(t, "unchanged", hit, true)
	// dep.tsv now wins over dep/index.tsv: a probe that found nothing before.
	put(t, dir, "dep.tsv", "export function f(): number { return 2 }\n")
	second, hit := cached(t, c, main, false, BuildOptions{})
	expect(t, "new file that changes resolution", hit, false)
	if bytes.Equal(first, second) {
		t.Error("the new file did not take over the import")
	}
}

func TestBuildCacheConfigManifestAndAutoImport(t *testing.T) {
	dir := t.TempDir()
	cfg := func(target string) {
		put(t, dir, "tsv.config.json", `{"compilerOptions":{"baseUrl":".","paths":{"@x":["`+target+`"]}}}`)
	}
	cfg("a.tsv")
	put(t, dir, "a.tsv", "export const v: number = 1\n")
	put(t, dir, "b.tsv", "export const v: number = 2\n")
	main := put(t, dir, "main.tsv", "import { v } from \"@x\"\nconsole.log(v)\n")
	c := newCache(t, dir)
	first, _ := cached(t, c, main, false, BuildOptions{})
	_, hit := cached(t, c, main, false, BuildOptions{})
	expect(t, "unchanged", hit, true)
	cfg("b.tsv")
	second, hit := cached(t, c, main, false, BuildOptions{})
	expect(t, "alias retargeted", hit, false)
	if bytes.Equal(first, second) {
		t.Error("alias change gave the old image")
	}

	put(t, dir, "tsv.package.json", `{"name":"p"}`)
	_, hit = cached(t, c, main, false, BuildOptions{})
	expect(t, "manifest created", hit, false)
	_, hit = cached(t, c, main, false, BuildOptions{})
	expect(t, "unchanged again", hit, true)
	put(t, dir, "tsv.package.json", `{"name":"p","tsv":{"permissions":{"profiles":{"prod":{"read":true}}}}}`)
	_, hit = cached(t, c, main, false, BuildOptions{})
	expect(t, "manifest edited", hit, false)

	put(t, dir, "tsv.package.json", `{"name":"p","tsv":{"autoImport":{"include":["auto/*.tsv"]}}}`)
	cached(t, c, main, false, BuildOptions{})
	_, hit = cached(t, c, main, false, BuildOptions{})
	expect(t, "autoImport on", hit, true)
	put(t, dir, "auto/z.tsv", "console.log(\"auto\")\n")
	_, hit = cached(t, c, main, false, BuildOptions{})
	expect(t, "new autoImport file", hit, false)
}

func TestBuildCacheCorruptEntryIsRebuilt(t *testing.T) {
	dir := t.TempDir()
	main := put(t, dir, "main.tsv", "console.log(1)\n")
	c := newCache(t, dir)
	first, _ := cached(t, c, main, false, BuildOptions{})
	entries, _ := filepath.Glob(filepath.Join(c.Dir, "*"+cacheSuffix))
	if len(entries) != 1 {
		t.Fatalf("entries: %v", entries)
	}
	data, _ := os.ReadFile(entries[0])
	data[len(data)/2] ^= 0xff
	os.WriteFile(entries[0], data, 0o600)
	again, hit := cached(t, c, main, false, BuildOptions{})
	expect(t, "corrupt entry", hit, false)
	if !bytes.Equal(first, again) {
		t.Error("rebuilt image differs")
	}
	_, hit = cached(t, c, main, false, BuildOptions{})
	expect(t, "after the rewrite", hit, true)
	os.WriteFile(entries[0], []byte("junk"), 0o600)
	_, hit = cached(t, c, main, false, BuildOptions{})
	expect(t, "truncated entry", hit, false)
}

func TestBuildCacheDirSafety(t *testing.T) {
	dir := t.TempDir()
	main := put(t, dir, "main.tsv", "console.log(1)\n")
	cache := filepath.Join(dir, CacheDirName)
	os.Mkdir(cache, 0o700)
	if err := os.Chmod(cache, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenBuildCache(main); err == nil || !strings.Contains(err.Error(), "writable by everyone") {
		t.Errorf("world-writable cache folder: %v", err)
	}
	os.Remove(cache)
	target := t.TempDir()
	if err := os.Symlink(target, cache); err != nil {
		t.Skip("no symlinks")
	}
	if _, err := OpenBuildCache(main); err == nil {
		t.Error("a symlinked cache folder was accepted")
	}
	os.Remove(cache)
	// A scratch file directly in the shared temp directory gets no cache at all.
	if _, err := OpenBuildCache(filepath.Join(os.TempDir(), "x.tsv")); err == nil || !strings.Contains(err.Error(), ErrCacheUnsupported.Error()) {
		t.Errorf("entry in the temp directory: %v", err)
	}
}

func TestBuildCacheCleanAndTrim(t *testing.T) {
	dir := t.TempDir()
	main := put(t, dir, "main.tsv", "console.log(1)\n")
	c := newCache(t, dir)
	cached(t, c, main, false, BuildOptions{})
	cached(t, c, main, true, BuildOptions{})
	c.Max = 1 // everything but the entry just written goes
	cached(t, c, put(t, dir, "other.tsv", "console.log(2)\n"), false, BuildOptions{})
	entries, _ := filepath.Glob(filepath.Join(c.Dir, "*"+cacheSuffix))
	if len(entries) != 1 {
		t.Errorf("after trim: %d entries, want 1", len(entries))
	}
	os.WriteFile(filepath.Join(c.Dir, cacheTmp+"left"), []byte("x"), 0o600)
	n, _, err := c.Clean()
	if err != nil || n != 2 {
		t.Errorf("Clean = %d, %v", n, err)
	}
	if _, err := os.Stat(c.Dir); err == nil {
		t.Error("the empty cache folder was left behind")
	}
}

// Every program of examples/ gives the same bytes cold, stored and cached.
func TestBuildCacheMatchesColdBuildOfExamples(t *testing.T) {
	files, _ := filepath.Glob("../examples/*.tsv")
	if len(files) == 0 {
		t.Fatal("no examples")
	}
	skipped := 0
	defer func() { t.Logf("%d of %d examples compared", len(files)-skipped, len(files)) }()
	for _, f := range files {
		p, err := BuildFile(f)
		if err != nil {
			skipped++
			continue // needs something this check does not set up
		}
		want, err := p.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		c := &BuildCache{Dir: t.TempDir(), Max: DefaultCacheMax}
		for i, wantHit := range []bool{false, true} {
			got, hit := cached(t, c, f, false, BuildOptions{})
			if hit != wantHit || !bytes.Equal(got, want) {
				t.Errorf("%s run %d: hit %v, identical %v", f, i, hit, bytes.Equal(got, want))
			}
		}
	}
}

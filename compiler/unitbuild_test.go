package compiler

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// unitModule is module k of a chain: a generic class, an interface and a class
// that implements it, a generic function and a function that calls the
// previous module's.
func unitModule(k int, body int) string {
	var b strings.Builder
	if k > 0 {
		fmt.Fprintf(&b, "import { f%d, Box%d } from \"./m%d\"\n", k-1, k-1, k-1)
	}
	fmt.Fprintf(&b, "export class Box%d<T> { constructor(public v: T) {} get(): T { return this.v } }\n", k)
	fmt.Fprintf(&b, "export interface Shape%d { area(): number }\n", k)
	fmt.Fprintf(&b, "export class Sq%d implements Shape%d { area(): number { return %d } }\n", k, k, k)
	fmt.Fprintf(&b, "export function id%d<T>(x: T): T { return x }\n", k)
	if k > 0 {
		fmt.Fprintf(&b, "export function f%d(): number { const b = new Box%d<number>(1); return %d + f%d() + b.get() + new Sq%d().area() + id%d(0) }\n", k, k-1, body, k-1, k, k)
	} else {
		fmt.Fprintf(&b, "export function f%d(): number { return %d + new Sq%d().area() + id%d(0) + new Box%d<number>(1).get() }\n", k, body, k, k, k)
	}
	return b.String()
}

// unitProject writes a chain of n modules and a main that uses the last.
func unitProject(t *testing.T, n int) (dir, main string) {
	t.Helper()
	dir = t.TempDir()
	for k := 0; k < n; k++ {
		put(t, dir, fmt.Sprintf("m%d.tsv", k), unitModule(k, k))
	}
	main = put(t, dir, "main.tsv", fmt.Sprintf("import { f%d } from \"./m%d\"\nconsole.log(f%d())\n", n-1, n-1, n-1))
	return dir, main
}

// unitsOn asks for the unit pipeline for every program of a test.
func unitsOn(t *testing.T) {
	t.Helper()
	t.Setenv("TSV_UNIT_CACHE", "on")
	old := unitMinModules
	unitMinModules = 2
	t.Cleanup(func() { unitMinModules = old })
}

// ubuild is a build through the cache that says what the unit pipeline did.
func ubuild(t *testing.T, c *BuildCache, entry string) ([]byte, *UnitStats, bool) {
	t.Helper()
	var tm Timings
	r, err := c.Build(entry, false, BuildOptions{Timings: &tm})
	if err != nil {
		t.Fatal(err)
	}
	return r.Image, tm.Units, r.Hit
}

// coldImage is the image of a fresh build of the same sources, no cache.
func coldImage(t *testing.T, entry string) []byte {
	t.Helper()
	p, err := BuildUncached(entry, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := vm.Verify(p); err != nil {
		t.Fatalf("the program does not verify: %v", err)
	}
	b, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func wantStats(t *testing.T, what string, st *UnitStats, compiled, rounds int) {
	t.Helper()
	if st == nil || st.Fallback != "" || st.Compiled != compiled || st.Rounds != rounds || st.Reused != st.Modules-compiled {
		t.Errorf("%s: %+v, want %d compiled in %d rounds", what, st, compiled, rounds)
	}
}

func TestUnitBuildScenarios(t *testing.T) {
	unitsOn(t)
	const n = 6
	dir, main := unitProject(t, n)
	c := newCache(t, dir)
	same := func(what string, img []byte) {
		t.Helper()
		if cold := coldImage(t, main); !bytes.Equal(img, cold) {
			t.Errorf("%s: the image differs from a fresh cold build (%d vs %d bytes)", what, len(img), len(cold))
		}
	}

	img, st, hit := ubuild(t, c, main)
	if hit {
		t.Fatal("cold build was a hit")
	}
	wantStats(t, "cold", st, n+1, 1)
	same("cold", img)

	if _, _, hit := ubuild(t, c, main); !hit {
		t.Error("an unchanged program is not the stage 54 hit")
	}

	// A change of a body: one unit.
	put(t, dir, "m2.tsv", unitModule(2, 102))
	img, st, _ = ubuild(t, c, main)
	wantStats(t, "body edit", st, 1, 1)
	if !st.Fast {
		t.Error("a body edit was not a fast build")
	}
	same("body edit", img)

	// A change of an interface: its dependents.
	put(t, dir, "m2.tsv", unitModule(2, 102)+"export function extra2(): number { return 1 }\n")
	img, st, _ = ubuild(t, c, main)
	wantStats(t, "interface edit", st, 5, 2)
	if !st.Fast {
		t.Error("an interface edit was not a fast build")
	}
	same("interface edit", img)

	// A new import is a full load, and the same answer.
	put(t, dir, "m3.tsv", "import { id0 } from \"./m0\"\n"+unitModule(3, 3)+"export const z: number = id0(1)\n")
	img, st, _ = ubuild(t, c, main)
	if st.Fast || st.Fallback != "" {
		t.Errorf("an edit that adds an import: %+v", st)
	}
	same("new import", img)
	put(t, dir, "m3.tsv", unitModule(3, 3))
	ubuild(t, c, main)

	// A new body again: only that module.
	put(t, dir, "m4.tsv", unitModule(4, 104)+"export function extra2(): number { return 1 }\n")
	_, st, _ = ubuild(t, c, main)
	if st.Compiled > 3 {
		t.Errorf("an edit of m4 compiled %d modules", st.Compiled)
	}
	put(t, dir, "m4.tsv", unitModule(4, 4))
	img, _, _ = ubuild(t, c, main)
	same("restored", img)

	// A tampered unit is rebuilt.
	put(t, dir, "main.tsv", fmt.Sprintf("import { f%d } from \"./m%d\"\nconsole.log(f%d() + 1)\n", n-1, n-1, n-1))
	files, _ := filepath.Glob(filepath.Join(c.Dir, "units", "*.unit"))
	if len(files) == 0 {
		t.Fatal("no units stored")
	}
	for _, f := range files[:len(files)/2] {
		data, _ := os.ReadFile(f)
		data[len(data)/2] ^= 0xff
		os.WriteFile(f, data, 0o600)
	}
	img, st, _ = ubuild(t, c, main)
	if st.Fallback != "" {
		t.Errorf("tampered units made the build whole: %s", st.Fallback)
	}
	same("tampered", img)
}

func TestUnitBuildResolution(t *testing.T) {
	unitsOn(t)
	dir, main := unitProject(t, 4)
	put(t, dir, "tsv.config.json", `{"compilerOptions": {"baseUrl": ".", "paths": {"@x": ["m3.tsv"]}}}`)
	put(t, dir, "main.tsv", "import { f3 } from \"@x\"\nconsole.log(f3())\n")
	c := newCache(t, dir)
	a, _, _ := ubuild(t, c, main)
	if !bytes.Equal(a, coldImage(t, main)) {
		t.Fatal("cold differs")
	}
	// The alias points elsewhere.
	put(t, dir, "m3b.tsv", unitModule(3, 33))
	put(t, dir, "tsv.config.json", `{"compilerOptions": {"baseUrl": ".", "paths": {"@x": ["m3b.tsv"]}}}`)
	b, _, hit := ubuild(t, c, main)
	if hit || bytes.Equal(a, b) || !bytes.Equal(b, coldImage(t, main)) {
		t.Errorf("a changed alias: hit=%v, same image=%v", hit, bytes.Equal(a, b))
	}
	// A file that shadows what a probe found missing.
	put(t, dir, "tsv.config.json", `{}`)
	put(t, dir, "ext/index.tsv", "export const x: number = 1\n")
	put(t, dir, "main.tsv", "import { x } from \"./ext\"\nimport { f3 } from \"./m3\"\nconsole.log(f3() + x)\n")
	a, _, _ = ubuild(t, c, main)
	put(t, dir, "ext.tsv", "export const x: number = 2\n")
	b, _, _ = ubuild(t, c, main)
	if bytes.Equal(a, b) || !bytes.Equal(b, coldImage(t, main)) {
		t.Errorf("a new file did not take over the import (same image: %v)", bytes.Equal(a, b))
	}
	// A deleted module is an error, as in the whole build.
	os.Remove(filepath.Join(dir, "ext.tsv"))
	os.Remove(filepath.Join(dir, "ext", "index.tsv"))
	_, err := c.Build(main, false, BuildOptions{})
	_, want := BuildFile(main)
	if err == nil || want == nil || err.Error() != want.Error() {
		t.Errorf("deleted module: %v, whole build: %v", err, want)
	}
	// The autoImport list.
	put(t, dir, "main.tsv", "console.log(1)\n")
	put(t, dir, "auto/a.tsv", "console.log(\"a\")\n")
	put(t, dir, "tsv.package.json", `{"tsv": {"autoImport": {"include": ["auto/*.tsv"]}}}`)
	a, _, _ = ubuild(t, c, main)
	put(t, dir, "tsv.package.json", `{"tsv": {"autoImport": {"include": []}}}`)
	b, _, _ = ubuild(t, c, main)
	if bytes.Equal(a, b) || !bytes.Equal(b, coldImage(t, main)) {
		t.Errorf("autoImport list: same image %v", bytes.Equal(a, b))
	}
}

func TestUnitBuildErrorsAndFallbacks(t *testing.T) {
	unitsOn(t)
	dir, main := unitProject(t, 4)
	c := newCache(t, dir)
	ubuild(t, c, main)
	// A type error: the message is the whole build's.
	put(t, dir, "m2.tsv", unitModule(2, 2)+"export const bad: number = \"x\"\n")
	_, err := c.Build(main, false, BuildOptions{})
	_, want := BuildFile(main)
	if err == nil || want == nil || err.Error() != want.Error() {
		t.Errorf("type error: %v, whole build: %v", err, want)
	}
	put(t, dir, "m2.tsv", unitModule(2, 2))
	// Dependency injection: whole program, with the reason.
	put(t, dir, "di.tsv", "import { injectable } from \"tsv:di\"\n@injectable() export class S { x = 1 }\n")
	put(t, dir, "main.tsv", "import { S } from \"./di\"\nimport { f3 } from \"./m3\"\nconsole.log(f3(), new S().x)\n")
	var tm Timings
	r, err := c.Build(main, false, BuildOptions{Timings: &tm})
	if err != nil {
		t.Fatal(err)
	}
	if tm.Units == nil || !strings.Contains(tm.Units.Fallback, "dependency injection") {
		t.Errorf("DI program: %+v", tm.Units)
	}
	p, err := BuildFile(main)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := p.Marshal(); !bytes.Equal(b, r.Image) {
		t.Error("the whole-program fallback differs from BuildFile")
	}
	// A program too small for units.
	small := t.TempDir()
	m := put(t, small, "main.tsv", "console.log(1)\n")
	tm = Timings{}
	if _, err := newCache(t, small).Build(m, false, BuildOptions{Timings: &tm}); err != nil {
		t.Fatal(err)
	}
	if tm.Units == nil || !strings.Contains(tm.Units.Fallback, "modules") {
		t.Errorf("small program: %+v", tm.Units)
	}
}

func TestUnitBuildCompiledLibrary(t *testing.T) {
	unitsOn(t)
	lib := t.TempDir()
	put(t, lib, "lib.tsv", "export function g(): number { return 7 }\n")
	r, err := BuildLibrary(filepath.Join(lib, "lib.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	dir, main := unitProject(t, 3)
	if _, _, err := WriteLibrary(r, filepath.Join(dir, "lib"+LibSuffix)); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "main.tsv", "import { g } from \"./lib.tsvl\"\nimport { f2 } from \"./m2\"\nconsole.log(g() + f2())\n")
	var tm Timings
	if _, err := newCache(t, dir).Build(main, false, BuildOptions{Timings: &tm}); err != nil {
		t.Fatal(err)
	}
	if tm.Units == nil || !strings.Contains(tm.Units.Fallback, "compiled library") {
		t.Errorf("a .tsvl importer: %+v", tm.Units)
	}
}

// TestUnitConcurrentRounds: the standard unit is compiled while the user's
// round is (go test -race).
func TestUnitConcurrentRounds(t *testing.T) {
	mods, err := LoadProgram("../examples/modules/main.tsv", osRead)
	if err != nil {
		t.Fatal(err)
	}
	keys, errs, async := stdPart(mods)
	done := make(chan error, 1)
	go func() {
		_, err := compileStdUnit(keys, errs, async)
		done <- err
	}()
	if _, err := compileRound(mods, async); err != nil {
		t.Error(err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestUnitCacheCleanAndOff(t *testing.T) {
	unitsOn(t)
	dir, main := unitProject(t, 4)
	c := newCache(t, dir)
	ubuild(t, c, main)
	if files, _ := filepath.Glob(filepath.Join(c.Dir, "units", "*")); len(files) == 0 {
		t.Fatal("no units stored")
	}
	if _, _, err := c.Clean(); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"units", "index"} {
		if files, _ := filepath.Glob(filepath.Join(c.Dir, sub, "*")); len(files) != 0 {
			t.Errorf("clean left %d files in %s/", len(files), sub)
		}
	}
	t.Setenv("TSV_UNIT_CACHE", "off")
	if _, st, _ := ubuild(t, c, main); st != nil {
		t.Errorf("TSV_UNIT_CACHE=off built from units: %+v", st)
	}
}

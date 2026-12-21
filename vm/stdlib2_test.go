package vm_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// runHost compiles src and runs it with a virtual clock and the given host,
// so no test depends on the real clock, time zone or environment.
func runHost(t *testing.T, src string, h *vm.Host) (string, error) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "t.tsv")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := compiler.BuildFile(file)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var out, errOut strings.Builder
	err = vm.RunWith(p, &out, &errOut, vm.Options{Clock: vm.NewVirtualClock(), Host: h})
	return out.String(), err
}

func expect(t *testing.T, src, want string) {
	t.Helper()
	got, err := runHost(t, src, &vm.Host{})
	if err != nil {
		t.Fatalf("%v\noutput: %s", err, got)
	}
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// Map and Set follow JavaScript: SameValueZero keys, insertion order that
// survives delete and re-set, identity for objects.
func TestMapAndSetSemantics(t *testing.T) {
	expect(t, `
const m = new Map<number, string>()
m.set(NaN, "nan")
m.set(0, "zero")
console.log(m.get(NaN), m.get(-0), m.size)
m.set(-0, "negzero")
console.log(m.size, m.get(0), m.keys())

const o = new Map<string, number>([["a", 1], ["b", 2], ["c", 3]])
o.delete("b")
o.set("b", 9)
o.set("a", 10)
console.log(o.keys(), o.values(), o.size)

class Key { id: number = 0 }
const k1 = new Key()
const k2 = new Key()
const byRef = new Map<Key, string>()
byRef.set(k1, "one")
console.log(byRef.get(k1), byRef.get(k2), byRef.has(k2))

const s = new Set<string>(["x", "y", "x"])
console.log(s.size, s.has("y"), s.delete("y"), s.delete("y"), s.values())
s.clear()
console.log(s.size)
const big = new Map<number, number>()
for (let i = 0; i < 2000; i++) { big.set(i, i * 2) }
for (let i = 0; i < 2000; i += 2) { big.delete(i) }
console.log(big.size, big.get(1999), big.get(1000), big.keys()[0])
let sum = 0
for (const e of big) { sum += e[1] }
console.log(sum)
`, "nan zero 2\n2 negzero [ NaN, 0 ]\n[ 'a', 'c', 'b' ] [ 10, 3, 9 ] 3\none null false\n2 true true false [ 'x' ]\n0\n1000 3998 null 1\n2000000\n")
}

func TestJSONRoundTripAndErrors(t *testing.T) {
	expect(t, `
interface P { name: string; ages: number[]; tag: "a" | "b" | null; at: [number, number] }
const p = JSON.parse<P>('{"name":"é\\n","ages":[1,2.5,-0],"tag":null,"at":[1,2],"extra":1}')
console.log(p.name === "é\n", p.ages, p.tag, p.at)
console.log(JSON.stringify(p))
console.log(JSON.stringify(JSON.parse(JSON.stringify(p))) === JSON.stringify(p))
for (const bad of ['{"name":1,"ages":[],"tag":null,"at":[1,2]}', '{"name":"x","ages":[1,"z"],"tag":null,"at":[1,2]}',
  '{"name":"x","ages":[],"tag":"c","at":[1,2]}', '{"name":"x","ages":[],"tag":null,"at":[1]}', '{"name":"x"}', '[1]']) {
  try { JSON.parse<P>(bad) } catch (e) { console.log(e.name, e.message) }
}
for (const bad of ['{"a":}', '', '[1,]', '{"a":1', "nul", '"\\u12"']) {
  try { JSON.parse(bad) } catch (e) { console.log(e.name, e.message) }
}
console.log(JSON.stringify(["a", null]), JSON.stringify("a\"b\\c"), JSON.stringify(1e21), JSON.stringify(NaN))
console.log(JSON.stringify({ a: 1, b: [1, 2] }, null, "--"))
`, "true [ 1, 2.5, -0 ] null [ 1, 2 ]\n"+
		`{"name":"é\n","ages":[1,2.5,0],"tag":null,"at":[1,2]}`+"\n"+
		"true\n"+
		"TypeError $.name: expected string, found number\n"+
		"TypeError $.ages[1]: expected number, found string\n"+
		"TypeError $.tag: expected \"a\" | \"b\" | null, found string\n"+
		"TypeError $.at: expected an array of 2 elements, found 1\n"+
		"TypeError $.ages: missing field\n"+
		"TypeError $: expected object, found array\n"+
		"SyntaxError Unexpected token } in JSON at position 5\n"+
		"SyntaxError Unexpected end of JSON input\n"+
		"SyntaxError Unexpected token ] in JSON at position 3\n"+
		"SyntaxError Unexpected end of JSON input\n"+
		"SyntaxError Unexpected token n in JSON at position 0\n"+
		"SyntaxError Bad Unicode escape in JSON at position 3\n"+
		"[\"a\",null] \"a\\\"b\\\\c\" 1e+21 null\n"+
		"{\n--\"a\": 1,\n--\"b\": [\n----1,\n----2\n--]\n}\n")
}

func TestJSONParseRefusesAClassWithPrivateFields(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "t.tsv")
	os.WriteFile(file, []byte("class P { x: number = 0\n private y: number = 1 }\nJSON.parse<P>('{}')\n"), 0o644)
	_, err := compiler.BuildFile(file)
	if err == nil || !strings.Contains(err.Error(), "t.tsv:3:12: JSON.parse<P>: P.y is private: a class is built from JSON without its constructor") {
		t.Errorf("got %v", err)
	}
}

// Date reads the injected clock, and works in UTC whatever TZ says.
func TestDateWithInjectedClock(t *testing.T) {
	h := &vm.Host{Now: func() float64 { return 1700000000123 }}
	got, err := runHost(t, `
const n = new Date()
console.log(n.getTime(), Date.now(), n.toISOString())
const d = new Date("2024-12-31T23:59:59.999Z")
d.setUTCMilliseconds(1000)
console.log(d.toISOString(), d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate(), d.getUTCDay())
d.setUTCMonth(13)
console.log(d.toISOString())
const bad = new Date("not a date")
console.log(bad.getTime(), bad.toString(), bad.toJSON(), Number.isNaN(bad.getUTCFullYear()))
try { bad.toISOString() } catch (e) { console.log(e.name, e.message) }
console.log(new Date(5).getTime(), new Date(8.64e15 + 1).getTime())
`, h)
	want := "1700000000123 1700000000123 2023-11-14T22:13:20.123Z\n" +
		"2025-01-01T00:00:00.000Z 2025 0 1 3\n2026-02-01T00:00:00.000Z\n" +
		"NaN Invalid Date null true\nRangeError Date.iso: Invalid time value\n5 NaN\n"
	if err != nil || got != want {
		t.Errorf("err %v\n got %q\nwant %q", err, got, want)
	}
}

func TestProcessWithInjectedHost(t *testing.T) {
	h := &vm.Host{Args: []string{"prog.tsv", "x"}, Cwd: "/work", Perms: vm.Permissions{Env: []string{"PORT"}},
		Env: func(n string) (string, bool) {
			return map[string]string{"PORT": "80", "HOME": "/h"}[n], n == "PORT" || n == "HOME"
		}}
	got, err := runHost(t, `
console.log(process.argv, process.cwd(), process.env.get("PORT"))
try { process.env.get("HOME") } catch (e) { console.log(e.name, e.message) }
`, h)
	want := "[ 'prog.tsv', 'x' ] /work 80\nPermissionDenied env access to \"HOME\" denied; run with --allow-env=HOME\n"
	if err != nil || got != want {
		t.Errorf("err %v\n got %q\nwant %q", err, got, want)
	}
}

func TestProcessExitIsAnErrorTheCLIUnwraps(t *testing.T) {
	got, err := runHost(t, "console.log(\"a\")\nprocess.exit(4)\nconsole.log(\"b\")\n", &vm.Host{})
	exit, ok := err.(*vm.ExitError)
	if !ok || exit.Code != 4 || got != "a\n" {
		t.Errorf("err %v out %q", err, got)
	}
}

func TestPathPosix(t *testing.T) {
	expect(t, `
import path from "tsv:path"
console.log(path.join("a", "", "../b", "c/"), path.join(), path.normalize("/a//b/../c/."), path.normalize("../../x"))
console.log(path.dirname("/a/b/"), path.dirname("a"), path.dirname("/a"), path.basename("/a/b.txt"), path.basename("/a/b.txt", ".txt"))
console.log(path.extname(".bashrc"), path.extname("a.tar.gz"), path.extname("a."), path.isAbsolute("/x"), path.isAbsolute("x"))
console.log(path.relative("/a/b/c", "/a/d"), path.relative("/a", "/a"), path.resolve("/a/b", "../c", "d"), path.sep)
`, "b/c/ . /a/c ../../x\n/a . / b.txt b\n  .gz . true false\n"[0:0]+"b/c/ . /a/c ../../x\n/a . / b.txt b\n .gz . true false\n../../d  /a/c/d /\n")
}

// fs works in a temp dir; the async variant lets a timer fire while the file
// is read, and a rejected read keeps its Node code.
func TestFsSyncAndAsync(t *testing.T) {
	dir := t.TempDir()
	h := &vm.Host{Perms: vm.AllowAll()}
	got, err := runHost(t, `
import { readFileSync, writeFileSync, appendFileSync, existsSync, mkdirSync, readdirSync, rmSync, statSync } from "tsv:fs"
import { readFile, writeFile, readdir } from "tsv:fs/promises"
const d = "`+dir+`/x/y"
mkdirSync(d, { recursive: true })
writeFileSync(d + "/a.txt", "one")
appendFileSync(d + "/a.txt", "two")
console.log(readFileSync(d + "/a.txt", "utf8"), readFileSync(d + "/a.txt").length, existsSync(d), readdirSync(d), statSync(d + "/a.txt").isFile(), statSync(d).size > 0)
try { readFileSync(d + "/none") } catch (e) { if (e instanceof FsError) { console.log(e.code, e.name) } }
try { mkdirSync(d) } catch (e) { if (e instanceof FsError) { console.log(e.code) } }
async function sibling(): Promise<void> {
  console.log("sibling runs")
  await Promise.resolve(1)
  console.log("sibling again")
}
async function main(): Promise<void> {
  setTimeout(() => console.log("timer"), 1)
  sibling()
  await writeFile(d + "/b.txt", "async")
  console.log(await readFile(d + "/b.txt", "utf8"), await readFile(d + "/b.txt"), await readdir(d))
  try { await readFile(d + "/zz") } catch (e) { if (e instanceof FsError) { console.log("rejected", e.code) } }
}
main()
rmSync(d + "/a.txt")
rmSync(d + "/missing", { force: true })
console.log("sync done", existsSync(d + "/a.txt"))
`, h)
	want := "onetwo 6 true [ 'a.txt' ] true true\nENOENT FsError\nEEXIST\nsibling runs\nsync done false\nsibling again\nasync <Buffer 61 73 79 6e 63> [ 'b.txt' ]\nrejected ENOENT\ntimer\n"
	if err != nil || got != want {
		t.Errorf("err %v\n got %q\nwant %q", err, got, want)
	}
}

func TestPermissionScopes(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "data"), 0o755)
	os.MkdirAll(filepath.Join(dir, "database"), 0o755)
	os.WriteFile(filepath.Join(dir, "data/a"), []byte("ok"), 0o644)
	os.WriteFile(filepath.Join(dir, "database/b"), []byte("no"), 0o644)
	src := `import { readFileSync } from "tsv:fs"
console.log(readFileSync("` + dir + `/data/a", "utf8"))
try { readFileSync("` + dir + `/database/b") } catch (e) { console.log(e.message) }
try { readFileSync("` + dir + `/data/../database/b") } catch (e) { console.log("dotdot denied") }
`
	h := &vm.Host{Perms: vm.Permissions{Read: []string{dir + "/data"}}}
	got, err := runHost(t, src, h)
	want := "ok\nread access to \"" + dir + "/database/b\" denied; run with --allow-read=" + dir + "/database/b\ndotdot denied\n"
	if err != nil || got != want {
		t.Errorf("err %v\n got %q\nwant %q", err, got, want)
	}
	if _, err := runHost(t, src, &vm.Host{}); err == nil || !strings.Contains(err.Error(), "read access to") {
		t.Errorf("no grant should deny, got %v", err)
	}
}

// TestJSONOfMapAndSetIsEmptyObject: a Map or Set has no own enumerable
// properties in JS, so JSON.stringify gives {} instead of its private fields.
// A user class that happens to be called Map is serialized normally.
func TestJSONOfMapAndSetIsEmptyObject(t *testing.T) {
	for src, want := range map[string]string{
		"const m = new Map<string, number>()\nm.set(\"k\", 1)\nconsole.log(JSON.stringify(m), JSON.stringify({ s: new Set<number>([1]) }))": "{} {\"s\":{}}\n",
		"class Map { a = 1 }\nconsole.log(JSON.stringify(new Map()))":                                                                       "{\"a\":1}\n",
	} {
		got, err := runHost(t, src, &vm.Host{})
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if got != want {
			t.Errorf("%s\n got %q\nwant %q", src, got, want)
		}
	}
}

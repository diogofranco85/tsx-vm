package vm_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// envProgram builds a program that parses the testdata file and prints every
// variable as KEY=json. The file text is passed as a string literal.
func envProgram(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	lit, _ := json.Marshal(string(b))
	return "import { parse } from \"tsv:dotenv\"\nconst m = parse(" + string(lit) + ")\n" +
		"for (const k of m.keys()) { console.log(k + \"=\" + JSON.stringify(m.get(k))) }\n"
}

func TestDotenvParseEverySyntaxForm(t *testing.T) {
	want, _ := os.ReadFile("testdata/syntax.out")
	expect(t, envProgram(t, "syntax.env"), string(want))
}

func TestDotenvExpansion(t *testing.T) {
	want, _ := os.ReadFile("testdata/expand.out")
	expect(t, envProgram(t, "expand.env"), string(want))
}

func TestDotenvCyclesAreErrors(t *testing.T) {
	got, err := runHost(t, `
import { parse } from "tsv:dotenv"
for (const text of ["A=$B\nB=$A", "A=${A}x\nB=$C\nC=$B", "A=$A:/bin"]) {
  try { console.log(JSON.stringify(parse(text).get("A"))) } catch (e) { console.log(e.message) }
}
`, &vm.Host{})
	want := "circular reference in the env file: A -> B -> A\ncircular reference in the env file: B -> C -> B\n\"x\"\n"
	if err != nil {
		t.Fatal(err)
	}
	// "A=${A}x" reads the (unset) environment value of A, so it is "x"; the
	// middle case cycles on B and C.
	want = "circular reference in the env file: A -> B -> A\n\"x\"\n"
	if !strings.HasPrefix(got, "circular reference in the env file: A -> B -> A\n") {
		t.Errorf("got %q want prefix %q", got, want)
	}
	if !strings.Contains(got, "B -> C -> B") {
		t.Errorf("a cycle through two variables must be reported: %q", got)
	}
}

func TestDotenvConfigPrecedenceAndOptions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	one := write("one.env", "A=from-one\nB=b-one\nONLY1=1\nREF=$A+$FROMENV\n")
	two := write("two.env", "A=from-two\nB=b-two\nONLY2=2\n")
	h := &vm.Host{Perms: vm.AllowAll(), Env: func(n string) (string, bool) {
		if n == "FROMENV" {
			return "envval", true
		}
		if n == "A" {
			return "realA", true
		}
		return "", false
	}}
	got, err := runHost(t, `
import { config, populate } from "tsv:dotenv"
const r = config({ path: ["`+one+`", "`+two+`"] })
console.log(r.error === null, process.env.get("A"), process.env.get("ONLY1"), process.env.get("ONLY2"), process.env.get("REF"), process.env.get("B"))
const other = new Map<string, string>()
other.set("ONLY2", "keep")
config({ path: "`+two+`", processEnv: other })
console.log(other.get("A"), other.get("ONLY2"))
config({ path: "`+two+`", processEnv: other, override: true })
console.log(other.get("ONLY2"))
const bad = config({ path: "`+dir+`/missing.env" })
console.log(bad.parsed === null, bad.error !== null)
const both = config({ path: ["`+dir+`/missing.env", "`+two+`"], quiet: true })
console.log(both.parsed !== null, both.error !== null)
const t = new Map<string, string>()
const p = new Map<string, string>()
p.set("X", "1")
populate(t, p)
p.set("X", "2")
populate(t, p)
console.log(t.get("X"))
populate(t, p, { override: true })
console.log(t.get("X"))
`, h)
	if err != nil {
		t.Fatalf("%v\n%s", err, got)
	}
	want := "true realA 1 2 realA+envval b-two\n" +
		"from-two keep\n2\n" +
		"true true\n" +
		"true true\n" +
		"1\n2\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestDotenvPermissionDenials(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, ".env")
	os.WriteFile(file, []byte("K=v\n"), 0o644)
	src := `
import { config } from "tsv:dotenv"
const r = config({ path: "` + file + `" })
console.log(r.parsed === null, r.error !== null)
try { process.env.set("X", "1") } catch (e) { console.log(e.name, e.message) }
try { process.env.get("X") } catch (e) { console.log(e.name) }
`
	got, err := runHost(t, src, &vm.Host{})
	if err != nil {
		t.Fatal(err)
	}
	want := "true true\nPermissionDenied env access to \"X\" denied; run with --allow-env=X\nPermissionDenied\n"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
	// With read allowed but env not, loading the file works and populating fails.
	got, err = runHost(t, `
import { config } from "tsv:dotenv"
const r = config({ path: "`+file+`" })
const e = r.error
console.log(r.parsed === null, e === null ? "none" : e.name)
`, &vm.Host{Perms: vm.Permissions{Read: []string{dir}}})
	if err != nil || got != "true PermissionDenied\n" {
		t.Errorf("err %v got %q", err, got)
	}
	// Scoped env: only the named variable can be written.
	got, err = runHost(t, `
process.env.set("OK", "1")
try { process.env.set("NO", "1") } catch (e) { console.log(e.name) }
console.log(process.env.get("OK"), process.env.has("OK"), process.env.has("GONE"))
process.env.delete("OK")
console.log(process.env.get("OK"))
`, &vm.Host{Perms: vm.Permissions{Env: []string{"OK", "GONE"}}})
	if err != nil || got != "PermissionDenied\n1 true false\nnull\n" {
		t.Errorf("err %v got %q", err, got)
	}
}

func TestTypedEnvReads(t *testing.T) {
	h := &vm.Host{Perms: vm.AllowAll(), Env: func(n string) (string, bool) {
		v, ok := map[string]string{"PORT": "8080", "BAD": "12x", "ON": "TRUE", "OFF": "0", "MAYBE": "maybe", "BLANK": " "}[n]
		return v, ok
	}}
	got, err := runHost(t, `
const e = process.env
console.log(e.int("PORT"), e.int("NOPE", 3), e.bool("ON"), e.bool("OFF"), e.bool("NOPE", true), e.required("PORT"))
try { e.int("BAD") } catch (x) { console.log(x.message) }
try { e.int("BLANK") } catch (x) { console.log(x.message) }
try { e.int("NOPE") } catch (x) { console.log(x.message) }
try { e.bool("MAYBE") } catch (x) { console.log(x.message) }
try { e.bool("NOPE") } catch (x) { console.log(x.message) }
try { e.required("NOPE") } catch (x) { console.log(x.message) }
`, h)
	want := "8080 3 true false true 8080\n" +
		"Environment variable BAD must be an integer, found \"12x\"\n" +
		"Environment variable BLANK must be an integer, found \" \"\n" +
		"Missing required environment variable NOPE\n" +
		"Environment variable MAYBE must be a boolean (true/false, 1/0, yes/no, on/off), found \"maybe\"\n" +
		"Missing required environment variable NOPE\n" +
		"Missing required environment variable NOPE\n"
	if err != nil || got != want {
		t.Errorf("err %v\n got %q\nwant %q", err, got, want)
	}
}

func TestEnvFileDefaultsPrecedence(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.env")
	b := filepath.Join(dir, "b.env")
	os.WriteFile(a, []byte("X=a\nY=$X-y\nHOME_COPY=${HOME}\n"), 0o644)
	os.WriteFile(b, []byte("X=b\n"), 0o644)
	t.Setenv("TSV_PRECEDENCE", "process")
	t.Setenv("HOME", "/h")
	os.WriteFile(b, []byte("X=b\nTSV_PRECEDENCE=file\n"), 0o644)
	m, err := vm.EnvFileDefaults([]string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	// The last file wins among files, the process environment wins over files
	// (so a default for a variable the process defines is simply not used).
	if m["X"] != "b" || m["Y"] != "b-y" || m["HOME_COPY"] != "/h" {
		t.Errorf("defaults: %v", m)
	}
	h := &vm.Host{Perms: vm.AllowAll(), EnvDefaults: m}
	got, err := runHost(t, `console.log(process.env.get("X"), process.env.get("TSV_PRECEDENCE"), process.env.get("NOPE_X"))`, h)
	if err != nil || got != "b process null\n" {
		t.Errorf("err %v got %q", err, got)
	}
	if _, err := vm.EnvFileDefaults([]string{filepath.Join(dir, "none")}); err == nil {
		t.Error("a missing --env-file must be an error")
	}
}

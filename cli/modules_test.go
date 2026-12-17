package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// project writes files into a temp dir and returns it.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runIn(t *testing.T, _ string, args ...string) (string, string, int) {
	t.Helper()
	return tsv(t, args...)
}

func TestModuleErrors(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		entry string
		want  string
	}{
		{"cycle", map[string]string{
			"a.tsv":     "import { b } from \"./b.tsv\"\nexport const a = 1\n",
			"b.tsv":     "import { c } from \"./sub/c.tsv\"\nexport const b = 2\n",
			"sub/c.tsv": "import { a } from \"../a.tsv\"\nexport const c = 3\n",
		}, "a.tsv", "sub/c.tsv:1:19: import cycle: a.tsv -> b.tsv -> sub/c.tsv -> a.tsv"},
		{"missing extension", map[string]string{"m.tsv": "import { x } from \"./b\"\n"}, "m.tsv",
			"m.tsv:1:19: cannot find module \"./b\" (tried b.tsv, b.tsvl, b/index.tsv, b/index.tsvl)"},
		{"missing file", map[string]string{"m.tsv": "import { x } from \"./nope.tsv\"\n"}, "m.tsv",
			"m.tsv:1:19: cannot find module \"./nope.tsv\" (tried nope.tsv)"},
		{"internal elsewhere", map[string]string{
			"sub/lib.tsv": "export internal function secret(): number { return 1 }\n",
			"m.tsv":       "import { secret } from \"./sub/lib.tsv\"\n",
		}, "m.tsv", "m.tsv:1:10: \"secret\" is 'internal' to the directory of sub/lib.tsv: an internal export can only be imported by files in the same directory"},
		{"unknown export", map[string]string{
			"lib.tsv": "export const a = 1\n", "m.tsv": "import { zz } from \"./lib.tsv\"\n",
		}, "m.tsv", "m.tsv:1:10: module \"./lib.tsv\" has no export \"zz\""},
		{"assign to import", map[string]string{
			"lib.tsv": "export let a = 1\n", "m.tsv": "import { a } from \"./lib.tsv\"\na = 2\n",
		}, "m.tsv", "m.tsv:2:1: cannot assign to \"a\": it is imported from another module, and imported bindings are read-only"},
		{"error in an imported file", map[string]string{
			"lib.tsv": "export const a: number = \"x\"\n", "m.tsv": "import { a } from \"./lib.tsv\"\n",
		}, "m.tsv", "lib.tsv:1:26: cannot assign a value of type string to \"a\" of type number"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := project(t, c.files)
			_, stderr, code := runIn(t, dir, "run", filepath.Join(dir, c.entry))
			if code == 0 || strings.TrimSpace(stderr) != c.want {
				t.Errorf("exit %d\n got %q\nwant %q", code, strings.TrimSpace(stderr), c.want)
			}
		})
	}
}

func TestInternalFromTheSameDirectory(t *testing.T) {
	dir := project(t, map[string]string{
		"sub/lib.tsv": "export internal function secret(): number { return 41 }\n",
		"sub/m.tsv":   "import { secret } from \"./lib.tsv\"\nconsole.log(secret() + 1)\n",
	})
	if out, stderr, code := runIn(t, dir, "run", filepath.Join(dir, "sub/m.tsv")); code != 0 || out != "42\n" {
		t.Errorf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestModuleInitOrderNamesAndTraces(t *testing.T) {
	dir := project(t, map[string]string{
		"main.tsv": `import { boom } from "./lib.tsv"
import { x as ax } from "./a.tsv"
import { x as bx } from "./b.tsv"
const x = "main"
console.log(x, ax, bx, ax)
boom()
`,
		"lib.tsv": "console.log(\"lib\")\nexport function boom(): void {\n  throw new Error(\"bad\")\n}\n",
		"a.tsv":   "console.log(\"a\")\nexport const x = \"a\"\n",
		"b.tsv":   "console.log(\"b\")\nexport const x = \"b\"\n",
	})
	out, stderr, code := runIn(t, dir, "run", filepath.Join(dir, "main.tsv"))
	if want := "lib\na\nb\nmain a b a\n"; out != want || code != 1 {
		t.Errorf("exit %d out %q want %q", code, out, want)
	}
	if want := "Uncaught Error: bad\n    at boom (lib.tsv:3)\n    at <module> (main.tsv:6)\n"; stderr != want {
		t.Errorf("trace %q want %q", stderr, want)
	}
}

func TestDefaultNamespaceAndReExports(t *testing.T) {
	dir := project(t, map[string]string{
		"main.tsv": `import fn, { K } from "./all.tsv"
import { double } from "./all.tsv"
import { total } from "./re.tsv"
console.log(fn(2), K, double(4), total)
`,
		"all.tsv": "export { double } from \"./d.tsv\"\nexport const K = 5\nexport default function twice(n: number): number { return n * 2 }\n",
		"d.tsv":   "export function double(n: number): number { return n * 2 }\nexport const K = 1\n",
		"re.tsv":  "export { total } from \"./c.tsv\"\n",
		"c.tsv":   "export const total = 7\n",
	})
	if out, stderr, code := runIn(t, dir, "run", filepath.Join(dir, "main.tsv")); code != 0 || out != "4 5 8 7\n" {
		t.Errorf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestBuildAndDisasmFollowImports(t *testing.T) {
	dir := project(t, map[string]string{
		"main.tsv": "import { f } from \"./lib.tsv\"\nconsole.log(f())\n",
		"lib.tsv":  "export function f(): number { return 7 }\n",
	})
	img := filepath.Join(dir, "out.tsvc")
	if _, stderr, code := runIn(t, dir, "build", filepath.Join(dir, "main.tsv"), "-o", img); code != 0 {
		t.Fatalf("build: %s", stderr)
	}
	if out, _, code := runIn(t, dir, "run", img); code != 0 || out != "7\n" {
		t.Errorf("run image: %q", out)
	}
	dis, _, _ := runIn(t, dir, "disasm", img)
	for _, want := range []string{"files:", "main.tsv", "lib.tsv", "file=lib.tsv"} {
		if !strings.Contains(dis, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, dis)
		}
	}
}

func TestRunModulesExample(t *testing.T) {
	want := strings.Join([]string{
		"lib initialized", "sums initialized", "development",
		`{"level":30,"time":T,"msg":"main starts"}`,
		`{"level":30,"time":T,"msg":"hello modules"}`,
		`{"level":20,"time":T,"msg":"shape"}`,
		"process Process { argv: [ 'examples/modules/main.tsv' ], env: Env { TSV_ENV: 'development' }, platform: 'linux' }",
		"buffer Uint8Array(3) [ 1, 2, 3 ]",
	}, "\n") + "\n"
	out := runOK(t, "run", "--allow-env=TSV_ENV", "--env-file=examples/modules/.env", "examples/modules/main.tsv")
	if got := regexp.MustCompile(`"time":\d+`).ReplaceAllString(out, `"time":T`); got != want {
		t.Errorf("modules example:\n got %q\nwant %q", got, want)
	}
}

func TestRunStdlibExample(t *testing.T) {
	want := strings.Join([]string{
		"apple 4", "pear 6", "-1 2 true", "3 [ 3, 1, 2 ]", "7 a null",
		`{"id":7,"lines":[{"sku":"a","qty":2}],"note":null}`,
		"TypeError: $.lines[0].qty: expected number, found string",
		"2024-02-29T12:30:00.000Z 4 2024-03-01T12:30:00.000Z",
		"/srv/data/a.txt .pdf", "posix 1",
	}, "\n") + "\n"
	if got := runOK(t, "run", "examples/stdlib.tsv"); got != want {
		t.Errorf("stdlib example:\n got %q\nwant %q", got, want)
	}
}

func TestPermissions(t *testing.T) {
	dir := project(t, map[string]string{"data/a.txt": "hi", "other/s.txt": "secret"})
	src := `import { readFileSync, writeFileSync } from "tsv:fs"
try { console.log(readFileSync("` + dir + `/data/a.txt", "utf8")) } catch (e) { console.log(e.message) }
try { readFileSync("` + dir + `/other/s.txt") } catch (e) { console.log(e.name + ": " + e.message) }
try { writeFileSync("` + dir + `/data/new.txt", "x") } catch (e) { console.log(e.message) }
try { console.log(process.env.get("TSV_TEST_VAR")) } catch (e) { console.log(e.message) }
`
	file := filepath.Join(dir, "t.tsv")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		out, stderr, code := tsv(t, append(append([]string{"run"}, args...), file)...)
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		return out
	}
	other, newf := dir+"/other/s.txt", dir+"/data/new.txt"
	want := "hi\nPermissionDenied: read access to \"" + other + "\" denied; run with --allow-read=" + other + "\n" +
		"write access to \"" + newf + "\" denied; run with --allow-write=" + newf + "\n" +
		"env access to \"TSV_TEST_VAR\" denied; run with --allow-env=TSV_TEST_VAR\n"
	if got := run("--allow-read=" + dir + "/data"); got != want {
		t.Errorf("denied:\n got %q\nwant %q", got, want)
	}
	// Scoped grants: write only under data, env only the one name.
	got := run("--allow-read", "--allow-write="+dir+"/data", "--allow-env=TSV_TEST_VAR")
	if strings.Contains(got, "denied") || !strings.HasPrefix(got, "hi\nsecret") && !strings.Contains(got, "hi\n") {
		t.Errorf("granted run:\n%s", got)
	}
	if got := run("--allow-all"); strings.Contains(got, "denied") {
		t.Errorf("--allow-all still denied:\n%s", got)
	}
	// A sibling directory sharing a prefix is not inside the scope.
	if got := run("--allow-read=" + dir + "/dat"); !strings.Contains(got, "denied") {
		t.Errorf("--allow-read=dat must not cover data:\n%s", got)
	}
}

// TestPermissionsDoNotFollowSymlinksOut: a link inside a granted directory
// that points outside it is judged by its target, so it neither reads nor
// overwrites the file outside the scope.
func TestPermissionsDoNotFollowSymlinksOut(t *testing.T) {
	dir := project(t, map[string]string{"secret.txt": "SECRET", "data/ok.txt": "ok"})
	if err := os.Symlink("../secret.txt", filepath.Join(dir, "data", "link.txt")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	link := dir + "/data/link.txt"
	src := `import { readFileSync, writeFileSync } from "tsv:fs"
try { console.log(readFileSync("` + link + `")) } catch (e) { console.log(e.name) }
try { writeFileSync("` + link + `", "PWNED") } catch (e) { console.log(e.name) }
console.log(readFileSync("` + dir + `/data/ok.txt", "utf8"))
writeFileSync("` + dir + `/data/new.txt", "n")
console.log("wrote")
`
	file := filepath.Join(dir, "t.tsv")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, stderr, code := tsv(t, "run", "--allow-read="+dir+"/data", "--allow-write="+dir+"/data", file)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if want := "PermissionDenied\nPermissionDenied\nok\nwrote\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "secret.txt")); string(b) != "SECRET" {
		t.Errorf("the file outside the scope was overwritten: %q", b)
	}
}

// TestPermissionsCatchDanglingLinks: a link to a file that does not exist yet
// would create that file at its target, so a write through it is judged by
// the target too. Links that stay inside the grant still work.
func TestPermissionsCatchDanglingLinks(t *testing.T) {
	dir := project(t, map[string]string{"data/sub/.keep": ""})
	out := filepath.Join(dir, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(out, "pwned.txt"), filepath.Join(dir, "data", "dang")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := os.Symlink("sub", filepath.Join(dir, "data", "rel")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop2", filepath.Join(dir, "data", "loop1")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop1", filepath.Join(dir, "data", "loop2")); err != nil {
		t.Fatal(err)
	}
	d := dir + "/data"
	src := `import { writeFileSync, appendFileSync } from "tsv:fs"
import { writeFile } from "tsv:fs/promises"
try { writeFileSync("` + d + `/dang", "x") } catch (e) { console.log(e.name) }
try { appendFileSync("` + d + `/dang", "x") } catch (e) { console.log(e.name) }
try { await writeFile("` + d + `/dang", "x") } catch (e) { console.log(e.name) }
try { writeFileSync("` + d + `/loop1", "x") } catch (e) { console.log(e.name) }
writeFileSync("` + d + `/rel/inside.txt", "ok")
console.log("inside")
`
	file := filepath.Join(dir, "t.tsv")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := tsv(t, "run", "--allow-write="+d, file)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if want := "PermissionDenied\nPermissionDenied\nPermissionDenied\nPermissionDenied\ninside\n"; stdout != want {
		t.Errorf("got %q, want %q", stdout, want)
	}
	if _, err := os.Stat(filepath.Join(out, "pwned.txt")); err == nil {
		t.Error("a write through a dangling link created a file outside the grant")
	}
}

func TestRunAliasesExample(t *testing.T) {
	want := "hello aliases\n7 squared is 49\n"
	if got := runOK(t, "run", "examples/aliases/main.tsv"); got != want {
		t.Errorf("aliases example:\n got %q\nwant %q", got, want)
	}
	// Every command shares the resolver.
	runOK(t, "disasm", "examples/aliases/main.tsv")
	out := t.TempDir() + "/a.tsvc"
	runOK(t, "build", "examples/aliases/main.tsv", "-o", out)
	if got := runOK(t, "run", out); got != want {
		t.Errorf("aliases example from bytecode: %q", got)
	}
}

func TestPackageCommandUsage(t *testing.T) {
	for args, want := range map[string]string{
		"add -x":       "usage: tsv add <module>[@<version>]",
		"why":          "usage: tsv why <module>",
		"list x":       "usage: tsv list",
		"prune extra":  "usage: tsv prune",
		"remove":       "usage: tsv remove <module>",
		"update -x":    "usage: tsv update",
		"install -x y": "usage: tsv add",
		"vendor x":     "usage: tsv vendor",
	} {
		_, stderr, code := tsv(t, strings.Fields(args)...)
		if code == 0 || !strings.Contains(stderr, want) {
			t.Errorf("tsv %s: code %d, stderr %q", args, code, stderr)
		}
	}
}

func TestPackageCommandsOffline(t *testing.T) {
	dir := project(t, map[string]string{"tsv.package.json": `{ "name": "app" }`})
	run := func(args ...string) (string, string, int) {
		cmd := exec.Command(tsvBinary, args...)
		cmd.Dir = dir
		var out, errb strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errb
		code := 0
		if err := cmd.Run(); err != nil {
			code = err.(*exec.ExitError).ExitCode()
		}
		return out.String(), errb.String(), code
	}
	for _, old := range []string{"get", "tidy", "mod"} {
		if _, e, c := run(old); c != 2 || !strings.Contains(e, "renamed") {
			t.Errorf("tsv %s: code %d, stderr %q", old, c, e)
		}
	}
	for _, args := range [][]string{{"install"}, {"i", "--frozen"}, {"list"}, {"ls"}, {"prune"}, {"update"}, {"up"}} {
		if o, e, c := run(args...); c != 0 || o != "" {
			t.Errorf("tsv %v: %q %q %d", args, o, e, c)
		}
	}
	for _, args := range [][]string{{"remove", "github.com/u/x"}, {"rm", "github.com/u/x"}, {"un", "github.com/u/x"}, {"update", "github.com/u/x"}} {
		if _, e, c := run(args...); c != 1 || !strings.Contains(e, "is not a dependency") {
			t.Errorf("tsv %v: %q %d", args, e, c)
		}
	}
	if _, e, c := run("why", "github.com/u/x"); c != 1 || !strings.Contains(e, "is not required") {
		t.Errorf("why: %q %d", e, c)
	}
}

func TestManifestEnvFiles(t *testing.T) {
	dir := project(t, map[string]string{
		"tsv.package.json": `{ "tsv": { "envFiles": [".env"] } }`,
		".env":             "GREETING=hi\n",
		"m.tsv":            "console.log(process.env.get(\"GREETING\"))\n",
	})
	stdout, stderr, code := tsv(t, "run", "--allow-env", dir+"/m.tsv")
	if code != 0 || stdout != "hi\n" {
		t.Errorf("manifest envFiles: %q %q %d", stdout, stderr, code)
	}
}

func TestExtensionlessImportAndStdDefault(t *testing.T) {
	dir := project(t, map[string]string{
		"main.tsv":      "import path from \"tsv:path\"\nimport { k } from \"./lib\"\nimport { d } from \"./pkg\"\nconsole.log(path.join(\"a\", \"b\"), k, d)\n",
		"lib.tsv":       "export const k = 1\n",
		"pkg/index.tsv": "export const d = 2\n",
	})
	if out, stderr, code := runIn(t, dir, "run", "--verify", filepath.Join(dir, "main.tsv")); code != 0 || out != "a/b 1 2\n" {
		t.Errorf("exit %d out %q err %q", code, out, stderr)
	}
}

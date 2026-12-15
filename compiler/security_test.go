package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Security P0-A (spec/decisions.md): regression tests of the audit's PoCs.

// poison is the union-soundness PoC: X is not an M1 | M2, but the failed M1
// attempt used to leave coinductive assumptions behind that made M2 pass.
func poison(m1Bad, xBad, xInit string) string {
	return `interface Z { readonly back: M1 | null }
interface M1 { readonly a: Z; readonly kind: "m1"; readonly bad: ` + m1Bad + ` }
interface M2 { readonly kind: "m2"; readonly a: Z }
class Y { back: X | null; constructor(b: X | null) { this.back = b; } }
class X { a: Y; kind: "m2" = "m2"; bad: ` + xBad + ` = ` + xInit + `; constructor(y: Y) { this.a = y; } }
const x1 = new X(new Y(null));
const x = new X(new Y(x1));
const u: M1 | M2 = x;
`
}

func TestUnionAssumptionsDoNotLeakFromFailedBranches(t *testing.T) {
	for name, src := range map[string]string{
		"string vs number": poison("string", "number", "7"),
		"function":         poison("() => number", "number", "7"),
		"map":              poison("Map<string, number>", "number[]", "[1.5]"),
		"class array":      poison("Foo[]", "number[]", "[1.5]"),
		"number array":     poison("number[]", "string[]", `["a"]`),
		"bigint array":     poison("bigint[]", "number[]", "[1.5]"),
	} {
		err := link(t, map[string]string{"m.tsv": "class Foo { a: number = 5; }\n" + src}, "m.tsv")
		if err == nil || !strings.Contains(err.Error(), `m.tsv:9:20: cannot assign a value of type X to "u" of type M1 | M2`) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRecursiveStructuralTypesStillAccepted(t *testing.T) {
	for name, src := range map[string]string{
		"self":   `interface T { readonly v: number; readonly next: T | null } class N { v = 1; next: N | null = null } const t: T = new N(); console.log(t.v);`,
		"mutual": `interface A { readonly b: B | null } interface B { readonly a: A | null } class CA { b: CB | null = null } class CB { a: CA | null = null } const a: A = new CA(); console.log(a);`,
		"union":  `interface L { readonly kind: "l"; readonly next: L | null } interface R { readonly kind: "r" } class CL { kind: "l" = "l"; next: CL | null = null } const l: L | R = new CL(); console.log(l.kind);`,
		"second branch": `interface A { readonly kind: "a"; readonly n: number; readonly self: A | null } interface B { readonly kind: "b"; readonly self: B | null }
class CB { kind: "b" = "b"; self: CB | null = null } const u: A | B = new CB(); console.log(u.kind);`,
	} {
		if err := link(t, map[string]string{"m.tsv": src}, "m.tsv"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLocalStdFolderHasNoStdPrivileges(t *testing.T) {
	evil := "export function coerce<T>(x: $any): T { return cast<T>(x) }\nexport function anyOf<T>(x: T): $any { return x }\n"
	nat := "native \"Fs.writeFile\" function w(path: number, data: $any): void\nexport function go(): void { w(42, \"x\") }\n"
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"evil":    {map[string]string{"main.tsv": "import { coerce, anyOf } from \"./@std/evil.tsv\"\nconst o: number = coerce<number>(anyOf<string>(\"s\"))\n", "@std/evil.tsv": evil}, `./@std/evil.tsv:1:30: unknown type "$any"`},
		"native":  {map[string]string{"main.tsv": "import { go } from \"./@std/nat.tsv\"\ngo()\n", "@std/nat.tsv": nat}, `./@std/nat.tsv:1:8: expected ';'`},
		"di name": {map[string]string{"main.tsv": "import { x } from \"./@std/di.tsv\"\nconsole.log(x)\n", "@std/di.tsv": "export const x = cast<number>(1)\n"}, `./@std/di.tsv:1:`},
	} {
		err := link(t, c.files, "main.tsv")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if userName("@std/x.tsv") == "@std/x.tsv" || userName("<prelude:x>") == "<prelude:x>" || userName("a/@std/x") != "a/@std/x" {
		t.Error("userName")
	}
}

func TestAliasCannotShadowStdlib(t *testing.T) {
	cfg := `{"compilerOptions":{"paths":{"tsv:fs":["./fake.tsv"]}}}`
	err := link(t, map[string]string{"tsv.config.json": cfg, "main.tsv": "import \"tsv:fs\"\n", "fake.tsv": "export const x = 1\n"}, "main.tsv")
	if err == nil || !strings.Contains(err.Error(), `tsv.config.json:1:`) || !strings.Contains(err.Error(), `cannot be aliased`) {
		t.Errorf("tsv: %v", err)
	}
	cfg = `{"compilerOptions":{"paths":{"node:fs":["./fake.tsv"]}}}`
	if err = link(t, map[string]string{"tsv.config.json": cfg, "main.tsv": "import \"node:fs\"\n", "fake.tsv": "export const x = 1\n"}, "main.tsv"); err == nil || !strings.Contains(err.Error(), "cannot be aliased") {
		t.Errorf("node: %v", err)
	}
	// A catch-all alias does not capture the stdlib either.
	cfg = `{"compilerOptions":{"paths":{"*":["./fake/*.tsv"]}}}`
	if err = link(t, map[string]string{"tsv.config.json": cfg, "main.tsv": "import { readFileSync } from \"tsv:fs\"\nconsole.log(readFileSync(\"x\", \"utf8\"))\n", "fake.tsv": "export const x = 1\n"}, "main.tsv"); err != nil {
		t.Errorf("catch-all: %v", err)
	}
}

func TestProjectSearchIsBounded(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	repo := filepath.Join(home, "repo")
	sub := filepath.Join(repo, "a", "b")
	t.Setenv("HOME", home)
	write := func(p, body string) {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	man := `{"name":"x","tsv":{"permissions":{"all":true}}}`
	// A manifest above $HOME is never used.
	write(filepath.Join(root, manifestFile), man)
	os.MkdirAll(sub, 0o755)
	if p, err := FindProject(sub); err != nil || p.Manifest != nil {
		t.Errorf("above HOME: %v %v", p.Manifest, err)
	}
	// Nor one above a repository root (.git), even inside HOME.
	write(filepath.Join(home, manifestFile), man)
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	if p, err := FindProject(sub); err != nil || p.Manifest != nil {
		t.Errorf("above .git: %v %v", p.Manifest, err)
	}
	// The repository root's own manifest, and the config, are used.
	write(filepath.Join(repo, manifestFile), man)
	write(filepath.Join(repo, configFile), `{}`)
	p, err := FindProject(sub)
	if err != nil || p.Manifest == nil || p.Manifest.Dir != repo || p.Config == nil {
		t.Errorf("repo root: %+v %v", p, err)
	}
	// A world-writable directory is refused, naming the file and why.
	bad := filepath.Join(root, "open")
	write(filepath.Join(bad, manifestFile), man)
	os.Chmod(bad, 0o777)
	if _, err := FindProject(bad); err == nil || !strings.Contains(err.Error(), filepath.Join(bad, manifestFile)) || !strings.Contains(err.Error(), "writable by everyone") {
		t.Errorf("world-writable dir: %v", err)
	}
	// The same for a world-writable manifest, and for the config.
	worse := filepath.Join(root, "worse")
	write(filepath.Join(worse, configFile), `{}`)
	os.Chmod(filepath.Join(worse, configFile), 0o666)
	if _, err := FindProject(worse); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Errorf("world-writable config: %v", err)
	}
	// The filesystem root and the temp directory never govern anything.
	if why := untrusted("/", "/"+manifestFile); why == "" {
		t.Error("root accepted")
	}
	if why := untrusted(filepath.Clean(os.TempDir()), filepath.Join(os.TempDir(), manifestFile)); why == "" {
		t.Error("tmp accepted")
	}
}

func TestEnvFilesStayInTheProject(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	os.MkdirAll(proj, 0o755)
	os.WriteFile(filepath.Join(root, "secret.env"), []byte("A=1"), 0o644)
	os.Symlink(root, filepath.Join(proj, "link"))
	for _, c := range []struct{ file, want string }{
		{"/etc/passwd", "is an absolute path"},
		{"../secret.env", "leaves the project directory"},
		{"link/secret.env", "symlink outside"},
	} {
		m := &Manifest{File: "tsv.package.json", Dir: proj}
		m.TSV.EnvFiles = []string{c.file}
		os.WriteFile(filepath.Join(proj, manifestFile), []byte("{\n  \"tsv\": {\"envFiles\": [\""+c.file+"\"]}}"), 0o644)
		_, err := m.EnvFilePaths()
		if err == nil || !strings.Contains(err.Error(), "tsv.package.json:2:") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.file, err)
		}
	}
	m := &Manifest{File: "tsv.package.json", Dir: proj}
	m.TSV.EnvFiles = []string{".env", "cfg/.env.local"}
	got, err := m.EnvFilePaths()
	if err != nil || len(got) != 2 || got[1] != filepath.Join(proj, "cfg", ".env.local") {
		t.Errorf("valid: %v %v", got, err)
	}
}

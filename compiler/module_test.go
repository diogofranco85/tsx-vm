package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func link(t *testing.T, files map[string]string, entry string) error {
	t.Helper()
	dir := t.TempDir()
	for n, b := range files {
		p := filepath.Join(dir, n)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := BuildFile(filepath.Join(dir, entry))
	return err
}

func TestModuleDiagnosticsNameTheRightFile(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"parse error in an import", map[string]string{"m.tsv": "import { a } from \"./l.tsv\"\n", "l.tsv": "export const a = (\n"},
			"l.tsv:2:1: expected an expression, found end of file"},
		{"duplicate export", map[string]string{"m.tsv": "import { a } from \"./l.tsv\"\n", "l.tsv": "const a = 1\nexport { a }\nexport { a }\n"},
			"l.tsv:3:10: duplicate export \"a\" (first exported at line 2)"},
		{"export of nothing", map[string]string{"m.tsv": "import { a } from \"./l.tsv\"\n", "l.tsv": "export { nope }\n"},
			"l.tsv:1:10: cannot export \"nope\": it is not declared in this file"},
		{"import clashes with a declaration", map[string]string{"m.tsv": "import { a } from \"./l.tsv\"\nconst a = 2\n", "l.tsv": "export const a = 1\n"},
			"m.tsv:1:10: \"a\" is already declared in this file"},
		{"default missing", map[string]string{"m.tsv": "import d from \"./l.tsv\"\n", "l.tsv": "export const a = 1\n"},
			"m.tsv:1:15: module \"./l.tsv\" has no default export"},
		{"import in a block", map[string]string{"m.tsv": "if (true) {\n  import { a } from \"./l.tsv\"\n}\n"},
			"m.tsv:2:3: 'import' is only allowed at the top level of a file"},
		{"remote path", map[string]string{"m.tsv": "import { a } from \"https://x.dev/a.tsv\"\n"},
			"m.tsv:1:19: cannot import \"https://x.dev/a.tsv\": it is not a relative path ('./x.tsv'), an alias of tsv.config.json, a remote package (github.com/user/repo) or a standard module (tsv:fs, tsv:fs/promises, tsv:path, tsv:process, tsv:buffer, tsv:crypto, tsv:url, tsv:json, tsv:querystring, tsv:util, tsv:os, tsv:child_process, tsv:cluster, tsv:dotenv, tsv:logger, tsv:net, tsv:http, tsv:http/core, tsv:decorators, tsv:di, tsv:context, tsv:flow, tsv:iter, tsv:events, tsv:test, tsv:test/di, tsv:test/http, tsv:regex, tsv:tdbc, tsv:tdbc/core, tsv:tdbc/sqlite)"},
		{"type used as a value", map[string]string{"m.tsv": "import { T } from \"./l.tsv\"\nconst x = T\n", "l.tsv": "export interface T { a: number }\n"},
			"m.tsv:2:11: undefined variable \"T\""},
		{"export star", map[string]string{"m.tsv": "import { x } from \"./star.tsv\"\n", "star.tsv": "\nexport * from \"./a.tsv\"\n", "a.tsv": "export const x = \"a\"\n"},
			"star.tsv:2:15: 'export * from' does not exist in this language; list the names: export { a, b } from './a.tsv' (`tsv fix` rewrites it)"},
		{"import star of a user module", map[string]string{"m.tsv": "import * as ns from \"./a.tsv\"\n", "a.tsv": "export const x = 1\n"},
			"m.tsv:1:1: 'import * as' does not exist in this language; import the names you use: import { a, b } from './a.tsv' (`tsv fix` rewrites it)"},
		{"import star of a std module", map[string]string{"m.tsv": "\nimport * as p from \"tsv:path\"\n"},
			"m.tsv:2:1: 'import * as' does not exist in this language; use the default import of the module: import p from 'tsv:path' (`tsv fix` rewrites it)"},
		// An internal declaration stays internal under every name its file exports it as.
		{"internal re-exported under another name", map[string]string{
			"m.tsv":       "import { pub } from \"./sub/lib.tsv\"\n",
			"sub/lib.tsv": "export internal function secret(): number { return 1 }\nexport { secret as pub }\n"},
			"m.tsv:1:10: \"pub\" is 'internal' to the directory of sub/lib.tsv: an internal export can only be imported by files in the same directory"},
		{"internal re-exported as default", map[string]string{
			"m.tsv":       "import d from \"./sub/lib.tsv\"\n",
			"sub/lib.tsv": "export internal function secret(): number { return 1 }\nexport { secret as default }\n"},
			"m.tsv:1:1: \"default\" is 'internal' to the directory of sub/lib.tsv: an internal export can only be imported by files in the same directory"},
		{"std default namespace", map[string]string{"m.tsv": "import path from \"tsv:path\"\nconsole.log(path.sep)\n"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := link(t, c.files, "m.tsv")
			if c.want == "" {
				if err != nil {
					t.Error(err)
				}
				return
			}
			if err == nil || err.Error() != c.want {
				t.Errorf("got  %v\nwant %s", err, c.want)
			}
		})
	}
}

func TestSameNameInTwoModulesIsAllowed(t *testing.T) {
	err := link(t, map[string]string{
		"m.tsv": "import { f as fa } from \"./a.tsv\"\nimport { f as fb } from \"./b.tsv\"\nconst x = 1\nconsole.log(fa(), fb(), x)\n",
		"a.tsv": "const x = 1\nclass K { n: number = 1 }\nexport function f(): number { return x + new K().n }\n",
		"b.tsv": "const x = 20\nclass K { n: number = 2 }\nexport function f(): number { return x + new K().n }\n",
	}, "m.tsv")
	if err != nil {
		t.Fatal(err)
	}
}

func TestStdlibNamesAreGlobalsAndUserNamesWin(t *testing.T) {
	if err := link(t, map[string]string{"m.tsv": "class Map { n: number = 1 }\nconsole.log(new Map().n)\n"}, "m.tsv"); err != nil {
		t.Fatalf("a user class named Map must shadow the global: %v", err)
	}
	if err := link(t, map[string]string{"m.tsv": "const m = new Map<string, number>()\nm.set(1, 2)\n"}, "m.tsv"); err == nil ||
		!strings.Contains(err.Error(), "m.tsv:2:7: argument 1 of \"set\" expects string, found number") {
		t.Errorf("got %v", err)
	}
}

func TestStdModulesLoadWithAndWithoutNodePrefix(t *testing.T) {
	for _, spec := range []string{"fs", "node:fs", "path", "node:path", "fs/promises", "node:fs/promises"} {
		src := "import m from \"" + spec + "\"\n"
		if err := link(t, map[string]string{"m.tsv": src}, "m.tsv"); err != nil {
			t.Errorf("%s: %v", spec, err)
		}
	}
}

func TestNativeDeclarationsAreForTheLibraryOnly(t *testing.T) {
	err := link(t, map[string]string{"m.tsv": "native \"Fs.readFile\" function r(p: string): string;\n"}, "m.tsv")
	if err == nil {
		t.Fatal("a user file must not declare natives")
	}
}

// An exported alias is resolved with its own module's names, so it may use
// interfaces its module does not export.
func TestExportedAliasUsesItsModulesPrivateTypes(t *testing.T) {
	err := link(t, map[string]string{
		"m.tsv": "import { U } from \"./a.tsv\"\nconst u: U = { kind: \"a\" }\nconsole.log(u.kind)\n",
		"a.tsv": "interface A { kind: \"a\" }\ninterface B { kind: \"b\" }\nexport type U = A | B\n",
	}, "m.tsv")
	if err != nil {
		t.Fatal(err)
	}
}

// Two modules may each declare an interface or alias of the same name.
func TestSameNamedPrivateTypesDoNotCollide(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"interface": {
			"m.tsv": "import { z } from \"./h.tsv\"\ninterface A { kind: string }\nconst w: A = { kind: \"x\" }\nconsole.log(w.kind, z)\n",
			"h.tsv": "interface A { other: number }\nexport const z = 1\n",
		},
		"alias": {
			"m.tsv": "import { U as DU } from \"./d.tsv\"\ntype U = DU\nconst u: U = null\nconsole.log(u)\n",
			"d.tsv": "export type U = number | null\n",
		},
	} {
		if err := link(t, files, "m.tsv"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A closure that assigns a name in one module must not cancel the narrowing
// of an unrelated variable of the same name in another.
func TestClosureAssignmentsDoNotLeakAcrossModules(t *testing.T) {
	files := map[string]string{
		"m.tsv":   "import { h } from \"./lib.tsv\"\nlet d = -1\nconst f = (): void => { d = 2 }\nh(() => { console.log(d) })\n",
		"lib.tsv": "export function h(d: (() => void) | null): void {\n  if (d !== null) { const k = (): void => { d() }; k() }\n}\n",
	}
	if err := link(t, files, "m.tsv"); err != nil {
		t.Fatal(err)
	}
	// Inside one module the closure still cancels the narrowing.
	own := map[string]string{"m.tsv": "let d: number | null = 1\nconst f = (): void => { d = null }\nif (d !== null) { f(); console.log(d + 1) }\n"}
	if err := link(t, own, "m.tsv"); err == nil || !strings.Contains(err.Error(), "possibly null") {
		t.Fatalf("want 'possibly null', got %v", err)
	}
}

func TestStdSpecifierForms(t *testing.T) {
	tsvOnly := []string{"json", "dotenv", "logger", "decorators", "di", "context", "flow", "iter", "test", "test/di", "test/http", "tdbc", "tdbc/core", "tdbc/sqlite"}
	node := []string{"fs", "fs/promises", "path", "process", "buffer", "crypto", "url", "net", "http"}
	for _, n := range append(append([]string{}, node...), tsvOnly...) {
		for _, spec := range []string{n, "tsv:" + n} {
			if err := link(t, map[string]string{"m.tsv": "import m from \"" + spec + "\"\n"}, "m.tsv"); err != nil {
				t.Errorf("%s: %v", spec, err)
			}
		}
	}
	for _, n := range node {
		if err := link(t, map[string]string{"m.tsv": "import m from \"node:" + n + "\"\n"}, "m.tsv"); err != nil {
			t.Errorf("node:%s: %v", n, err)
		}
	}
	for _, n := range tsvOnly {
		err := link(t, map[string]string{"m.tsv": "\nimport m from \"node:" + n + "\"\n"}, "m.tsv")
		want := "m.tsv:2:15: \"node:" + n + "\" is not a Node module; import \"tsv:" + n + "\""
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("node:%s: got %v, want %s", n, err, want)
		}
	}
	err := link(t, map[string]string{"m.tsv": "import m from \"tsv:nope\"\n"}, "m.tsv")
	if err == nil || !strings.Contains(err.Error(), "m.tsv:1:15: cannot import \"tsv:nope\": there is no standard module \"nope\"") {
		t.Errorf("got %v", err)
	}
}

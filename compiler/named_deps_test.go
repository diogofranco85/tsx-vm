package compiler

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func runDir(t *testing.T, dir string) (string, error) {
	t.Helper()
	prog, err := BuildFile(filepath.Join(dir, "m.tsv"))
	if err != nil {
		return "", err
	}
	var out strings.Builder
	err = vm.Run(prog, &out, io.Discard)
	return out.String(), err
}

func TestNamedDependencyManifestErrors(t *testing.T) {
	const a, b = `"github.com/u/a": "v1.0.0"`, `"github.com/u/b": "v1.0.0"`
	cases := []struct{ name, deps, want string }{
		{"at", `"@x": { ` + a + ` }`, `must not start with "@"`},
		{"dot", `".x": { ` + a + ` }`, `must not start with "."`},
		{"slash", `"/x": { ` + a + ` }`, `must not start with "/"`},
		{"tsv prefix", `"tsv:x": { ` + a + ` }`, `must not start with "tsv:"`},
		{"node prefix", `"node:x": { ` + a + ` }`, `must not start with "node:"`},
		{"upper", `"Foo/bar": { ` + a + ` }`, `lowercase`},
		{"three segments", `"a/b/c": { ` + a + ` }`, `"owner/name"`},
		{"stdlib", `"fs": { ` + a + ` }`, `is a standard module`},
		{"stdlib sub", `"http/core": { ` + a + ` }`, `is a standard module`},
		{"host-like", `"a.b/c": { ` + a + ` }`, `would look like a host`},
		{"two keys", `"o/a": { ` + a + `, ` + b + ` }`, `exactly one`},
		{"empty", `"o/a": {}`, `exactly one`},
		{"same name twice", `"o/a": { ` + a + ` }, "o/a": { ` + b + ` }`, ``},
		{"name is a module", `"github.com/u/b": { ` + a + ` }`, `"owner/name"`},
		{"two names one module", `"o/a": { ` + a + ` }, "o/c": { ` + a + ` }`, `is named both`},
		{"bad version", `"o/a": { "github.com/u/a": "latest" }`, `must be an exact semver tag`},
		{"bad module", `"o/a": { "react": "v1.0.0" }`, `is not a module path`},
	}
	for _, c := range cases {
		man := "{ \"tsv\": {\n \"dependencies\": { " + c.deps + " } } }"
		err := link(t, map[string]string{"tsv.package.json": man, "m.tsv": ""}, "m.tsv")
		if c.want == "" { // duplicate JSON key: the second wins, which is fine
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		} else if !strings.Contains(err.Error(), "tsv.package.json:2:") {
			t.Errorf("%s: no position: %v", c.name, err)
		}
	}
	// the same name in two sections for different modules
	man := "{ \"tsv\": {\n \"dependencies\": { \"o/a\": { " + a + " } },\n \"devDependencies\": { \"o/a\": { " + b + " } } } }"
	err := link(t, map[string]string{"tsv.package.json": man, "m.tsv": ""}, "m.tsv")
	if err == nil || !strings.Contains(err.Error(), `tsv.package.json:2:`) || !strings.Contains(err.Error(), `used for both`) {
		t.Errorf("same name in two sections: %v", err)
	}
	ok := `{ "tsv": { "dependencies": { "o/a": { ` + a + ` }, "plain": { ` + b + ` } } } }`
	if err := link(t, map[string]string{"tsv.package.json": ok, "m.tsv": ""}, "m.tsv"); err != nil {
		t.Errorf("valid names: %v", err)
	}
}

func TestNamedDependencyBothFormsOneModule(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/pg", "v0.1.0", map[string]string{
		"tsv.package.json": `{ "name": "owner/pg", "type": "library", "version": "0.1.0" }`,
		"index.tsv":        "console.log(\"init\")\nexport const v = 1\nexport function reg(): string { return \"reg\" }\n",
		"sub/x.tsv":        "export const x = 2\n",
	})
	dir := t.TempDir()
	manifestFull(t, dir, "")
	writeTree(t, dir, map[string]string{"m.tsv": `import { v } from "owner/pg"
import { v as w } from "github.com/u/pg"
import { x } from "owner/pg/sub/x"
console.log(v + w + x)
`})
	got, note, err := AddWith(dir, "github.com/u/pg", "v0.1.0", SecDeps, AddOptions{})
	if err != nil || got != "github.com/u/pg@v0.1.0" || !strings.Contains(note, "named owner/pg") {
		t.Fatalf("add: %q %q %v", got, note, err)
	}
	man, _ := os.ReadFile(filepath.Join(dir, "tsv.package.json"))
	if !strings.Contains(string(man), `"owner/pg": {`) || !strings.Contains(string(man), `"github.com/u/pg": "v0.1.0"`) {
		t.Fatalf("manifest: %s", man)
	}
	out, err := runDir(t, dir)
	if err != nil || out != "init\n4\n" {
		t.Fatalf("run: %q %v", out, err)
	}
	// the default import is the namespace of the package
	writeTree(t, dir, map[string]string{"m.tsv": `import pg from "owner/pg"
console.log(pg.reg(), pg.v)
`})
	if out, err = runDir(t, dir); err != nil || out != "init\nreg 1\n" {
		t.Fatalf("namespace default: %q %v", out, err)
	}
	// install and vendor read the named manifest back
	if _, err := Install(dir, true, false); err != nil {
		t.Fatal(err)
	}
	// remove by name, both forms accepted
	if err := Remove(dir, []string{"owner/pg"}); err != nil {
		t.Fatal(err)
	}
	man, _ = os.ReadFile(filepath.Join(dir, "tsv.package.json"))
	if strings.Contains(string(man), "pg") {
		t.Errorf("not removed: %s", man)
	}
}

func TestAddNaming(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/pg", "v0.1.0", map[string]string{"tsv.package.json": `{ "name": "owner/pg" }`, "index.tsv": "export const v = 1\n"})
	publish(t, hub, "u/other", "v1.0.0", map[string]string{"tsv.package.json": `{ "name": "owner/pg" }`, "index.tsv": "export const o = 1\n"})
	publish(t, hub, "u/plain", "v1.0.0", map[string]string{"index.tsv": "export const p = 1\n"})
	dir := t.TempDir()
	manifestFull(t, dir, "")
	// --no-name keeps the plain form
	if _, note, err := AddWith(dir, "github.com/u/pg", "v0.1.0", SecDeps, AddOptions{NoName: true}); err != nil || note != "" {
		t.Fatalf("no-name: %q %v", note, err)
	}
	if err := Remove(dir, []string{"github.com/u/pg"}); err != nil {
		t.Fatal(err)
	}
	// URLs, with the note; auto name
	for i, arg := range []string{"https://github.com/u/pg", "https://github.com/u/pg.git", "git@github.com:u/pg.git"} {
		_, note, err := AddWith(dir, arg, "v0.1.0", SecDeps, AddOptions{})
		if err != nil || !strings.Contains(note, "using github.com/u/pg from "+arg) || (i == 0) != strings.Contains(note, "named owner/pg") {
			t.Errorf("%s: %q %v", arg, note, err)
		}
	}
	// a name taken by another module is an error suggesting --name
	_, _, err := AddWith(dir, "github.com/u/other", "v1.0.0", SecDeps, AddOptions{})
	wantErr(t, err, "use --name")
	if _, _, err := AddWith(dir, "github.com/u/other", "v1.0.0", SecDeps, AddOptions{Name: "owner/pg"}); err == nil {
		t.Error("explicit name taken accepted")
	}
	if _, note, err := AddWith(dir, "github.com/u/other", "v1.0.0", SecDeps, AddOptions{Name: "me/other"}); err != nil || !strings.Contains(note, "me/other") {
		t.Errorf("--name: %q %v", note, err)
	}
	if _, _, err := AddWith(dir, "github.com/u/plain", "v1.0.0", SecDeps, AddOptions{Name: "Bad"}); err == nil {
		t.Error("bad --name accepted")
	}
	// other schemes are refused
	_, _, err = AddWith(dir, "http://github.com/u/pg", "", SecDeps, AddOptions{})
	wantErr(t, err, "expected host/owner/repo")
	wantErr(t, err, "drop the https:// prefix")
	// update by name
	if _, err := UpdateDeps(dir, []string{"me/other"}); err != nil {
		t.Error(err)
	}
	// remove by module path drops the name too
	if err := Remove(dir, []string{"github.com/u/other"}); err != nil {
		t.Fatal(err)
	}
	man, _ := os.ReadFile(filepath.Join(dir, "tsv.package.json"))
	if strings.Contains(string(man), "me/other") || !strings.Contains(string(man), `"owner/pg": {`) {
		t.Errorf("manifest: %s", man)
	}
}

func TestNamedPeerAndPackageNames(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/b", "v1.0.0", map[string]string{"index.tsv": "export const b = 5\n"})
	// the package's own names resolve against its own manifest
	publish(t, hub, "u/a", "v1.0.0", map[string]string{
		"tsv.package.json": `{ "tsv": { "dependencies": { "bee": { "github.com/u/b": "v1.0.0" } } } }`,
		"index.tsv":        "import { b } from \"bee\"\nexport const a = b + 1\n",
	})
	dir := t.TempDir()
	manifestFull(t, dir, `"dependencies": { "github.com/u/a": "v1.0.0" }`)
	writeTree(t, dir, map[string]string{"m.tsv": "import { a } from \"github.com/u/a\"\nconsole.log(a)\n"})
	if _, err := Install(dir, false, false); err != nil {
		t.Fatal(err)
	}
	if out, err := runDir(t, dir); err != nil || out != "6\n" {
		t.Fatalf("package names: %q %v", out, err)
	}
	// the root does not see the package's names
	writeTree(t, dir, map[string]string{"m.tsv": "import { b } from \"bee\"\n"})
	_, err := runDir(t, dir)
	wantErr(t, err, "cannot import")

	// peers in the named form
	peer := t.TempDir()
	manifestFull(t, peer, `"dependencies": { "github.com/u/b": "v1.0.0" },
 "peerDependencies": { "bp": { "github.com/u/b": ">=1 <2" } }`)
	writeTree(t, peer, map[string]string{"m.tsv": "import { b } from \"bp\"\nconsole.log(b)\n"})
	if _, err := Install(peer, false, false); err != nil {
		t.Fatal(err)
	}
	if out, err := runDir(t, peer); err != nil || out != "5\n" {
		t.Fatalf("named peer: %q %v", out, err)
	}
}

func TestNamedResolutionPrecedence(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/pg", "v0.1.0", map[string]string{"index.tsv": "export const v = 1\n"})
	dir := t.TempDir()
	manifestFull(t, dir, `"dependencies": { "owner/pg": { "github.com/u/pg": "v0.1.0" } }`)
	writeTree(t, dir, map[string]string{
		"tsv.config.json": `{ "compilerOptions": { "paths": { "owner/*": ["lib/*"] } } }`,
		"lib/pg.tsv":      "export const v = 100\n",
		"m.tsv":           "import { v } from \"owner/pg\"\nconsole.log(v)\n",
	})
	if _, err := Install(dir, false, false); err != nil {
		t.Fatal(err)
	}
	if out, err := runDir(t, dir); err != nil || out != "100\n" { // the alias beats the name
		t.Fatalf("alias: %q %v", out, err)
	}
	os.Remove(filepath.Join(dir, "tsv.config.json"))
	if out, err := runDir(t, dir); err != nil || out != "1\n" {
		t.Fatalf("name: %q %v", out, err)
	}
	// a standard module name wins over any dependency
	if err := link(t, map[string]string{"tsv.package.json": `{ "tsv": { "dependencies": { "github.com/u/pg": "v0.1.0" } } }`,
		"m.tsv": "import { join } from \"path\"\nconsole.log(join(\"a\", \"b\"))\n"}, "m.tsv"); err != nil {
		t.Error(err)
	}
}

func TestPackageDefaultExport(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/nodef", "v1.0.0", map[string]string{"index.tsv": "export class C { n(): number { return 3 } }\nexport const k = 4\n"})
	publish(t, hub, "u/withdef", "v1.0.0", map[string]string{"index.tsv": "export default function f(): number { return 9 }\nexport const k = 4\n"})
	dir := t.TempDir()
	manifestFull(t, dir, `"dependencies": { "github.com/u/nodef": "v1.0.0", "github.com/u/withdef": "v1.0.0" }`)
	writeTree(t, dir, map[string]string{"m.tsv": `import nd from "github.com/u/nodef"
import wd from "github.com/u/withdef"
const c: nd.C = new nd.C()
console.log(c.n(), nd.k, wd())
`})
	if _, err := Install(dir, false, false); err != nil {
		t.Fatal(err)
	}
	if out, err := runDir(t, dir); err != nil || out != "3 4 9\n" {
		t.Fatalf("default: %q %v", out, err)
	}
	// a local file keeps TS semantics: no default unless declared
	writeTree(t, dir, map[string]string{"loc.tsv": "export const z = 1\n", "m.tsv": "import l from \"./loc.tsv\"\n"})
	_, err := runDir(t, dir)
	wantErr(t, err, "has no default export")
}

func TestNamedImportsInTheLanguageServer(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/pg", "v0.1.0", map[string]string{"tsv.package.json": `{ "name": "owner/pg" }`,
		"index.tsv": "/** one */\nexport const v = 1\n"})
	dir := t.TempDir()
	manifestFull(t, dir, "")
	if _, _, err := AddWith(dir, "github.com/u/pg", "v0.1.0", SecDeps, AddOptions{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "m.tsv")
	src := "import { v } from \"owner/pg\"\nconsole.log(v)\n"
	// completion inside the specifier
	items := Complete(path, "import { v } from \"ow\"\n", 1, 21, osRead, BuildOptions{})
	if len(items) != 1 || items[0].Label != "owner/pg" || items[0].Detail != "github.com/u/pg" {
		t.Errorf("specifier completion: %v", items)
	}
	// definition and hover of the imported name go to the package
	a := Analyze(path, src, osRead, BuildOptions{})
	loc, ok := a.Definition(2, 13)
	if !ok || !strings.HasSuffix(loc.Path, "index.tsv") || loc.Line != 2 {
		t.Errorf("definition: %v %v", loc, ok)
	}
	if h, ok := a.Hover(2, 13); !ok || h.Doc != "one" {
		t.Errorf("hover: %+v %v", h, ok)
	}
}

func TestNamedDependencyFromRegistry(t *testing.T) {
	newFakeReg(t)
	pub := pkgProject(t, "0.1.0", "")
	if _, err := Publish(pub, PublishOptions{}); err != nil {
		t.Fatal(err)
	}
	app := writeFiles(t, map[string]string{
		"tsv.package.json": `{"name":"app"}`,
		"m.tsv":            "import { add } from \"o/p\"\nimport p from \"ghcr.io/o/p\"\nconsole.log(add(1, 2), p.add(2, 2))\n",
	})
	if _, note, err := AddWith(app, "ghcr.io/o/p", "0.1.0", SecDeps, AddOptions{}); err != nil || !strings.Contains(note, "named o/p") {
		t.Fatalf("add: %q %v", note, err)
	}
	if out, err := runDir(t, app); err != nil || out != "3 4\n" {
		t.Fatalf("run: %q %v", out, err)
	}
}

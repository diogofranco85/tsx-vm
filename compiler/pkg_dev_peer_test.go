package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManifestDevPeerValidation(t *testing.T) {
	cases := []struct{ name, man, want string }{
		{"both", `{ "tsv": {
  "dependencies": { "github.com/u/a": "v1.0.0" },
  "devDependencies": { "github.com/u/a": "v1.0.0" } } }`, "tsv.package.json:2:21: github.com/u/a is in both dependencies and devDependencies"},
		{"dev version", `{ "tsv": { "devDependencies": { "github.com/u/a": ">=1" } } }`, "must be an exact semver tag"},
		{"bad range", `{ "tsv": {
  "peerDependencies": { "github.com/u/a": ">=x.y" } } }`, `tsv.package.json:2:25: peerDependencies: github.com/u/a: invalid version range ">=x.y"`},
		{"bad peer module", `{ "tsv": { "peerDependencies": { "react": "*" } } }`, "peerDependencies: \"react\" is not a module path"},
		{"meta bad module", `{ "tsv": { "peerDependenciesMeta": { "styled-components": { "optional": true } } } }`, "peerDependenciesMeta: \"styled-components\" is not a module path"},
		{"meta key", `{ "tsv": { "peerDependencies": { "github.com/u/a": "*" },
  "peerDependenciesMeta": { "github.com/u/a": { "optionel": true } } } }`, `unknown peerDependenciesMeta.github.com/u/a key "optionel"; did you mean "optional"?`},
		{"meta type", `{ "tsv": { "peerDependencies": { "github.com/u/a": "*" }, "peerDependenciesMeta": { "github.com/u/a": { "optional": "yes" } } } }`, "invalid value"},
	}
	for _, c := range cases {
		err := link(t, map[string]string{"tsv.package.json": c.man, "m.tsv": ""}, "m.tsv")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
	ok := `{ "name": "meu-package-ui", "tsv": { "dependencies": { "github.com/u/outro": "v1.2.3" },
  "devDependencies": { "github.com/u/dev": "v1.0.0" },
  "peerDependencies": { "github.com/u/react": ">=18 <20 || ^21", "github.com/u/outro": "*" },
  "peerDependenciesMeta": { "github.com/u/react": { "optional": true }, "github.com/u/styled": { "optional": true } } } }`
	if err := link(t, map[string]string{"tsv.package.json": ok, "m.tsv": ""}, "m.tsv"); err != nil {
		t.Errorf("valid manifest: %v", err)
	}
}

func manifestFull(t *testing.T, dir, body string) {
	t.Helper()
	writeTree(t, dir, map[string]string{"tsv.package.json": `{ "name": "app", "version": "1.0.0", "tsv": {` + body + `} }`})
}

func buildDev(t *testing.T, dir string) error {
	t.Helper()
	_, err := BuildFile(filepath.Join(dir, "m.tsv"), BuildOptions{AllowDev: true})
	return err
}

func TestDevDependencies(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/tool", "v1.0.0", map[string]string{"index.tsv": "export const tool = 1\n"})
	// u/lib has a devDependency that does not even exist: it must never be fetched.
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n",
		"tsv.package.json": `{ "tsv": { "devDependencies": { "github.com/u/ghost": "v9.9.9" } } }`})
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"m.tsv": "import { a } from \"github.com/u/lib\"\nimport { tool } from \"github.com/u/tool\"\n"})
	manifestFull(t, dir, "")
	if _, err := AddTo(dir, "github.com/u/lib", "v1.0.0", SecDeps); err != nil {
		t.Fatal(err)
	}
	if _, err := AddTo(dir, "github.com/u/tool", "v1.0.0", SecDev); err != nil {
		t.Fatal(err)
	}
	man, _ := os.ReadFile(filepath.Join(dir, "tsv.package.json"))
	if !strings.Contains(string(man), `"devDependencies"`) {
		t.Fatalf("manifest: %s", man)
	}
	sum, _ := os.ReadFile(filepath.Join(dir, "tsv.sum"))
	if !strings.Contains(string(sum), "github.com/u/tool v1.0.0 h1:") || strings.Contains(string(sum), "ghost") {
		t.Fatalf("tsv.sum: %s", sum)
	}
	// build/run: error at the import, naming the package and the position.
	err := build(t, dir)
	if err == nil || !strings.Contains(err.Error(), "m.tsv:2:22: package \"github.com/u/tool\" is a devDependency") {
		t.Fatalf("build: %v", err)
	}
	// test/dev/repl/debug: fine.
	if err := buildDev(t, dir); err != nil {
		t.Fatalf("dev build: %v", err)
	}
	// not in both sections
	if _, err := AddTo(dir, "github.com/u/tool", "v1.0.0", SecDeps); err == nil || !strings.Contains(err.Error(), "already in devDependencies") {
		t.Errorf("both: %v", err)
	}
	// Graph and why label the dev edge.
	lines, _ := Graph(dir)
	if !strings.Contains(strings.Join(lines, "\n"), "app github.com/u/tool@v1.0.0 (dev)") {
		t.Errorf("graph: %v", lines)
	}
	chain, err := Why(dir, "github.com/u/tool")
	if err != nil || chain[0] != "github.com/u/tool@v1.0.0 (dev)" {
		t.Errorf("why: %v %v", chain, err)
	}
	// production install and vendor skip it; a dev-free build needs no dev tree.
	vend, err := Vendor(dir, true)
	if err != nil || len(vend) != 1 || !strings.Contains(vend[0], "u/lib") {
		t.Errorf("vendor --production: %v %v", vend, err)
	}
	os.RemoveAll(filepath.Join(dir, "vendor"))
	if got, err := Install(dir, true, true); err != nil || len(got) != 1 {
		t.Errorf("install --production: %v %v", got, err)
	}
	if got, err := Install(dir, true, false); err != nil || len(got) != 2 {
		t.Errorf("install: %v %v", got, err)
	}
	// prune keeps a devDependency imported (here from a test file) and drops an unused one.
	writeTree(t, dir, map[string]string{"m.tsv": "import { a } from \"github.com/u/lib\"\n", "m.test.tsv": "import { tool } from \"github.com/u/tool\"\n"})
	if _, removed, err := Prune(dir); err != nil || len(removed) != 0 {
		t.Errorf("prune keeps: %v %v", removed, err)
	}
	os.Remove(filepath.Join(dir, "m.test.tsv"))
	if _, removed, err := Prune(dir); err != nil || len(removed) != 1 || !strings.HasPrefix(removed[0], "github.com/u/tool@") {
		t.Errorf("prune drops: %v %v", removed, err)
	}
	// remove works on any section
	if _, err := AddTo(dir, "github.com/u/tool", "v1.0.0", SecDev); err != nil {
		t.Fatal(err)
	}
	if err := Remove(dir, []string{"github.com/u/tool"}); err != nil {
		t.Fatal(err)
	}
	man, _ = os.ReadFile(filepath.Join(dir, "tsv.package.json"))
	if strings.Contains(string(man), "tool") {
		t.Errorf("remove: %s", man)
	}
}

// peerPkg publishes u/<name> v1.0.0 that re-exports u/react and declares it a peer.
func peerPkg(hub, name, rng string, optional bool, t *testing.T) {
	meta := ""
	if optional {
		meta = `, "peerDependenciesMeta": { "github.com/u/react": { "optional": true } }`
	}
	publish(t, hub, "u/"+name, "v1.0.0", map[string]string{
		"index.tsv":        "export { r } from \"github.com/u/react\"\n",
		"tsv.package.json": `{ "tsv": { "peerDependencies": { "github.com/u/react": "` + rng + `" }` + meta + ` } }`})
}

func TestPeerDependencies(t *testing.T) {
	hub := remoteEnv(t)
	for _, v := range []string{"v17.0.0", "v18.2.0", "v20.1.0"} {
		publish(t, hub, "u/react", v, map[string]string{"index.tsv": "export const r = \"" + v + "\"\n"})
	}
	peerPkg(hub, "ui", ">=18 <20", false, t)
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"m.tsv": "import { r } from \"github.com/u/ui\"\nconsole.log(r)\n"})
	manifestFull(t, dir, "")

	// missing: the error lists who requires what.
	_, err := AddTo(dir, "github.com/u/ui", "v1.0.0", SecDeps)
	if err == nil || !strings.Contains(err.Error(), `peer dependency github.com/u/react is missing`) || !strings.Contains(err.Error(), `github.com/u/ui@v1.0.0 requires github.com/u/react ">=18 <20"`) {
		t.Fatalf("missing: %v", err)
	}
	// wrong version at the root
	if _, err := AddTo(dir, "github.com/u/react", "v20.1.0", SecDeps); err != nil {
		t.Fatal(err)
	}
	_, err = AddTo(dir, "github.com/u/ui", "v1.0.0", SecDeps)
	if err == nil || !strings.Contains(err.Error(), "the project has v20.1.0, which does not satisfy") {
		t.Fatalf("conflict: %v", err)
	}
	// right version: one copy, the root's.
	if _, err := AddTo(dir, "github.com/u/react", "v18.2.0", SecDeps); err != nil {
		t.Fatal(err)
	}
	if _, err := AddTo(dir, "github.com/u/ui", "v1.0.0", SecDeps); err != nil {
		t.Fatal(err)
	}
	if err := build(t, dir); err != nil {
		t.Fatalf("build: %v", err)
	}
	sum, _ := os.ReadFile(filepath.Join(dir, "tsv.sum"))
	if n := strings.Count(string(sum), "github.com/u/react "); n != 1 {
		t.Errorf("one copy of react expected:\n%s", sum)
	}
	lines, _ := Graph(dir)
	if !strings.Contains(strings.Join(lines, "\n"), `github.com/u/ui@v1.0.0 github.com/u/react >=18 <20 (peer)`) {
		t.Errorf("graph: %v", lines)
	}
	// a second package with a disjoint range: both ranges are listed.
	peerPkg(hub, "ui2", "^17", false, t)
	_, err = AddTo(dir, "github.com/u/ui2", "v1.0.0", SecDeps)
	if err == nil || !strings.Contains(err.Error(), `github.com/u/ui2@v1.0.0 requires github.com/u/react "^17"`) || !strings.Contains(err.Error(), `github.com/u/ui@v1.0.0 requires github.com/u/react ">=18 <20"`) {
		t.Errorf("two ranges: %v", err)
	}
}

func TestOptionalPeer(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/react", "v17.0.0", map[string]string{"index.tsv": "export const r = 17\n"})
	peerPkg(hub, "ui", ">=18", true, t)
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"m.tsv": "import { r } from \"github.com/u/ui\"\n"})
	manifestFull(t, dir, "")
	// missing is fine at install time...
	if _, err := AddTo(dir, "github.com/u/ui", "v1.0.0", SecDeps); err != nil {
		t.Fatal(err)
	}
	// ...but using it fails clearly.
	err := build(t, dir)
	if err == nil || !strings.Contains(err.Error(), "peer dependency github.com/u/react of github.com/u/ui@v1.0.0 is not installed") {
		t.Errorf("use of a missing optional peer: %v", err)
	}
	// present: the range still has to match.
	_, err = AddTo(dir, "github.com/u/react", "v17.0.0", SecDeps)
	if err == nil || !strings.Contains(err.Error(), "does not satisfy") {
		t.Errorf("optional but present: %v", err)
	}
}

func TestAddPeerSection(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/react", "v18.2.0", map[string]string{"index.tsv": "export const r = 1\n"})
	dir := t.TempDir()
	manifestFull(t, dir, "")
	got, err := AddTo(dir, "github.com/u/react", "", SecPeer)
	if err != nil || got != "github.com/u/react@^18.2.0" {
		t.Fatalf("default range: %q %v", got, err)
	}
	if got, err := AddTo(dir, "github.com/u/react", ">=18 <20", SecPeer); err != nil || got != "github.com/u/react@>=18 <20" {
		t.Fatalf("explicit range: %q %v", got, err)
	}
	if _, err := AddTo(dir, "github.com/u/react", "nope", SecPeer); err == nil {
		t.Error("bad range accepted")
	}
	// peers of the root are not fetched and not checked against the root itself
	if _, err := os.Stat(filepath.Join(dir, "tsv.sum")); err == nil {
		t.Error("a peer must not create tsv.sum entries")
	}
	if err := Remove(dir, []string{"github.com/u/react"}); err != nil {
		t.Error(err)
	}
}

// An optional peerDependenciesMeta entry missing from peerDependencies is an
// optional peer with the range "*", as in npm.
func TestMetaOnlyOptionalPeer(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/styled", "v1.0.0", map[string]string{"index.tsv": "export const s = 1\n"})
	publish(t, hub, "u/ui", "v1.0.0", map[string]string{"index.tsv": "import { s } from \"github.com/u/styled\"\nexport const r = s\n",
		"tsv.package.json": `{ "tsv": { "peerDependenciesMeta": { "github.com/u/styled": { "optional": true } } } }`})
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"m.tsv": "import { r } from \"github.com/u/ui\"\nconsole.log(r)\n"})
	manifestFull(t, dir, "")
	if _, err := AddTo(dir, "github.com/u/ui", "v1.0.0", SecDeps); err != nil {
		t.Fatal(err)
	}
	if err := build(t, dir); err == nil || !strings.Contains(err.Error(), "peer dependency github.com/u/styled of github.com/u/ui@v1.0.0 is not installed") {
		t.Errorf("missing meta-only peer: %v", err)
	}
	if _, err := AddTo(dir, "github.com/u/styled", "v1.0.0", SecDeps); err != nil {
		t.Fatal(err)
	}
	if err := build(t, dir); err != nil {
		t.Errorf("installed meta-only peer: %v", err)
	}
}

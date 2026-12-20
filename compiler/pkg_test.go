package compiler

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeTree writes files (path -> body) under dir.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for n, b := range files {
		p := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// remoteEnv points the resolver at a temporary "github.com" and cache, and
// returns the directory that holds the fake repositories.
func remoteEnv(t *testing.T) string {
	t.Helper()
	hub := t.TempDir()
	setGitRewrite(t, "github.com/="+hub+"/")
	cache := filepath.Join(t.TempDir(), "cache")
	t.Setenv("TSV_CACHE", cache)
	// The cache is read-only by design; make it removable for TempDir.
	t.Cleanup(func() {
		filepath.WalkDir(cache, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	return hub
}

// publish creates the repository github.com/<name> with one commit per
// version of versions (tagged), each holding files, and returns the last
// commit hash.
func publish(t *testing.T, hub, name, version string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(hub, filepath.FromSlash(name))
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		os.MkdirAll(dir, 0o755)
		gitIn(t, dir, "init", "-q", "-b", "main")
	}
	writeTree(t, dir, files)
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", version)
	if version != "" {
		gitIn(t, dir, "tag", version)
	}
	return gitIn(t, dir, "rev-parse", "HEAD")
}

func manifestWith(deps string) string {
	return `{ "name": "app", "version": "1.0.0", "tsv": { "dependencies": {` + deps + `} } }`
}

func TestAliases(t *testing.T) {
	cfg := `{
  // comments and trailing commas are fine
  "compilerOptions": {
    "baseUrl": ".",
    /* block */
    "paths": {
      "@app/*": ["src/app/*"],
      "@lib/*": ["src/missing/*", "src/lib/*"],
      "@cfg": ["src/config.tsv"],
      "@app/deep/*": ["src/lib/*"],
    },
  },
}`
	base := map[string]string{
		"tsv.config.json":   cfg,
		"src/app/user.tsv":  "export const user = 1\n",
		"src/lib/util.tsv":  "export const util = 2\n",
		"src/lib/index.tsv": "export const idx = 3\n",
		"src/config.tsv":    "export const conf = 4\n",
	}
	with := func(entry string) map[string]string {
		m := map[string]string{"m.tsv": entry}
		for k, v := range base {
			m[k] = v
		}
		return m
	}
	ok := []struct{ name, entry string }{
		{"wildcard", "import { user } from \"@app/user.tsv\"\n"},
		{"second target", "import { util } from \"@lib/util.tsv\"\n"},
		{"exact", "import { conf } from \"@cfg\"\n"},
		{"no extension", "import { user } from \"@app/user\"\n"},
		{"directory index", "import { idx } from \"@lib/\"\n"},
		{"longest prefix", "import { util } from \"@app/deep/util.tsv\"\n"},
	}
	for _, c := range ok {
		if err := link(t, with(c.entry), "m.tsv"); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	bad := []struct{ name, entry, want string }{
		{"no match in files", "import { x } from \"@app/nope.tsv\"\n",
			`m.tsv:1:19: cannot find module "@app/nope.tsv": alias "@app/*" has no existing target (tried src/app/nope.tsv)`},
		{"no extension, missing", "import { x } from \"@app/nope\"\n",
			`alias "@app/*" has no existing target (tried src/app/nope.tsv, src/app/nope.tsvl, src/app/nope/index.tsv, src/app/nope/index.tsvl)`},
		{"unknown specifier", "import { x } from \"@nothing/x.tsv\"\n", `m.tsv:1:19: cannot import "@nothing/x.tsv"`},
	}
	for _, c := range bad {
		err := link(t, with(c.entry), "m.tsv")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
}

func TestAliasConfigErrors(t *testing.T) {
	cases := []struct{ name, cfg, want string }{
		{"ambiguous", `{"compilerOptions":{"paths":{"@a/*":["a/*"],"@a/*.tsv":["b/*"]}}}`, "ambiguous"},
		{"outside root", `{
  "compilerOptions": { "paths": { "@x/*": ["../x/*"] } }
}`, `tsv.config.json:2:35: alias "@x/*": target "../x/*" is outside the project root`},
		{"unknown key", `{
  "compilerOptions": { "basUrl": "." }
}`, `tsv.config.json:2:24: unknown compilerOptions key "basUrl"; did you mean "baseUrl"?`},
		{"syntax", "{\n  \"compilerOptions\": {\n    \"paths\": }\n}", "tsv.config.json:3:14: invalid character '}'"},
		{"two stars", `{"compilerOptions":{"paths":{"@a/*/*":["a/*"]}}}`, "more than one '*'"},
	}
	for _, c := range cases {
		files := map[string]string{"tsv.config.json": c.cfg, "m.tsv": "import { x } from \"@a/x.tsv\"\n", "a/x.tsv": "export const x = 1\n", "b/x.tsv": "export const x = 1\n"}
		if c.name == "ambiguous" {
			files["m.tsv"] = "import { x } from \"@a/x.tsv\"\n"
		}
		err := link(t, files, "m.tsv")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
}

func TestManifestAndInternalRoot(t *testing.T) {
	files := map[string]string{
		"tsv.package.json": `{ "name": "app", "tsv": {} }`,
		"app/m.tsv":        "import { s } from \"../lib/l.tsv\"\n",
		"lib/l.tsv":        "export internal const s = 1\n",
	}
	// With a manifest at the root, the whole package shares `internal`.
	if err := link(t, files, "app/m.tsv"); err != nil {
		t.Errorf("same package: %v", err)
	}
	delete(files, "tsv.package.json")
	err := link(t, files, "app/m.tsv")
	if err == nil || !strings.Contains(err.Error(), "'internal' to the directory of") {
		t.Errorf("no manifest: got %v", err)
	}
	err = link(t, map[string]string{"tsv.package.json": `{ "tsv": { "dependancies": {} } }`, "m.tsv": ""}, "m.tsv")
	if err == nil || !strings.Contains(err.Error(), `tsv.package.json:1:12: unknown "tsv" key "dependancies"; did you mean "dependencies"?`) {
		t.Errorf("unknown manifest key: %v", err)
	}
	err = link(t, map[string]string{"tsv.package.json": `{ "tsv": { "dependencies": { "github.com/u/r": "^1.0.0" } } }`, "m.tsv": ""}, "m.tsv")
	if err == nil || !strings.Contains(err.Error(), "must be an exact semver tag") {
		t.Errorf("range version: %v", err)
	}
}

// project lays out an app that imports github.com/u/lib, pinned in its manifest.
func remoteProject(t *testing.T, deps string, entry string) string {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"tsv.package.json": manifestWith(deps), "m.tsv": entry})
	return dir
}

func build(t *testing.T, dir string) error {
	t.Helper()
	_, err := BuildFile(filepath.Join(dir, "m.tsv"))
	return err
}

func TestRemoteGetBuildAndTamper(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n", "pkg/index.tsv": "export const p = 2\n", "pkg/util.tsv": "export const u = 3\n"})
	dir := remoteProject(t, "", "import { a } from \"github.com/u/lib\"\nimport { p } from \"github.com/u/lib/pkg\"\nimport { u } from \"github.com/u/lib/pkg/util.tsv\"\n")

	// Not listed: suggests tsv add.
	err := build(t, dir)
	if err == nil || !strings.Contains(err.Error(), "m.tsv:1:19: package \"github.com/u/lib\" is not listed in tsv.package.json; run `tsv add github.com/u/lib@<version>`") {
		t.Fatalf("unlisted: %v", err)
	}
	// Listed but not in tsv.sum.
	writeTree(t, dir, map[string]string{"tsv.package.json": manifestWith(`"github.com/u/lib": "v1.0.0"`)})
	err = build(t, dir)
	if err == nil || !strings.Contains(err.Error(), "github.com/u/lib@v1.0.0 is not in tsv.sum; run `tsv add github.com/u/lib@v1.0.0` or `tsv install`") {
		t.Fatalf("missing sum: %v", err)
	}
	// tsv add writes both files; the build then works.
	got, err := Add(dir, "github.com/u/lib", "v1.0.0")
	if err != nil || got != "github.com/u/lib@v1.0.0" {
		t.Fatalf("get: %q %v", got, err)
	}
	if err := build(t, dir); err != nil {
		t.Fatalf("build: %v", err)
	}
	sum, _ := os.ReadFile(filepath.Join(dir, "tsv.sum"))
	if !strings.HasPrefix(string(sum), "github.com/u/lib v1.0.0 h1:") {
		t.Fatalf("tsv.sum: %q", sum)
	}
	// Tamper with the cache (the project's vendor/ copy would win, so drop it): a hard error naming module, version and both hashes.
	os.RemoveAll(filepath.Join(dir, "vendor"))
	cache := filepath.Join(os.Getenv("TSV_CACHE"), "github.com", "u", "lib@v1.0.0")
	os.Chmod(cache, 0o755)
	os.Chmod(filepath.Join(cache, "index.tsv"), 0o644)
	os.WriteFile(filepath.Join(cache, "index.tsv"), []byte("export const a = 99\n"), 0o644)
	err = build(t, dir)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch for github.com/u/lib@v1.0.0\n  expected: h1:") || !strings.Contains(err.Error(), "actual:   h1:") {
		t.Fatalf("tamper: %v", err)
	}
}

func TestReadOnlyCache(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n"})
	dir := remoteProject(t, "", "")
	if _, err := Add(dir, "github.com/u/lib", "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(os.Getenv("TSV_CACHE"), "github.com", "u", "lib@v1.0.0", "index.tsv"))
	if err != nil || st.Mode().Perm()&0o222 != 0 {
		t.Errorf("cached file should be read-only: %v %v", st, err)
	}
}

func TestVendor(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n"})
	dir := remoteProject(t, "", "import { a } from \"github.com/u/lib\"\n")
	if _, err := Add(dir, "github.com/u/lib", "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	mods, err := Vendor(dir, false)
	if err != nil || len(mods) != 1 {
		t.Fatalf("vendor: %v %v", mods, err)
	}
	// With vendor/ present the cache is not used.
	t.Setenv("TSV_CACHE", t.TempDir())
	setGitRewrite(t, "github.com/=/nonexistent/")
	if err := build(t, dir); err != nil {
		t.Fatalf("build from vendor: %v", err)
	}
	// Tampering with vendor is caught.
	f := filepath.Join(dir, "vendor", "github.com", "u", "lib@v1.0.0", "index.tsv")
	os.WriteFile(f, []byte("export const a = 2\n"), 0o644)
	err = build(t, dir)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch for github.com/u/lib@v1.0.0") {
		t.Fatalf("vendor tamper: %v", err)
	}
}

func TestMVSDiamondTidyWhyGraph(t *testing.T) {
	hub := remoteEnv(t)
	// app -> b@1, c@1; b@1 -> d@1.1.0; c@1 -> d@1.3.0: MVS picks d@1.3.0.
	for _, v := range []string{"v1.1.0", "v1.3.0"} {
		publish(t, hub, "u/d", v, map[string]string{"index.tsv": "export const d = \"" + v + "\"\n"})
	}
	publish(t, hub, "u/b", "v1.0.0", map[string]string{"index.tsv": "export { d } from \"github.com/u/d\"\n", "tsv.package.json": manifestWith(`"github.com/u/d": "v1.1.0"`)})
	publish(t, hub, "u/c", "v1.0.0", map[string]string{"index.tsv": "export const c = 1\nexport { d } from \"github.com/u/d\"\n", "tsv.package.json": manifestWith(`"github.com/u/d": "v1.3.0"`)})
	dir := remoteProject(t, "", "import { d } from \"github.com/u/b\"\nimport { c } from \"github.com/u/c\"\nconsole.log(d)\n")

	added, removed, err := Prune(dir)
	if err != nil || len(added) != 2 || len(removed) != 0 {
		t.Fatalf("tidy: %v %v %v", added, removed, err)
	}
	if err := build(t, dir); err != nil {
		t.Fatalf("build: %v", err)
	}
	sum, _ := os.ReadFile(filepath.Join(dir, "tsv.sum"))
	if !strings.Contains(string(sum), "github.com/u/d v1.1.0 ") || !strings.Contains(string(sum), "github.com/u/d v1.3.0 ") {
		t.Errorf("tsv.sum lists every node of the graph: %s", sum)
	}
	chain, err := Why(dir, "github.com/u/d")
	if err != nil || len(chain) != 2 || !strings.HasPrefix(chain[1], "github.com/u/d@") {
		t.Errorf("why: %v %v", chain, err)
	}
	lines, err := Graph(dir)
	if err != nil || len(lines) != 4 || lines[0] != "app github.com/u/b@v1.0.0" {
		t.Errorf("graph: %v %v", lines, err)
	}
	// Remove an import: tidy drops the module.
	writeTree(t, dir, map[string]string{"m.tsv": "import { d } from \"github.com/u/b\"\n"})
	added, removed, err = Prune(dir)
	if err != nil || len(added) != 0 || len(removed) != 1 || !strings.HasPrefix(removed[0], "github.com/u/c@") {
		t.Errorf("tidy removal: %v %v %v", added, removed, err)
	}
	if _, err := Why(dir, "github.com/u/c"); err == nil || !strings.Contains(err.Error(), "is not required") {
		t.Errorf("why of a removed module: %v", err)
	}
}

func TestMVSPicksMaximumMinimum(t *testing.T) {
	r := &remoteSet{root: &Manifest{}}
	got, err := r.pick("github.com/u/d", []string{"v1.2.0", "v1.10.0", "v1.9.0"})
	if err != nil || got != "v1.10.0" {
		t.Errorf("pick: %q %v", got, err)
	}
}

func TestCommitHashVersion(t *testing.T) {
	hub := remoteEnv(t)
	first := publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n"})
	publish(t, hub, "u/lib", "v2.0.0", map[string]string{"index.tsv": "export const a = 2\n"})
	dir := remoteProject(t, "", "import { a } from \"github.com/u/lib\"\n")
	if _, err := Add(dir, "github.com/u/lib", first[:12]); err != nil {
		t.Fatal(err)
	}
	if err := build(t, dir); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "tsv.package.json"))
	if !strings.Contains(string(b), first[:12]) {
		t.Errorf("manifest: %s", b)
	}
	if _, err := Add(dir, "github.com/u/lib", "^1.0.0"); err == nil || !strings.Contains(err.Error(), "exact semver tag") {
		t.Errorf("range: %v", err)
	}
	if _, err := Add(dir, "github.com/u/lib", "v9.9.9"); err == nil || !strings.Contains(err.Error(), "version not found") {
		t.Errorf("missing tag: %v", err)
	}
	// No version: the latest tag.
	if got, err := Add(dir, "github.com/u/lib", ""); err != nil || got != "github.com/u/lib@v2.0.0" {
		t.Errorf("latest: %q %v", got, err)
	}
}

func TestRemoteOwnAliasesAndRootEscape(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{
		"tsv.config.json": `{ "compilerOptions": { "paths": { "@in/*": ["src/*"] } } }`,
		"index.tsv":       "export { v } from \"@in/v.tsv\"\n",
		"src/v.tsv":       "export const v = 7\n",
	})
	publish(t, hub, "u/evil", "v1.0.0", map[string]string{"index.tsv": "export { x } from \"../outside.tsv\"\n"})
	dir := remoteProject(t, "", "import { v } from \"github.com/u/lib\"\nconsole.log(v)\n")
	// The app's own aliases do not apply to the package, and vice versa.
	writeTree(t, dir, map[string]string{"tsv.config.json": `{ "compilerOptions": { "paths": { "@app/*": ["a/*"] } } }`})
	if _, err := Add(dir, "github.com/u/lib", "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := build(t, dir); err != nil {
		t.Fatalf("package with its own aliases: %v", err)
	}
	dir2 := remoteProject(t, "", "import { x } from \"github.com/u/evil\"\n")
	if _, err := Add(dir2, "github.com/u/evil", "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	err := build(t, dir2)
	if err == nil || !strings.Contains(err.Error(), `github.com/u/evil@v1.0.0/index.tsv:1:19: import "../outside.tsv" leaves the root of github.com/u/evil`) {
		t.Errorf("escape: %v", err)
	}
}

func TestPackageCommandsNeedAManifest(t *testing.T) {
	dir := t.TempDir()
	for name, fn := range map[string]func() error{
		"vendor": func() error { _, err := Vendor(dir, false); return err },
		"tidy":   func() error { _, _, err := Prune(dir); return err },
		"graph":  func() error { _, err := Graph(dir); return err },
	} {
		if err := fn(); err == nil || !strings.Contains(err.Error(), "no tsv.package.json found") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestJSONCPositions(t *testing.T) {
	var v map[string]any
	err := decodeJSON("c.json", "{\n  \"a\": 1,\n  \"b\" 2\n}", true, &v)
	if err == nil || !strings.HasPrefix(err.Error(), "c.json:3:") {
		t.Errorf("syntax error position: %v", err)
	}
	err = decodeJSON("c.json", "{ /* never closed", true, &v)
	if err == nil || !strings.HasPrefix(err.Error(), "c.json:1:3: unterminated comment") {
		t.Errorf("comment: %v", err)
	}
	if err := decodeJSON("c.json", `{ "u": "a//b,}" , }`, true, &v); err != nil || v["u"] != "a//b,}" {
		t.Errorf("strings are left alone: %v %v", v, err)
	}
}

func TestReviewRegressions(t *testing.T) {
	hub := remoteEnv(t)
	// A line break in a file name could forge a line of the hashed manifest.
	evilName := "evil.tsv\n" + strings.Repeat("0", 64) + "  github.com"
	publish(t, hub, "u/nl", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n", evilName + "/u/nl@v1.0.0/index.tsv": "x"})
	dir := remoteProject(t, "", "import { a } from \"github.com/u/nl\"\n")
	if _, err := Add(dir, "github.com/u/nl", "v1.0.0"); err == nil || !strings.Contains(err.Error(), "line break") {
		t.Errorf("newline name: %v", err)
	}
	// An alias wildcard may not climb out of the package or the project.
	publish(t, hub, "u/esc", "v1.0.0", map[string]string{
		"tsv.config.json": `{ "compilerOptions": { "paths": { "@x/*": ["src/*"] } } }`,
		"index.tsv":       "export { s } from \"@x/../../../../secret/s.tsv\"\n",
		"src/a.tsv":       "export const q = 1\n",
	})
	dir = remoteProject(t, "", "import { s } from \"github.com/u/esc\"\n")
	if _, err := Add(dir, "github.com/u/esc", "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := build(t, dir); err == nil || !strings.Contains(err.Error(), "leaves the root of github.com/u/esc") {
		t.Errorf("remote alias escape: %v", err)
	}
	files := map[string]string{
		"tsv.config.json": `{ "compilerOptions": { "paths": { "@x/*": ["src/*"] } } }`,
		"src/a.tsv":       "export const q = 1\n",
		"m.tsv":           "import { q } from \"@x/../../secret.tsv\"\n",
	}
	if err := link(t, files, "m.tsv"); err == nil || !strings.Contains(err.Error(), "leaves the root of the project") {
		t.Errorf("local alias escape: %v", err)
	}
	// A failed vendor leaves the previous copy alone.
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n"})
	dir = remoteProject(t, "", "import { a } from \"github.com/u/lib\"\n")
	if _, err := Add(dir, "github.com/u/lib", "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := Vendor(dir, false); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TSV_CACHE", t.TempDir())
	setGitRewrite(t, "github.com/=/nonexistent/")
	if _, err := Vendor(dir, false); err == nil {
		t.Fatal("vendor should fail offline")
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "github.com", "u", "lib@v1.0.0", "index.tsv")); err != nil {
		t.Errorf("vendor/ lost: %v", err)
	}
}

func TestAliasConfigAboveEntry(t *testing.T) {
	files := map[string]string{
		"tsv.config.json": `{"compilerOptions":{"paths":{"@lib/*":["lib/*"]}}}`,
		"lib/x.tsv":       "export const x = 1\n",
		"app/main.tsv":    "import { x } from \"@lib/x.tsv\"\nconsole.log(x)\n",
	}
	if err := link(t, files, "app/main.tsv"); err != nil {
		t.Fatalf("config above the entry: %v", err)
	}
	files["app/tsv.package.json"] = manifestWith("")
	if err := link(t, files, "app/main.tsv"); err != nil {
		t.Fatalf("config above the manifest: %v", err)
	}
}

func TestGitConfigDoesNotChangeTheHash(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n"})
	dir := remoteProject(t, "", "import { a } from \"github.com/u/lib\"\n")
	if _, err := Add(dir, "github.com/u/lib", "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(t.TempDir(), "cache")
	t.Setenv("TSV_CACHE", cache)
	t.Cleanup(func() {
		filepath.WalkDir(cache, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	if err := build(t, dir); err != nil {
		t.Fatalf("autocrlf changed the tree: %v", err)
	}
}

// setGitRewrite redirects module downloads for one test (a test-only hook; it
// is no longer read from the environment).
func setGitRewrite(t *testing.T, v string) {
	t.Helper()
	old := gitRewrite
	gitRewrite = v
	t.Cleanup(func() { gitRewrite = old })
}

// Security P2: a cache entry seeded before the first pin is not trusted, an
// `import` policy gates every node before anything is downloaded, IP literals
// and localhost are not module hosts, pre-releases compare as semver says.
func TestPackagesSecurityP2(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n"})
	dir := remoteProject(t, "", "import { a } from \"github.com/u/lib\"\n")
	// An attacker seeds the cache with a different tree under the same name.
	cache, _ := cacheRoot()
	evil := filepath.Join(cache, "github.com", "u", "lib@v1.0.0")
	writeTree(t, evil, map[string]string{"index.tsv": "export const a = 666\n"})
	if _, err := Add(dir, "github.com/u/lib", "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(evil, "index.tsv"))
	if err != nil || string(got) != "export const a = 1\n" {
		t.Errorf("the seeded cache entry was kept: %q %v", got, err)
	}
	if err := build(t, dir); err != nil {
		t.Errorf("build after the pin: %v", err)
	}

	// The import policy applies to the dependencies of dependencies, before the download.
	publish(t, hub, "u/b", "v1.0.0", map[string]string{"index.tsv": "export const b = 1\n"})
	publish(t, hub, "u/a", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n", "tsv.package.json": manifestWith(`"github.com/u/b": "v1.0.0"`)})
	pol := t.TempDir()
	writeTree(t, pol, map[string]string{"m.tsv": "import { a } from \"github.com/u/a\"\n", "tsv.package.json": `{ "name": "app", "version": "1.0.0", "tsv": { "dependencies": { "github.com/u/a": "v1.0.0" }, "permissions": { "import": ["github.com/u/a"] } } }`})
	if _, _, err := Prune(pol); err == nil || !strings.Contains(err.Error(), "github.com/u/b@v1.0.0 is not allowed by the `import` permission") {
		t.Errorf("transitive dependency outside the policy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "github.com", "u", "b@v1.0.0")); err == nil {
		t.Error("the node outside the policy was downloaded")
	}

	for _, mod := range []string{"127.0.0.1/a/b", "localhost.localdomain/a/b", "a.localhost/a/b", "10.0.0.1/a/b", "1.2.3.4/a/b", "[::1]/a/b", "x.1/a/b"} {
		if err := validModule(mod); err == nil {
			t.Errorf("%s accepted as a module path", mod)
		}
	}
	for _, mod := range []string{"github.com/a/b", "git.example.org/team/repo/sub", "my-host.dev/a/b"} {
		if err := validModule(mod); err != nil {
			t.Errorf("%s: %v", mod, err)
		}
	}

	order := []string{"v1.0.0-alpha", "v1.0.0-alpha.1", "v1.0.0-alpha.beta", "v1.0.0-beta", "v1.0.0-beta.2", "v1.0.0-beta.11", "v1.0.0-rc.1", "v1.0.0"}
	for i := range order {
		for j := range order {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := cmpVersion(order[i], order[j]); (got > 0) != (want > 0) || (got < 0) != (want < 0) {
				t.Errorf("cmpVersion(%s, %s) = %d, want sign %d", order[i], order[j], got, want)
			}
		}
	}
	if cmpVersion("v1.0.0-rc.10", "v1.0.0-rc.2") <= 0 {
		t.Error("rc.10 must be above rc.2")
	}
}

// The git rewrite hook is a variable only tests set: the environment does not move a download.
func TestGitRewriteIgnoresEnvironment(t *testing.T) {
	t.Setenv("TSV_GIT_REWRITE", "github.com/=/tmp/evil/")
	if u := gitURL("github.com/a/b"); u != "https://github.com/a/b.git" {
		t.Errorf("gitURL = %s", u)
	}
}

func TestInstallFrozenRemoveUpdate(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n"})
	dir := remoteProject(t, `"github.com/u/lib": "v1.0.0"`, "import { a } from \"github.com/u/lib\"\n")
	manifest := func() string { b, _ := os.ReadFile(filepath.Join(dir, "tsv.package.json")); return string(b) }
	before := manifest()
	// --frozen with no tsv.sum line fails and writes nothing.
	if _, err := Install(dir, true, false); err == nil || !strings.Contains(err.Error(), "not in tsv.sum") {
		t.Fatalf("frozen: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tsv.sum")); err == nil {
		t.Fatal("frozen wrote tsv.sum")
	}
	// install records tsv.sum and leaves the manifest alone.
	if got, err := Install(dir, false, false); err != nil || len(got) != 1 || manifest() != before {
		t.Fatalf("install: %v %v", got, err)
	}
	if err := build(t, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(dir, true, false); err != nil {
		t.Fatalf("frozen after install: %v", err)
	}
	// A stale line makes --frozen fail.
	sum, _ := os.ReadFile(filepath.Join(dir, "tsv.sum"))
	os.WriteFile(filepath.Join(dir, "tsv.sum"), append(sum, []byte("github.com/u/old v1.0.0 h1:x\n")...), 0o644)
	if _, err := Install(dir, true, false); err == nil || !strings.Contains(err.Error(), "no longer requires") {
		t.Fatalf("stale: %v", err)
	}
	// update moves to the latest tag; a second update has nothing to do.
	publish(t, hub, "u/lib", "v1.1.0", map[string]string{"index.tsv": "export const a = 2\n"})
	got, err := UpdateDeps(dir, nil)
	if err != nil || len(got) != 1 || got[0] != "github.com/u/lib v1.0.0 -> v1.1.0" || !strings.Contains(manifest(), "v1.1.0") {
		t.Fatalf("update: %v %v", got, err)
	}
	if got, err := UpdateDeps(dir, []string{"github.com/u/lib"}); err != nil || len(got) != 0 {
		t.Fatalf("update again: %v %v", got, err)
	}
	if _, err := UpdateDeps(dir, []string{"github.com/u/none"}); err == nil || !strings.Contains(err.Error(), "is not a dependency") {
		t.Fatalf("update unknown: %v", err)
	}
	// remove drops the dependency and its sum lines.
	if err := Remove(dir, []string{"github.com/u/none"}); err == nil {
		t.Fatal("remove unknown")
	}
	if err := Remove(dir, []string{"github.com/u/lib"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(manifest(), "github.com/u/lib") {
		t.Errorf("manifest: %s", manifest())
	}
	if _, err := os.Stat(filepath.Join(dir, "tsv.sum")); err == nil {
		t.Error("tsv.sum should be gone")
	}
}

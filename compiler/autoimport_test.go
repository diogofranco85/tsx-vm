package compiler

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGlobMatch(t *testing.T) {
	cases := []struct {
		pat, name string
		want      bool
	}{
		{"src/**/*.tsv", "src/a.tsv", true},
		{"src/**/*.tsv", "src/x/y/a.tsv", true},
		{"src/*.tsv", "src/x/a.tsv", false},
		{"src/a?.tsv", "src/ab.tsv", true},
		{"src/a?.tsv", "src/a.tsv", false},
		{"**/*.test.tsv", "a.test.tsv", true},
		{"src/**", "src/a/b.tsv", true},
		{"lib/**/*.tsv", "src/a.tsv", false},
	}
	for _, c := range cases {
		if got := globMatch(globSegs(c.pat), strings.Split(c.name, "/")); got != c.want {
			t.Errorf("%s ~ %s = %v", c.pat, c.name, got)
		}
	}
}

func tree(t *testing.T, files ...string) string {
	dir := t.TempDir()
	for _, f := range files {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func rels(dir string, files []string) []string {
	var out []string
	for _, f := range files {
		r, _ := filepath.Rel(dir, f)
		out = append(out, filepath.ToSlash(r))
	}
	return out
}

func TestAutoImportFiles(t *testing.T) {
	dir := tree(t, "src/b.tsv", "src/a.tsv", "src/a.test.tsv", "src/x/c.tsv", "src/legacy/old.tsv", "src/legacy/deep/older.tsv",
		"src/.hidden/h.tsv", "src/vendor/v.tsv", "src/node_modules/n.tsv", "src/notes.txt", "other.tsv")
	cases := []struct {
		name string
		a    AutoImport
		want []string
	}{
		{"nothing without include", AutoImport{Exclude: []string{"src/**"}}, nil},
		{"sorted, skips dot/vendor/node_modules", AutoImport{Include: []string{"src/**/*.tsv"}},
			[]string{"src/a.test.tsv", "src/a.tsv", "src/b.tsv", "src/legacy/deep/older.tsv", "src/legacy/old.tsv", "src/x/c.tsv"}},
		{"test files are not implicit excludes, exclude wins", AutoImport{Include: []string{"src/**/*.tsv", "src/*.tsv"}, Exclude: []string{"src/**/*.test.tsv"}},
			[]string{"src/a.tsv", "src/b.tsv", "src/legacy/deep/older.tsv", "src/legacy/old.tsv", "src/x/c.tsv"}},
		{"directory exclude takes everything below", AutoImport{Include: []string{"src/**/*.tsv"}, Exclude: []string{"src/legacy/**", "src/*.test.tsv"}},
			[]string{"src/a.tsv", "src/b.tsv", "src/x/c.tsv"}},
		{"bare directory exclude", AutoImport{Include: []string{"src/**/*.tsv"}, Exclude: []string{"src/legacy", "src/x"}},
			[]string{"src/a.test.tsv", "src/a.tsv", "src/b.tsv"}},
		{"question mark and no match", AutoImport{Include: []string{"src/?.tsv", "nope/*.tsv"}}, []string{"src/a.tsv", "src/b.tsv"}},
	}
	for _, c := range cases {
		got, err := c.a.Files(dir)
		if err != nil || !reflect.DeepEqual(rels(dir, got), c.want) {
			t.Errorf("%s: got %v (%v), want %v", c.name, rels(dir, got), err, c.want)
		}
	}
}

func TestAutoImportManifestErrors(t *testing.T) {
	cases := []struct{ body, want string }{
		{`"autoImport": []`, `tsv.package.json:3:5: "autoImport" must be an object`},
		{`"autoImport": {"inclde": []}`, `tsv.package.json:3:20: unknown "autoImport" key "inclde"; did you mean "include"?`},
		{`"autoImport": {"include": "src"}`, `tsv.package.json:3:20: "include" must be a list of strings`},
		{`"autoImport": {"include": [1]}`, `tsv.package.json:3:20: "include" must be a list of strings`},
		{`"autoImport": {"include": ["/abs/*.tsv"]}`, `tsv.package.json:3:20: "include" pattern "/abs/*.tsv" must be relative`},
		{`"autoImport": {"include": ["../x/*.tsv"]}`, `tsv.package.json:3:20: "include" pattern "../x/*.tsv" leaves the manifest directory`},
		{`"autoImport": {"exclude": ["src/[.tsv"]}`, `tsv.package.json:3:20: "exclude" pattern "src/[.tsv" is malformed`},
	}
	for _, c := range cases {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "tsv.package.json"), []byte("{\n  \"tsv\": {\n    "+c.body+"\n  }\n}\n"), 0o644)
		_, err := FindProject(dir)
		if err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %s", c.body, err, c.want)
		}
	}
}

const autoIface = "interface R { f(): string }\n"

func autoProject(t *testing.T, manifest string) string {
	dir := tree(t)
	w := func(n, s string) {
		p := filepath.Join(dir, n)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w("tsv.package.json", manifest)
	w("main.tsv", "import { injectable, container } from \"tsv:di\"\nimport { R } from \"./src/r.tsv\"\n@injectable() class C { constructor(public r: R) {} }\nconsole.log(container.resolve(C).r.f())\n")
	w("src/r.tsv", "export interface R { f(): string }\n")
	w("src/impl.tsv", "import { injectable } from \"tsv:di\"\nimport { R } from \"./r.tsv\"\n@injectable() class Impl implements R { f(): string { return \"ok\" } }\n")
	w("src/impl.test.tsv", "console.log(\"test\")\n")
	return dir
}

func buildBytes(t *testing.T, dir string) (string, error) {
	p, err := BuildFile(filepath.Join(dir, "main.tsv"))
	if err != nil {
		return "", err
	}
	b, err := p.Marshal()
	return string(b), err
}

func TestAutoImportEffect(t *testing.T) {
	dir := autoProject(t, "{}")
	os.Remove(filepath.Join(dir, "tsv.package.json"))
	_, err := buildBytes(t, dir)
	if err == nil || !strings.Contains(err.Error(), "no implementation registered for interface R (the class must be part of the program: import its file)") {
		t.Fatalf("without autoImport: %v", err)
	}
	man := func(s string) { os.WriteFile(filepath.Join(dir, "tsv.package.json"), []byte(s), 0o644) }
	man(`{"tsv": {}}`)
	if _, err = buildBytes(t, dir); err == nil || !strings.Contains(err.Error(), "or add it to tsv.autoImport.include in tsv.package.json") {
		t.Fatalf("hint with manifest: %v", err)
	}
	man(`{"tsv": {"autoImport": {"include": ["src/**/*.tsv"]}}}`)
	a, err := buildBytes(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := buildBytes(t, dir); a != b {
		t.Error("two builds differ")
	}
	// exclude wins over include, and an explicit import still works.
	man(`{"tsv": {"autoImport": {"include": ["src/**/*.tsv", "src/impl.tsv"], "exclude": ["src/impl.tsv"]}}}`)
	if _, err = buildBytes(t, dir); err == nil || !strings.Contains(err.Error(), "no implementation") {
		t.Fatalf("excluded file was loaded: %v", err)
	}
	man(`{"tsv": {"autoImport": {"include": ["src/**/*.tsv"], "exclude": ["src/**"]}}}`)
	os.WriteFile(filepath.Join(dir, "main.tsv"), []byte("import \"./src/impl.tsv\"\n"+readFile(t, filepath.Join(dir, "main.tsv"))), 0o644)
	if _, err = buildBytes(t, dir); err != nil {
		t.Fatalf("explicit import of an excluded file: %v", err)
	}
}

func readFile(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAutoImportOrderAndEntry(t *testing.T) {
	dir := tree(t)
	for n, s := range map[string]string{
		"tsv.package.json": `{"tsv": {"autoImport": {"include": ["*.tsv", "z/*.tsv"]}}}`,
		"main.tsv":         "import \"./own.tsv\"\n", "own.tsv": "", "b.tsv": "", "a.tsv": "", "z/c.tsv": "",
	} {
		p := filepath.Join(dir, n)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(s), 0o644)
	}
	mods, err := LoadProgram(filepath.Join(dir, "main.tsv"), osRead)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range mods {
		got = append(got, m.Name)
	}
	// alphabetical by path, before the entry's own import; the entry once, last.
	if want := []string{"a.tsv", "b.tsv", "own.tsv", "z/c.tsv", "main.tsv"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	os.WriteFile(filepath.Join(dir, "a.tsv"), []byte("import \"./b.tsv\"\n"), 0o644)
	mods, _ = LoadProgram(filepath.Join(dir, "main.tsv"), osRead)
	got = nil
	for _, m := range mods {
		got = append(got, m.Name)
	}
	if want := []string{"b.tsv", "a.tsv", "own.tsv", "z/c.tsv", "main.tsv"}; !reflect.DeepEqual(got, want) {
		t.Errorf("post-order: got %v want %v", got, want)
	}
}

func TestAutoImportOfDependencyIgnored(t *testing.T) {
	dir := tree(t)
	os.WriteFile(filepath.Join(dir, "tsv.package.json"), []byte(`{"tsv": {"autoImport": {"include": ["*.tsv"], "bogus": 1}}}`), 0o644)
	m, err := loadManifestWith(filepath.Join(dir, "tsv.package.json"), "x", false)
	if err != nil || m.Auto != nil {
		t.Fatalf("dependency manifest: %v %v", m, err)
	}
}

// An entry that is itself auto-imported (the LSP opens any file as entry) must
// not see a false cycle through a matched file that imports it.
func TestAutoImportEntryIsMatched(t *testing.T) {
	dir := tree(t)
	for n, s := range map[string]string{
		"tsv.package.json":  `{"tsv": {"autoImport": {"include": ["app/**/*.tsv"]}}}`,
		"main.tsv":          "import \"./app/bootstrap.tsv\"\n",
		"app/bootstrap.tsv": "import \"./routes.tsv\"\n",
		"app/routes.tsv":    "import \"./users.tsv\"\n",
		"app/users.tsv":     "export const u = 1\n",
		"app/other.tsv":     "",
	} {
		p := filepath.Join(dir, n)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(s), 0o644)
	}
	for _, e := range []string{"main.tsv", "app/users.tsv", "app/routes.tsv", "app/bootstrap.tsv"} {
		if _, err := LoadProgram(filepath.Join(dir, e), osRead); err != nil {
			t.Errorf("%s: %v", e, err)
		}
	}
	// a real cycle among user imports is still reported
	os.WriteFile(filepath.Join(dir, "app/users.tsv"), []byte("import \"./routes.tsv\"\n"), 0o644)
	_, err := LoadProgram(filepath.Join(dir, "app/users.tsv"), osRead)
	if err == nil || !strings.Contains(err.Error(), "import cycle") {
		t.Errorf("want cycle, got %v", err)
	}
}

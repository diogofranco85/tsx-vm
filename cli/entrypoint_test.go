package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEntrypointDefaultsAndArgs(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": `{"entrypoint":"./src/main.tsv"}`,
		"src/main.tsv":     "console.log(\"args=\" + process.argv.slice(1).join(\",\"))\n",
		"other.tsv":        "console.log(\"other\")\n",
	})
	sub := filepath.Join(d, "src")
	for _, dir := range []string{d, sub} { // the nearest manifest, from any folder below it
		if out := inDir(t, dir, "run", "--", "a", "b"); !strings.Contains(out, "args=a,b") {
			t.Errorf("run -- in %s: %q", dir, out)
		}
	}
	if out := inDir(t, d, "run"); !strings.Contains(out, "args=\n") {
		t.Errorf("run: %q", out)
	}
	if out := inDir(t, d, "run", "other.tsv"); !strings.Contains(out, "other") {
		t.Errorf("an explicit file wins: %q", out)
	}
	inDir(t, d, "build")
	if _, err := os.Stat(filepath.Join(d, "src", "main.tsvc")); err != nil {
		t.Errorf("build without a file: %v", err)
	}
	bare := project(t, map[string]string{"tsv.package.json": `{}`})
	for _, cmd := range []string{"run", "build", "dev"} {
		if _, errs, code := inDirFail(t, bare, cmd); code == 0 || !strings.Contains(errs, `add "entrypoint"`) {
			t.Errorf("%s without a file or entrypoint: code %d %q", cmd, code, errs)
		}
	}
}

func TestEntrypointRules(t *testing.T) {
	cases := []struct{ name, manifest, want string }{
		{"library", `{"type":"library","entrypoint":"./m.tsv"}`, `does not apply to a library`},
		{"workspace", `{"type":"workspace","members":["a"],"entrypoint":"./m.tsv"}`, `does not apply to a workspace`},
		{"missing", `{"entrypoint":"./nope.tsv"}`, "does not exist"},
		{"outside", `{"entrypoint":"../m.tsv"}`, "inside the project"},
		{"extension", `{"entrypoint":"./m.txt"}`, "relative .tsv path"},
	}
	for _, c := range cases {
		d := project(t, map[string]string{"tsv.package.json": c.manifest, "m.tsv": "console.log(1)\n"})
		if _, errs, code := inDirFail(t, d, "run"); code == 0 || !strings.Contains(errs, c.want) || !strings.Contains(errs, "tsv.package.json:1:") {
			t.Errorf("%s: code %d %q", c.name, code, errs)
		}
	}
}

func TestLibraryBuildWithoutFileUsesMain(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": `{"type":"library","main":"src/lib.tsv"}`,
		"src/lib.tsv":      "export function f(): number { return 1 }\n",
	})
	inDir(t, d, "build", "--lib")
	if _, err := os.Stat(filepath.Join(d, "src", "lib.tsvl")); err != nil {
		t.Error(err)
	}
}

func TestToolWithEntrypointNeedsNoBin(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": `{"name":"o/hi","type":"tool","entrypoint":"./m.tsv"}`,
		"m.tsv":            "console.log(5)\n",
	})
	if out := inDir(t, d, "run"); !strings.Contains(out, "5") {
		t.Errorf("%q", out)
	}
}

func TestProjectAPIBuildsFromItsEntrypoint(t *testing.T) {
	out := t.TempDir()
	_, errs, code := inDirFail(t, "../examples/project-api", "build", "--out-dir", out)
	if code != 0 {
		t.Fatalf("%s", errs)
	}
	if _, err := os.Stat(filepath.Join(out, "main.tsvc")); err != nil {
		t.Error(err)
	}
}

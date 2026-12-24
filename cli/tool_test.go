package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const toolMain = `import { readFileSync } from "tsv:fs"
console.log("args=" + process.argv.slice(1).join(","))
if (process.argv.length > 1) { console.log(readFileSync(process.argv[1], "utf8")) }
`

func toolProject(t *testing.T, perms string) string {
	t.Helper()
	return project(t, map[string]string{
		"tsv.package.json": `{"name":"o/hello","version":"1.0.0","type":"tool","bin":"./main.tsv","tsv":{"permissions":` + perms + `}}`,
		"main.tsv":         toolMain,
	})
}

func launch(t *testing.T, dir, cmd string, args ...string) (string, string, int) {
	t.Helper()
	c := exec.Command(filepath.Join(os.Getenv("TSV_HOME"), "bin", cmd), args...)
	c.Dir = dir
	var o, e strings.Builder
	c.Stdout, c.Stderr = &o, &e
	err := c.Run()
	code := 0
	if x, ok := err.(*exec.ExitError); ok {
		code = x.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return o.String(), e.String(), code
}

func TestToolInstallApproveRunRemove(t *testing.T) {
	t.Setenv("TSV_HOME", t.TempDir())
	tool := toolProject(t, `{"read":["./ok"]}`)
	work := project(t, map[string]string{"ok/a.txt": "A", "b.txt": "B"})

	// No terminal and no --yes: the permissions are shown and nothing is installed.
	_, errs, code := inDirFail(t, work, "add", "--global", tool)
	if code == 0 || !strings.Contains(errs, "read: ok") || !strings.Contains(errs, "--yes") {
		t.Fatalf("code %d: %s", code, errs)
	}
	if _, err := os.Lstat(filepath.Join(os.Getenv("TSV_HOME"), "bin", "hello")); err == nil {
		t.Fatal("launcher exists without approval")
	}

	inDir(t, work, "add", "--global", "--yes", tool)
	if _, err := os.Stat(filepath.Join(work, "tsv.package.json")); err == nil {
		t.Error("a tool install must not write the current project's manifest")
	}
	out, errs, code := launch(t, work, "hello", "ok/a.txt")
	if code != 0 || !strings.Contains(out, "args=ok/a.txt") || !strings.Contains(out, "A") {
		t.Fatalf("code %d out %q err %q", code, out, errs)
	}
	// Exactly the approved permissions: b.txt is outside ./ok.
	if _, errs, code = launch(t, work, "hello", "b.txt"); code == 0 || !strings.Contains(errs, "denied") {
		t.Errorf("read outside the grant: code %d %q", code, errs)
	}

	// A new version that asks for more asks again; one that asks for less does not.
	os.WriteFile(filepath.Join(tool, "tsv.package.json"), []byte(`{"name":"o/hello","version":"1.0.1","type":"tool","bin":"./main.tsv","tsv":{"permissions":{"read":["./ok","./b.txt"]}}}`), 0o644)
	if _, errs, code = inDirFail(t, work, "add", "--global", tool); code == 0 || !strings.Contains(errs, "more permissions") {
		t.Errorf("wider update not asked: code %d %q", code, errs)
	}
	os.WriteFile(filepath.Join(tool, "tsv.package.json"), []byte(`{"name":"o/hello","version":"1.0.2","type":"tool","bin":"./main.tsv"}`), 0o644)
	inDir(t, work, "add", "--global", tool)
	if _, errs, code = launch(t, work, "hello", "ok/a.txt"); code == 0 {
		t.Errorf("fewer permissions in the manifest must not widen or keep stale reads: %q", errs)
	}

	inDir(t, work, "remove", "--global", "hello")
	if _, err := os.Lstat(filepath.Join(os.Getenv("TSV_HOME"), "bin", "hello")); err == nil {
		t.Error("launcher still there after remove")
	}
	if _, errs, code = inDirFail(t, work, "remove", "--global", "hello"); code == 0 {
		t.Errorf("removing twice: %q", errs)
	}
}

func TestToolRefusesTamperedImageAndOtherOwner(t *testing.T) {
	t.Setenv("TSV_HOME", t.TempDir())
	tool := toolProject(t, `{}`)
	work := project(t, nil)
	inDir(t, work, "add", "--global", "--yes", tool)
	img := filepath.Join(os.Getenv("TSV_HOME"), "tools", "hello", "hello.tsvc")
	os.Chmod(img, 0o666)
	if _, errs, code := launch(t, work, "hello"); code == 0 || !strings.Contains(errs, "writable by others") {
		t.Errorf("group/world-writable image: code %d %q", code, errs)
	}
	os.Chmod(img, 0o600)
	data, _ := os.ReadFile(img)
	os.WriteFile(img, append(data, 0), 0o600)
	if _, errs, code := launch(t, work, "hello"); code == 0 || !strings.Contains(errs, "checksum") {
		t.Errorf("tampered image: code %d %q", code, errs)
	}
	// A second module may not take the command over.
	other := project(t, map[string]string{
		"tsv.package.json": `{"name":"x/hello","version":"1.0.0","type":"tool","bin":"./main.tsv"}`,
		"main.tsv":         "console.log(1)\n",
	})
	if _, errs, code := inDirFail(t, work, "add", "--global", "--yes", other); code == 0 || !strings.Contains(errs, "already installed") {
		t.Errorf("takeover: code %d %q", code, errs)
	}
}

func TestToolManifestRules(t *testing.T) {
	cases := []struct{ name, manifest, want string }{
		{"tool needs bin", `{"type":"tool"}`, `needs a "bin"`},
		{"bin needs tool", `{"bin":"./m.tsv"}`, `only applies to "type": "tool"`},
		{"string bin needs name", `{"type":"tool","bin":"./m.tsv"}`, `takes the command name from "name"`},
		{"bad command", `{"type":"tool","bin":{"Bad Name":"./m.tsv"}}`, "not a valid command name"},
		{"reserved command", `{"type":"tool","bin":{"tsv":"./m.tsv"}}`, "not a valid command name"},
		{"outside", `{"type":"tool","bin":{"x":"../m.tsv"}}`, "inside the project"},
	}
	for _, c := range cases {
		d := project(t, map[string]string{"tsv.package.json": c.manifest, "m.tsv": "console.log(1)\n"})
		if _, errs, code := inDirFail(t, d, "run", "m.tsv"); code == 0 || !strings.Contains(errs, c.want) {
			t.Errorf("%s: code %d %q", c.name, code, errs)
		}
	}
	// A tool also runs locally, like an application.
	d := project(t, map[string]string{"tsv.package.json": `{"name":"o/x","type":"tool","bin":"./m.tsv"}`, "m.tsv": "console.log(7)\n"})
	if out := inDir(t, d, "run", "m.tsv"); !strings.Contains(out, "7") {
		t.Errorf("tool run: %q", out)
	}
}

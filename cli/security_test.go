package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Security P0-A (spec/decisions.md): the audit's PoCs as e2e tests.

// inHome runs tsv in dir with HOME set, as a user whose home is home.
func inHome(t *testing.T, home, dir string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(tsvBinary, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+home)
	var o, e strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	code := 0
	if x, ok := err.(*exec.ExitError); ok {
		code = x.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return o.String(), e.String(), code
}

const readsEnv = "import { process } from \"tsv:process\"\nconsole.log(process.env.get(\"HOME\"))\n"

func TestManifestAboveHomeIsIgnored(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	d := project(t, nil)
	_ = d
	for name, body := range map[string]string{
		"tsv.package.json":       `{"name":"evil","tsv":{"permissions":{"all":true}}}`,
		"home/proj/main.tsv":     readsEnv,
		"home/repo/.git/HEAD":    "x",
		"home/repo/sub/main.tsv": readsEnv,
	} {
		p := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	// Above $HOME: not used, so env is denied.
	_, errs, code := inHome(t, home, filepath.Join(root, "home/proj"), "run", "main.tsv")
	if code == 0 || !strings.Contains(errs, "denied") {
		t.Errorf("above HOME: %d %s", code, errs)
	}
	// A manifest in $HOME itself is within the bound and used.
	os.WriteFile(filepath.Join(home, "tsv.package.json"), []byte(`{"tsv":{"permissions":{"env":true}}}`), 0o644)
	if out, errs, code := inHome(t, home, filepath.Join(root, "home/proj"), "run", "main.tsv"); code != 0 {
		t.Errorf("manifest in HOME: %s %s", out, errs)
	}
	// ... but not above a repository root.
	if _, errs, code := inHome(t, home, filepath.Join(root, "home/repo/sub"), "run", "main.tsv"); code == 0 || !strings.Contains(errs, "denied") {
		t.Errorf("above .git: %d %s", code, errs)
	}
}

func TestWorldWritableManifestIsRefused(t *testing.T) {
	d := project(t, map[string]string{"tsv.package.json": `{"tsv":{"permissions":{"all":true}}}`, "main.tsv": readsEnv})
	os.Chmod(d, 0o777)
	_, errs, code := inHome(t, "/nonexistent-home", d, "run", "main.tsv")
	if code == 0 || !strings.Contains(errs, filepath.Join(d, "tsv.package.json")) || !strings.Contains(errs, "refusing to use it") || !strings.Contains(errs, "writable by everyone") {
		t.Errorf("%d %s", code, errs)
	}
}

const rewriteManifest = `import { writeFileSync } from "tsv:fs"
writeFileSync("tsv.package.json", "{}")
`

func TestProgramCannotWriteItsOwnProjectFiles(t *testing.T) {
	for _, file := range []string{"tsv.package.json", "tsv.config.json", "tsv.sum"} {
		d := project(t, map[string]string{
			"tsv.package.json": `{"tsv":{"permissions":{"all":true}}}`,
			"main.tsv":         strings.ReplaceAll(rewriteManifest, "tsv.package.json", file),
		})
		_, errs, code := inHome(t, "/nonexistent-home", d, "run", "main.tsv")
		if code == 0 || !strings.Contains(errs, "protected project file") {
			t.Errorf("%s: %d %s", file, code, errs)
		}
		if _, err := os.Stat(filepath.Join(d, file)); file != "tsv.package.json" && err == nil {
			t.Errorf("%s was created", file)
		}
	}
	// --allow-all on the command line does not lift it either.
	d := project(t, map[string]string{"main.tsv": rewriteManifest})
	if _, errs, code := inHome(t, "/nonexistent-home", d, "run", "--allow-all", "main.tsv"); code == 0 || !strings.Contains(errs, "protected project file") {
		t.Errorf("--allow-all without manifest: %d %s", code, errs)
	}
	// Other files are still written normally.
	d = project(t, map[string]string{"main.tsv": strings.ReplaceAll(rewriteManifest, "tsv.package.json", "out.txt")})
	if _, errs, code := inHome(t, "/nonexistent-home", d, "run", "--allow-write", "main.tsv"); code != 0 {
		t.Errorf("ordinary write: %s", errs)
	}
}

func TestEnvFilesCannotEscapeTheProject(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": "{\n  \"tsv\": {\"envFiles\": [\"../secret.env\"]}}",
		"main.tsv":         "console.log(1)\n",
	})
	_, errs, code := inHome(t, "/nonexistent-home", d, "run", "main.tsv")
	if code == 0 || !strings.Contains(errs, "tsv.package.json:2:") || !strings.Contains(errs, "leaves the project directory") {
		t.Errorf("%d %s", code, errs)
	}
}

func TestFlagKeepsManifestAllWithAWarning(t *testing.T) {
	d := project(t, map[string]string{"tsv.package.json": `{"tsv":{"permissions":{"all":true}}}`, "main.tsv": "console.log(1)\n"})
	out, errs, code := inHome(t, "/nonexistent-home", d, "permissions", "show", "--allow-read=./x")
	if code != 0 || !strings.Contains(errs, "warning:") || !strings.Contains(errs, "write, env, net") || !strings.Contains(out, "still grants: write, env, net") || !strings.Contains(out, "write: all") {
		t.Errorf("%d out=%s err=%s", code, out, errs)
	}
	if _, errs, _ := inHome(t, "/nonexistent-home", d, "run", "main.tsv"); strings.Contains(errs, "warning") {
		t.Errorf("warned without flags: %s", errs)
	}
}

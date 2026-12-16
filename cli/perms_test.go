package main_test

import (
	"os/exec"
	"strings"
	"testing"
)

const permManifest = `{"tsv":{"permissions":{
  "read": ["./data"],
  "profiles": {"dev": {"env": ["PORT"]}, "test": {"env": ["T"]}}}}}`

func TestPermissionsCommands(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": permManifest,
		"a.tsv":            "import { readFileSync } from \"tsv:fs\"\nconsole.log(readFileSync(\"x\", \"utf8\"))\n",
	})
	// list and show run in the project dir.
	out := inDir(t, d, "permissions", "list")
	for _, w := range []string{"profile: dev", "profile: test"} {
		if !strings.Contains(out, w) {
			t.Errorf("list: %q missing in %s", w, out)
		}
	}
	out = inDir(t, d, "permissions", "show", "--permission-profile=dev", "--allow-net=a.com")
	for _, w := range []string{"profile: dev", "read: " + d + "/data", "env: PORT", "net: a.com", "write: none", "import: all"} {
		if !strings.Contains(out, w) {
			t.Errorf("show: %q missing in %s", w, out)
		}
	}
	// A flag replaces that kind entirely.
	out = inDir(t, d, "permissions", "show", "--allow-read=/z")
	if !strings.Contains(out, "read: /z\n") {
		t.Errorf("flag replaces: %s", out)
	}
	if out = inDir(t, d, "permissions", "show", "--allow-all"); !strings.Contains(out, "read: all") {
		t.Error(out)
	}
	if o := inDir(t, d, "permissions", "describe"); !strings.Contains(o, "--allow-import") {
		t.Error(o)
	}
	// check: the fs module links every fs native, so write is reachable and not granted.
	o, errs, code := inDirFail(t, d, "permissions", "check", "a.tsv")
	if code == 0 || !strings.Contains(o, "Fs.readFile") || !strings.Contains(o, "; granted") ||
		!strings.Contains(o, "uses write: ") || !strings.Contains(o, "not granted (--allow-write or permissions.write in tsv.package.json)") {
		t.Errorf("check: %d %s %s", code, o, errs)
	}
	if o := inDir(t, d, "permissions", "check", "--allow-write", "a.tsv"); strings.Contains(o, "not granted") {
		t.Errorf("check with write: %s", o)
	}
	_, errs, code = inDirFail(t, d, "permissions", "show", "--permission-profile=nope")
	if code == 0 || !strings.Contains(errs, `unknown permission profile "nope" in tsv.package.json; it declares: dev, test`) {
		t.Errorf("unknown profile: %d %s", code, errs)
	}
}

func TestRunProfileAndFlagOverride(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": `{"tsv":{"permissions":{"env":["A"],"profiles":{"dev":{"env":["B"]}}}}}`,
		"a.tsv":            "import { process } from \"tsv:process\"\nconsole.log(process.env.get(\"A\"), process.env.get(\"B\"))\n",
	})
	_, errs, code := inDirFail(t, d, "run", "a.tsv")
	if code == 0 || !strings.Contains(errs, `env access to "B" denied; run with --allow-env=B or add it to permissions.env in tsv.package.json`) {
		t.Errorf("base denies B: %d %s", code, errs)
	}
	if o := inDir(t, d, "run", "--permission-profile=dev", "a.tsv"); !strings.Contains(o, "null null") {
		t.Errorf("dev: %s", o)
	}
	// the flag replaces the manifest's env grant: A is now denied.
	_, errs, code = inDirFail(t, d, "run", "--allow-env=B", "a.tsv")
	if code == 0 || !strings.Contains(errs, `env access to "A" denied`) {
		t.Errorf("override: %d %s", code, errs)
	}
	_, errs, code = inDirFail(t, d, "run", "--permission-profile=zzz", "a.tsv")
	if code == 0 || !strings.Contains(errs, `unknown permission profile "zzz"`) {
		t.Errorf("unknown: %s", errs)
	}
}

func TestTestUsesTestProfile(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": permManifest,
		"a.test.tsv":       "import { test, expect } from \"tsv:test\"\nimport { process } from \"tsv:process\"\ntest(\"env\", () => { expect(process.env.get(\"T\")).toBe(null) })\ntest(\"other\", () => { expect(process.env.get(\"Z\")).toBe(null) })\n",
	})
	out, code := tsvTest(t, d, "--no-doctests")
	if code == 0 || !strings.Contains(out, `env access to "Z" denied`) || strings.Contains(out, `access to "T"`) {
		t.Errorf("the test profile grants T only: %d %s", code, out)
	}
}

func TestImportDenial(t *testing.T) {
	files := func(perm string) map[string]string {
		return map[string]string{
			"tsv.package.json": `{"tsv":{"dependencies":{"github.com/u/lib":"v1.0.0"}` + perm + `}}`,
			"m.tsv":            "import { x } from \"github.com/u/lib\"\nconsole.log(x)\n",
		}
	}
	d := project(t, files(`,"permissions":{"import":["gitlab.com"]}`))
	_, errs, code := inDirFail(t, d, "run", "m.tsv")
	if code == 0 || !strings.Contains(errs, "m.tsv:1:19: ") || !strings.Contains(errs, `import of remote module "github.com/u/lib" is not allowed; run with --allow-import=github.com or list "github.com" in permissions.import of tsv.package.json`) {
		t.Errorf("denial: %d %s", code, errs)
	}
	// The flag replaces the manifest list: github.com passes the gate (and fails later, offline).
	_, errs, _ = inDirFail(t, d, "run", "--allow-import=github.com", "m.tsv")
	if strings.Contains(errs, "is not allowed") {
		t.Errorf("flag should allow: %s", errs)
	}
	// With no import key nothing is restricted.
	d = project(t, files(""))
	_, errs, _ = inDirFail(t, d, "run", "m.tsv")
	if strings.Contains(errs, "is not allowed") {
		t.Errorf("default allows: %s", errs)
	}
}

func TestManifestPermissionErrorPosition(t *testing.T) {
	d := project(t, map[string]string{"tsv.package.json": "{\"tsv\":{\"permissions\":{\n  \"raed\": true}}}", "a.tsv": "console.log(1)\n"})
	_, errs, code := inDirFail(t, d, "run", "a.tsv")
	if code == 0 || !strings.Contains(errs, "tsv.package.json:2:3: unknown \"permissions\" key \"raed\"") {
		t.Errorf("%d %s", code, errs)
	}
}

// inDir runs tsv in dir and requires success.
func inDir(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, errs, code := inDirFail(t, dir, args...)
	if code != 0 {
		t.Fatalf("tsv %v exited %d: %s", args, code, errs)
	}
	return out
}

func inDirFail(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(tsvBinary, args...)
	cmd.Dir = dir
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

func TestTestPathsOfDifferentManifestsAreRejected(t *testing.T) {
	d := project(t, map[string]string{"a/tsv.package.json": "{}", "a/x.test.tsv": "", "b/tsv.package.json": "{}", "b/y.test.tsv": ""})
	_, errs, code := inDirFail(t, d, "test", "a", "b")
	if code == 0 || !strings.Contains(errs, "belong to different tsv.package.json files") {
		t.Errorf("%d %s", code, errs)
	}
}

func TestSysPermission(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": `{"tsv":{"permissions":{"sys":["hostname"],"profiles":{"dev":{"sys":["uptime"]}}}}}`,
		"a.tsv":            "import { hostname, uptime } from \"tsv:os\"\nconsole.log(hostname().length > 0)\nconsole.log(uptime() > 0)\n",
	})
	if o := inDir(t, d, "permissions", "show", "--permission-profile=dev"); !strings.Contains(o, "sys: hostname, uptime") {
		t.Errorf("show: %s", o)
	}
	_, errs, code := inDirFail(t, d, "run", "a.tsv")
	if code == 0 || !strings.Contains(errs, `sys access to "uptime" denied; run with --allow-sys=uptime or add it to permissions.sys in tsv.package.json`) {
		t.Errorf("denied: %d %s", code, errs)
	}
	if o := inDir(t, d, "run", "--permission-profile=dev", "a.tsv"); !strings.Contains(o, "true\ntrue") {
		t.Errorf("profile: %s", o)
	}
	if o := inDir(t, d, "run", "--allow-sys", "a.tsv"); !strings.Contains(o, "true\ntrue") {
		t.Errorf("flag: %s", o)
	}
	if o := inDir(t, d, "run", "--allow-all", "a.tsv"); !strings.Contains(o, "true\ntrue") {
		t.Errorf("all: %s", o)
	}
	if o := inDir(t, d, "permissions", "check", "a.tsv"); !strings.Contains(o, "uses sys: Os.cpuModels") || !strings.Contains(o, "; granted") {
		t.Errorf("check: %s", o)
	}
	if o, _, code := inDirFail(t, d, "permissions", "check", "--allow-sys=", "a.tsv"); code == 0 || !strings.Contains(o, "not granted (--allow-sys or permissions.sys") {
		t.Errorf("check without grant: %d %s", code, o)
	}
	if _, errs, code := inDirFail(t, d, "run", "--allow-sys=nope", "a.tsv"); code == 0 || !strings.Contains(errs, `unknown name "nope"`) {
		t.Errorf("bad scope: %s", errs)
	}
	if o := inDir(t, d, "permissions", "describe"); !strings.Contains(o, "--allow-sys") {
		t.Error(o)
	}
}

func TestRunPermission(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": `{"tsv":{"permissions":{"run":["echo"],"profiles":{"dev":{"run":["./tool"]}}}}}`,
		"a.tsv":            "import { spawnSync } from \"tsv:child_process\"\nconsole.log(spawnSync(\"echo\", [\"hi\"]).stdout.toString().trim())\n",
		"b.tsv":            "import { spawnSync } from \"node:child_process\"\nconsole.log(spawnSync(\"cat\", [], { input: \"x\" }).stdout.toString())\n",
	})
	if o := inDir(t, d, "permissions", "show", "--permission-profile=dev"); !strings.Contains(o, "run: echo, "+d+"/tool") {
		t.Errorf("show: %s", o)
	}
	if o := inDir(t, d, "run", "a.tsv"); !strings.Contains(o, "hi") {
		t.Errorf("manifest: %s", o)
	}
	_, errs, code := inDirFail(t, d, "run", "b.tsv")
	if code == 0 || !strings.Contains(errs, `run access to "cat" denied; run with --allow-run=cat or add it to permissions.run in tsv.package.json`) {
		t.Errorf("denied: %d %s", code, errs)
	}
	if o := inDir(t, d, "run", "--allow-run=cat", "b.tsv"); !strings.Contains(o, "x") {
		t.Errorf("flag: %s", o)
	}
	if o := inDir(t, d, "run", "--allow-run", "b.tsv"); !strings.Contains(o, "x") {
		t.Errorf("bare flag: %s", o)
	}
	if o := inDir(t, d, "run", "--allow-all", "b.tsv"); !strings.Contains(o, "x") {
		t.Errorf("all: %s", o)
	}
	if o := inDir(t, d, "permissions", "check", "a.tsv"); !strings.Contains(o, "uses run: Child.runSync") || !strings.Contains(o, "; granted") {
		t.Errorf("check: %s", o)
	}
	if o, _, code := inDirFail(t, d, "permissions", "check", "--allow-run=", "a.tsv"); code == 0 || !strings.Contains(o, "not granted (--allow-run or permissions.run") {
		t.Errorf("check without grant: %d %s", code, o)
	}
	if o := inDir(t, d, "permissions", "describe"); !strings.Contains(o, "--allow-run") {
		t.Error(o)
	}
}

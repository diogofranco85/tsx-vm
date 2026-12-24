package main_test

import (
	"strings"
	"testing"
)

func wsProject(t *testing.T, bTest string) string {
	return project(t, map[string]string{
		"tsv.package.json":            `{"type":"workspace","members":["packages/*"]}`,
		"packages/a/tsv.package.json": `{"name":"acme/a"}`,
		"packages/a/main.tsv":         "import { b } from \"acme/b\"\nconsole.log(`b=${b}`)\n",
		"packages/b/tsv.package.json": `{"name":"acme/b","type":"library","main":"src/main.tsv"}`,
		"packages/b/src/main.tsv":     "export const b = 41\n",
		"packages/b/b.test.tsv":       bTest,
	})
}

const okTest = "import { test, expect } from \"tsv:test\"\nimport { b } from \"./src/main.tsv\"\ntest(\"b\", () => { expect(b).toBe(41) })\n"

func TestWorkspaceCommands(t *testing.T) {
	d := wsProject(t, okTest)
	if out := inDir(t, d+"/packages/a", "run", "main.tsv"); !strings.Contains(out, "b=41") {
		t.Errorf("member import: %q", out)
	}
	for _, args := range [][]string{{"run", "x.tsv"}, {"build", "x.tsv"}, {"build", "--lib", "x.tsv"}} {
		if _, errs, code := inDirFail(t, d, args...); code == 0 || !strings.Contains(errs, "workspace") {
			t.Errorf("%v at the root: code %d %q", args, code, errs)
		}
	}
	out := inDir(t, d, "test")
	if !strings.Contains(out, "1 passed") || !strings.Contains(out, "Tests") {
		t.Errorf("workspace test: %q", out)
	}
	d = wsProject(t, strings.Replace(okTest, "toBe(41)", "toBe(1)", 1))
	if _, errs, code := inDirFail(t, d, "test"); code == 0 || !strings.Contains(errs, "1 of 2 workspace members") {
		t.Errorf("failing member: code %d %q", code, errs)
	}
}

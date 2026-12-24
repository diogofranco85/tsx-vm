package main_test

import (
	"strings"
	"testing"
)

const addFn = "export function f(): number { return 1 }\n"

func TestProjectTypeGatesCommands(t *testing.T) {
	cases := []struct {
		name, manifest string
		args           []string
		fail           string // "" = must succeed
	}{
		{"default is application: build ok", `{}`, []string{"build", "a.tsv"}, ""},
		{"application refuses --lib", `{}`, []string{"build", "--lib", "a.tsv"}, `add "type": "library"`},
		{"application refuses publish", `{"name":"o/p","version":"1.0.0","repository":"ghcr.io/o/p"}`, []string{"publish", "--dry-run"}, `add "type": "library"`},
		{"library builds --lib", `{"type":"library"}`, []string{"build", "--lib", "a.tsv"}, ""},
		{"library refuses build", `{"type":"library"}`, []string{"build", "a.tsv"}, `"type": "library"`},
		{"library refuses run", `{"type":"library"}`, []string{"run", "a.tsv"}, `"type": "library"`},
		{"library refuses dev", `{"type":"library"}`, []string{"dev", "a.tsv"}, `"type": "library"`},
		{"unknown type", `{"type":"app"}`, []string{"build", "a.tsv"}, `unknown project type "app"`},
	}
	for _, c := range cases {
		d := project(t, map[string]string{"tsv.package.json": c.manifest, "a.tsv": addFn})
		_, errs, code := inDirFail(t, d, c.args...)
		if c.fail == "" && code != 0 || c.fail != "" && (code == 0 || !strings.Contains(errs, c.fail)) {
			t.Errorf("%s: code %d, stderr %q", c.name, code, errs)
		}
	}
}

// A folder with its own manifest is its own project.
func TestNestedManifestOwnType(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json":          `{"type":"library"}`,
		"examples/tsv.package.json": `{}`,
		"examples/a.tsv":            addFn,
	})
	inDir(t, d+"/examples", "build", "a.tsv")
}

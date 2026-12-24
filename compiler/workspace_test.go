package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func wsFiles() map[string]string {
	return map[string]string{
		"tsv.package.json":            `{"type":"workspace","members":["packages/*"]}`,
		"packages/a/tsv.package.json": `{"name":"acme/a","tsv":{"dependencies":{"github.com/u/lib":"v1.0.0"}}}`,
		"packages/a/main.tsv":         "import { b } from \"acme/b\"\nimport { deep } from \"acme/b/sub/deep\"\nimport { a } from \"github.com/u/lib\"\nconsole.log(b + deep + a)\n",
		"packages/b/tsv.package.json": `{"name":"acme/b","type":"library","main":"src/main.tsv","tsv":{"dependencies":{"github.com/u/other":"v1.0.0"}}}`,
		"packages/b/src/main.tsv":     "import { o } from \"github.com/u/other\"\nexport const b = o\n",
		"packages/b/sub/deep.tsv":     "export const deep = 10\n",
	}
}

func TestWorkspaceSharedSumVendorAndMemberImports(t *testing.T) {
	hub := remoteEnv(t)
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 100\n"})
	publish(t, hub, "u/other", "v1.0.0", map[string]string{"index.tsv": "export const o = 1\n"})
	d := t.TempDir()
	writeTree(t, d, wsFiles())

	if _, err := InstallWith(d, false, false, false); err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(d, "tsv.sum"))
	if err != nil || !strings.Contains(string(sum), "github.com/u/lib") || !strings.Contains(string(sum), "github.com/u/other") {
		t.Fatalf("root tsv.sum: %q %v", sum, err)
	}
	for _, m := range []string{"github.com/u/lib@v1.0.0", "github.com/u/other@v1.0.0"} {
		if _, err := os.Stat(filepath.Join(d, "vendor", filepath.FromSlash(m))); err != nil {
			t.Errorf("vendor/%s: %v", m, err)
		}
	}
	for _, m := range []string{"a", "b"} {
		for _, f := range []string{"tsv.sum", "vendor"} {
			if _, err := os.Stat(filepath.Join(d, "packages", m, f)); err == nil {
				t.Errorf("member %s has its own %s", m, f)
			}
		}
	}
	if _, err := BuildFile(filepath.Join(d, "packages", "a", "main.tsv")); err != nil {
		t.Fatalf("build member: %v", err)
	}
	publish(t, hub, "u/more", "v1.0.0", map[string]string{"index.tsv": "export const m = 1\n"})
	if _, err := Add(filepath.Join(d, "packages", "a"), "github.com/u/more", "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	sum, _ = os.ReadFile(filepath.Join(d, "tsv.sum"))
	for _, m := range []string{"u/lib", "u/other", "u/more"} {
		if !strings.Contains(string(sum), "github.com/"+m) {
			t.Errorf("tsv.sum lost %s: %s", m, sum)
		}
	}
	if _, err := Add(d, "github.com/u/lib", "v1.0.0"); err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Errorf("add at the root: %v", err)
	}
	if _, err := InstallWith(d, true, false, false); err != nil {
		t.Errorf("frozen: %v", err)
	}
}

func TestWorkspaceManifestRules(t *testing.T) {
	cases := []struct{ name, manifest, want string }{
		{"needs members", `{"type":"workspace"}`, `needs "members"`},
		{"members need workspace", `{"members":["a"]}`, `only applies to "type": "workspace"`},
		{"no dependencies", `{"type":"workspace","members":["a"],"tsv":{"dependencies":{"github.com/u/x":"v1.0.0"}}}`, "no dependencies of its own"},
		{"escaping pattern", `{"type":"workspace","members":["../x"]}`, "inside the workspace"},
	}
	for _, c := range cases {
		d := t.TempDir()
		writeTree(t, d, map[string]string{"tsv.package.json": c.manifest})
		if _, err := FindProject(d); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	d := t.TempDir()
	f := wsFiles()
	f["packages/b/tsv.package.json"] = `{"name":"acme/a"}`
	writeTree(t, d, f)
	p, err := FindProject(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Manifest.MemberManifests(); err == nil || !strings.Contains(err.Error(), "unique") {
		t.Errorf("duplicate names: %v", err)
	}
}

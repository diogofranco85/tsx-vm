package compiler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func TestPermsGrow(t *testing.T) {
	rd := func(s ...string) vm.Permissions { return vm.Permissions{Read: s} }
	cases := []struct {
		name      string
		old, next vm.Permissions
		grow      bool
	}{
		{"same", rd("a"), rd("a"), false},
		{"fewer", rd("a", "b"), rd("a"), false},
		{"more", rd("a"), rd("a", "b"), true},
		{"whole covers", rd(""), rd("a"), false},
		{"new class", rd("a"), vm.Permissions{Net: []string{"x"}}, true},
		{"all covers", vm.AllowAll(), rd("a"), false},
		{"all grows", rd("a"), vm.AllowAll(), true},
	}
	for _, c := range cases {
		if got := PermsGrow(c.old, c.next); got != c.grow {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// A global add of a git tool is resolved in a scratch project: the tool is
// found and planned, a plain package is not a tool, and nothing is written
// to the working directory.
func TestPrepareToolFromGit(t *testing.T) {
	hub := remoteEnv(t)
	t.Setenv("TSV_HOME", t.TempDir())
	publish(t, hub, "u/tool", "v1.2.0", map[string]string{
		"tsv.package.json": `{"name":"u/tool","version":"1.2.0","type":"tool","bin":{"tl":"./main.tsv"},"tsv":{"permissions":{"net":["example.com"]}}}`,
		"main.tsv":         "console.log(1)\n",
	})
	publish(t, hub, "u/lib", "v1.0.0", map[string]string{"index.tsv": "export const a = 1\n"})
	wd := t.TempDir()
	t.Chdir(wd)
	p, err := PrepareTool("github.com/u/tool", "")
	if err != nil || p == nil {
		t.Fatalf("%v %v", p, err)
	}
	if p.Version != "v1.2.0" || len(p.Bins) != 1 || p.Bins[0].Cmd != "tl" || len(p.Perms.Net) != 1 || p.Perms.Net[0] != "example.com" {
		t.Errorf("plan: %+v", p)
	}
	if q, err := PrepareTool("github.com/u/lib", ""); q != nil || err != nil {
		t.Errorf("a library is not a tool: %v %v", q, err)
	}
	if ents, _ := os.ReadDir(wd); len(ents) != 0 {
		t.Errorf("the working directory was touched: %v", ents)
	}
	bin := t.TempDir()
	exe := filepath.Join(bin, "tsv")
	os.WriteFile(exe, nil, 0o755)
	if done, err := p.Install(exe); err != nil || len(done) != 1 {
		t.Fatalf("%v %v", done, err)
	}
	if r, _, err := LoadTool("tl"); err != nil || r.Version != "v1.2.0" || r.Perms.Net[0] != "example.com" {
		t.Errorf("%+v %v", r, err)
	}
	if gone, err := RemoveTool("github.com/u/tool"); err != nil || len(gone) != 1 {
		t.Errorf("%v %v", gone, err)
	}
}

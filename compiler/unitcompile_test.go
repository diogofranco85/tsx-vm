package compiler

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// unitPrograms lists the programs of examples/ and bench/ (the ones
// TestEveryCompiledProgramVerifies builds) plus a small generated project.
func unitPrograms(t *testing.T) []string {
	var files []string
	for _, root := range []string{"../examples", "../bench"} {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".tsv") && !strings.HasSuffix(path, ".test.tsv") &&
				!strings.Contains(path, "teste-diogo") && !strings.Contains(path, "/lib/") {
				files = append(files, path)
			}
			return nil
		})
	}
	dir := t.TempDir()
	out, err := exec.Command("go", "run", "../bench/genproject", "-lines", "2000", "-out", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("genproject: %v\n%s", err, out)
	}
	files = append(files, filepath.Join(dir, "main.tsv"))
	// The driver builds programs with DI, events or decorators whole
	// (unitEligible), so the tests of the unit pipeline leave them out.
	kept := files[:0]
	for _, f := range files {
		if mods, err := LoadProgram(f, osRead); err == nil && usesStage55c(mods) {
			continue
		}
		kept = append(kept, f)
	}
	return kept
}

func usesStage55c(mods []*Module) bool {
	for _, m := range mods {
		for _, d := range m.deps {
			switch d.Key {
			case stdModuleKey("di"), stdModuleKey("events"), stdModuleKey("decorators"):
				return true
			}
		}
	}
	return false
}

func TestUnitOwnership(t *testing.T) {
	built := 0
	for _, path := range unitPrograms(t) {
		if _, err := BuildFile(path); err != nil {
			continue // a program that is meant not to compile
		}
		mods, err := LoadProgram(path, osRead)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		p, um, err := compileUnits(mods)
		if err != nil {
			t.Errorf("%s: unit mode: %v", path, err)
			continue
		}
		built++
		// The round program is not verified: top-level await is only legal in
		// the entry function, which the link builds from the inits (phase 4).
		if len(um.Funcs) != len(p.Functions) || len(um.Types) != len(p.Types) || len(um.Globals) != len(p.Globals) {
			t.Fatalf("%s: unit map sizes %d/%d/%d, program %d/%d/%d", path, len(um.Funcs), len(um.Types), len(um.Globals),
				len(p.Functions), len(p.Types), len(p.Globals))
		}
		for kind, refs := range map[string][]vm.UnitRef{"function": um.Funcs, "type": um.Types, "global": um.Globals} {
			for i, r := range refs {
				if r.Key == "" || (r.Copy == (r.Unit != "")) {
					t.Errorf("%s: %s %d has neither one owner nor Copy: %+v", path, kind, i, r)
				}
			}
		}
		for i, r := range um.Funcs {
			if strings.Index(p.Functions[i].Name, "<") > 0 && !r.Copy {
				t.Errorf("%s: instance %s is owned by %s", path, p.Functions[i].Name, r.Unit)
			}
		}
		for i, r := range um.Types {
			if k := p.Types[i]; strings.Index(k.Name, "<") > 0 && k.Kind == vm.TypeClass && !r.Copy {
				t.Errorf("%s: instance %s is owned by %s", path, k.Name, r.Unit)
			}
		}
		inits := map[string]int{}
		for _, m := range mods {
			id := unitOf(m)
			if idx, ok := um.Inits[id]; !ok || p.Functions[idx].Name != InitName {
				t.Errorf("%s: module %s has no init", path, m.Name)
			}
			if id != vm.StdUnit {
				inits[id]++
			}
		}
		for id, n := range inits {
			if n != 1 {
				t.Errorf("%s: unit %s has %d inits", path, id, n)
			}
		}
		n := 0
		for _, r := range um.Funcs {
			if r.Unit != "" && r.Unit != vm.EntryUnit && r.Unit != vm.StdUnit && strings.HasSuffix(r.Key, ":"+InitName) {
				n++
			}
		}
		if user := len(inits); n != user {
			t.Errorf("%s: %d init functions for %d user modules", path, n, user)
		}
	}
	if built < 20 {
		t.Fatalf("only %d programs compiled in unit mode", built)
	}
}

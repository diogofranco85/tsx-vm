package compiler

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// coldUnits compiles the program at path in one unit-mode round and splits it.
func coldUnits(t *testing.T, path string) (mods []*Module, r *unitRound, units map[string]*vm.Library) {
	t.Helper()
	mods, err := LoadProgram(path, osRead)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	r, err = compileRound(mods, programAsync(mods))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	units, err = vm.Split(r.prog, r.um, unitIDs(mods), carryFunc(mods, nil))
	if err != nil {
		t.Fatalf("%s: split: %v", path, err)
	}
	return mods, r, units
}

func unitBytes(t *testing.T, l *vm.Library) []byte {
	t.Helper()
	b, err := l.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestUnitDeclEquivalence is the leak detector: compiling a module with its
// dependencies read from their declarations gives the same unit as compiling
// everything from source. Anything a module learns from the body of another
// one that the declarations do not say shows here.
func TestUnitDeclEquivalence(t *testing.T) {
	for _, path := range unitPrograms(t) {
		if _, err := BuildFile(path); err != nil {
			continue // a program that is meant not to compile
		}
		mods, r, cold := coldUnits(t, path)
		inferred := inferredFields(r.info)
		decls := map[string]*vm.Library{}
		for _, m := range mods {
			if m.Std || m.Lib != nil {
				continue
			}
			d, err := r.decls(m, inferred, nil)
			if err != nil {
				t.Fatalf("%s: declarations of %s: %v", path, m.Name, err)
			}
			decls[m.Key] = d
		}
		checked := 0
		for _, m := range mods {
			if m.Std || m.Lib != nil {
				continue
			}
			key := m.Key
			mods2, err := LoadProgram(path, osRead, BuildOptions{unitDecl: func(k string) (*vm.Library, bool) {
				d, ok := decls[k]
				return d, ok && k != key
			}})
			if err != nil {
				t.Fatalf("%s: %s: load: %v", path, m.Name, err)
			}
			var self *Module
			for _, m2 := range mods2 {
				if m2.Key == key {
					self = m2
				}
			}
			r2, err := compileRound(roundOf(mods2, map[*Module]bool{self: true}), programAsync(mods))
			if err != nil {
				t.Fatalf("%s: %s: round: %v", path, m.Name, err)
			}
			got, err := vm.Split(r2.prog, r2.um, []string{unitOf(self)}, carryFunc(mods2, func(id string) *vm.Library { return cold[id] }))
			if err != nil {
				t.Fatalf("%s: %s: split: %v", path, m.Name, err)
			}
			if !bytes.Equal(unitBytes(t, got[unitOf(self)]), unitBytes(t, cold[unitOf(self)])) {
				t.Errorf("%s: unit of %s differs from the cold one\n%s", path, m.Name, firstDiff(got[unitOf(self)].Disassemble(), cold[unitOf(self)].Disassemble()))
				return
			}
			checked++
		}
		t.Logf("%s: %d units equal", path, checked)
	}
}

// firstDiff shows where two listings part, with a little of what precedes.
func firstDiff(warm, cold string) string {
	a, b := strings.Split(warm, "\n"), strings.Split(cold, "\n")
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	lo := max(i-3, 0)
	var sb strings.Builder
	for k := lo; k < i+6; k++ {
		w, c := "<end>", "<end>"
		if k < len(a) {
			w = a[k]
		}
		if k < len(b) {
			c = b[k]
		}
		fmt.Fprintf(&sb, "%4d warm: %s\n     cold: %s\n", k, w, c)
	}
	return sb.String()
}

// TestUnitDeclLink: every unit compiled against the declarations of the others,
// and the standard unit compiled alone, link into the program the cold units
// link into.
func TestUnitDeclLink(t *testing.T) {
	for _, path := range unitPrograms(t) {
		if !strings.Contains(path, "main.tsv") {
			continue
		}
		if _, err := BuildFile(path); err != nil {
			continue
		}
		mods, r, cold := coldUnits(t, path)
		inferred := inferredFields(r.info)
		decls := map[string]*vm.Library{}
		for _, m := range mods {
			if !m.Std {
				d, err := r.decls(m, inferred, nil)
				if err != nil {
					t.Fatalf("%s: %v", path, err)
				}
				decls[m.Key] = d
			}
		}
		keys, errs, async := stdPart(mods)
		std, err := compileStdUnit(keys, errs, async)
		if err != nil {
			t.Fatalf("%s: std unit: %v", path, err)
		}
		ids := unitIDs(mods)
		order := make([]*vm.Library, len(ids))
		order[0] = std
		built := map[string]*vm.Library{}
		for i, id := range ids[1:] {
			var self *Module
			mods2, err := LoadProgram(path, osRead, BuildOptions{unitDecl: func(k string) (*vm.Library, bool) {
				d, ok := decls[k]
				return d, ok && k != id
			}})
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range mods2 {
				if m.Key == id {
					self = m
				}
			}
			r2, err := compileRound(roundOf(mods2, map[*Module]bool{self: true}), async)
			if err != nil {
				t.Fatalf("%s: %s: %v", path, id, err)
			}
			got, err := vm.Split(r2.prog, r2.um, []string{id}, carryFunc(mods2, func(k string) *vm.Library { return built[k] }))
			if err != nil {
				t.Fatal(err)
			}
			order[i+1], built[id] = got[id], got[id]
		}
		warm, err := vm.LinkUnits(order)
		if err != nil {
			t.Fatalf("%s: link: %v", path, err)
		}
		coldOrder := make([]*vm.Library, len(ids))
		for i, id := range ids {
			coldOrder[i] = cold[id]
		}
		coldOrder[0] = std
		want, err := vm.LinkUnits(coldOrder)
		if err != nil {
			t.Fatal(err)
		}
		a, _ := warm.Marshal()
		b, _ := want.Marshal()
		if !bytes.Equal(a, b) {
			t.Errorf("%s: the program linked from declarations differs from the cold one (%d vs %d bytes)\n%s", path, len(a), len(b), firstDiff(warm.Disassemble(), want.Disassemble()))
		}
	}
}

// TestUnitDeclPositions: a generic instance compiled from a unit's IR keeps
// the file and the line of the source it was written in.
func TestUnitDeclPositions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("lib.tsv", "// one\n// two\n\nexport function boom<T>(x: T): T {\n  throw new Error(\"boom\");\n}\n")
	write("main.tsv", "import { boom } from \"./lib\";\nboom<number>(1);\n")
	path := filepath.Join(dir, "main.tsv")
	mods, r, _ := coldUnits(t, path)
	lib, err := r.decls(mods[len(mods)-2], inferredFields(r.info), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(lib.IRItems) != 1 || lib.IRItems[0].Line != 4 || lib.IRItems[0].Col != 8 {
		t.Fatalf("IR items %+v", lib.IRItems)
	}
	mainKey := mods[len(mods)-1].Key
	mods2, err := LoadProgram(path, osRead, BuildOptions{unitDecl: func(k string) (*vm.Library, bool) { return lib, k != mainKey }})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := compileRound(mods2, true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := vm.Split(r2.prog, r2.um, []string{mainKey}, carryFunc(mods2, func(string) *vm.Library { return nil }))
	if err != nil {
		t.Fatal(err)
	}
	dis := got[mainKey].Disassemble()
	i := strings.Index(dis, "function boom<number>")
	if i < 0 || !strings.Contains(dis[i:], "file=lib.tsv") || !strings.Contains(dis[i:i+400], "line 5:") {
		t.Fatalf("the instance does not point at lib.tsv line 5:\n%s", dis)
	}
}

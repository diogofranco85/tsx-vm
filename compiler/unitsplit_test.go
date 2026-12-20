package compiler

import (
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func TestSplitExamples(t *testing.T) {
	n := 0
	for _, path := range unitPrograms(t) {
		if _, err := BuildFile(path); err != nil {
			continue
		}
		mods, err := LoadProgram(path, osRead)
		if err != nil {
			t.Fatal(err)
		}
		p, um, err := compileUnits(mods)
		if err != nil {
			continue // imports a .tsvl
		}
		ids := []string{vm.StdUnit}
		pos := map[string]int{vm.StdUnit: 0}
		for _, m := range mods {
			if id := unitOf(m); id != vm.StdUnit && pos[id] == 0 {
				pos[id] = len(ids)
				ids = append(ids, id)
			}
		}
		units, err := vm.Split(p, um, ids, carryFunc(mods, nil))
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		again, err := vm.Split(p, um, ids, carryFunc(mods, nil))
		if err != nil {
			t.Fatal(err)
		}
		owned := 0
		for _, id := range ids {
			lib := units[id]
			b, err := lib.Marshal()
			if err != nil {
				t.Errorf("%s: unit %s does not marshal: %v", path, id, err)
				continue
			}
			if b2, _ := again[id].Marshal(); string(b) != string(b2) {
				t.Errorf("%s: unit %s differs between two splits", path, id)
			}
			back, err := vm.UnmarshalLibrary(b)
			if err != nil {
				t.Errorf("%s: unit %s does not unmarshal: %v", path, id, err)
				continue
			}
			for _, f := range back.Foreign {
				if q, ok := pos[f.Unit]; !ok || q >= pos[id] {
					t.Errorf("%s: unit %s refers to %s %s, which does not precede it", path, id, f.Unit, f.Key)
				}
			}
			owned += len(lib.Funcs)
		}
		want := 0
		isInit := map[uint32]bool{}
		for _, i := range um.AllInits {
			isInit[i] = true
		}
		for i, r := range um.Funcs {
			if !r.Copy && r.Unit != vm.EntryUnit && !isInit[uint32(i)] {
				want++
			}
		}
		if owned != want {
			t.Errorf("%s: the units own %d functions, the program has %d without a copy", path, owned, want)
		}
		n++
	}
	if n < 20 {
		t.Fatalf("only %d programs split", n)
	}
}

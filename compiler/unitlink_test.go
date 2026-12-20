package compiler

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func TestUnitLinkVerifies(t *testing.T) {
	ok := 0
	for _, path := range unitPrograms(t) {
		if _, err := BuildFile(path); err != nil {
			continue
		}
		p, err := BuildFileUnits(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		if err := vm.Verify(p); err != nil {
			t.Errorf("%s: verify: %v", path, err)
			continue
		}
		ok++
	}
	t.Logf("%d programs", ok)
}

func TestLinkUnitsMissingUnitIsStale(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.tsv", "export class A { n = 1 }\nexport function f(): number { return new A().n }\n")
	write("main.tsv", "import { f } from \"./a\";\nconsole.log(f());\n")
	mods, err := LoadProgram(filepath.Join(dir, "main.tsv"), osRead)
	if err != nil {
		t.Fatal(err)
	}
	p, um, err := compileUnits(mods)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{vm.StdUnit}
	for _, m := range mods {
		if id := unitOf(m); id != vm.StdUnit {
			ids = append(ids, id)
		}
	}
	units, err := vm.Split(p, um, ids, carryFunc(mods, nil))
	if err != nil {
		t.Fatal(err)
	}
	order := []*vm.Library{units[ids[0]], units[ids[len(ids)-1]]} // without a.tsv
	if _, err := vm.LinkUnits(order); !errors.Is(err, vm.ErrStale) {
		t.Fatalf("want ErrStale, got %v", err)
	}
}

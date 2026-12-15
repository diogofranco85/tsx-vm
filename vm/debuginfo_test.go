package vm_test

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

const infoSrc = `function f(a: number): number {
  const b = a + 1
  {
    const c = b * 2
    console.log(c)
  }
  return b
}
const g = (n: number) => n + f(1)
console.log(g(2))
`

func fn(t *testing.T, p *vm.Program, name string) *vm.Function {
	t.Helper()
	for _, f := range p.Functions {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("no function %q", name)
	return nil
}

func TestDebugSectionsRoundTrip(t *testing.T) {
	p, err := compiler.Build(infoSrc, "t.tsv")
	if err != nil {
		t.Fatal(err)
	}
	f := fn(t, p, "f")
	byName := map[string]vm.LocalVar{}
	for _, lv := range f.Locals {
		byName[lv.Name] = lv
	}
	if a, b, c := byName["a"], byName["b"], byName["c"]; a.Type != "number" || a.Start != 0 || b.Type != "number" || c.Slot != 2 {
		t.Fatalf("locals = %+v", f.Locals)
	} else if !(c.Start > b.Start && c.End < b.End) {
		t.Errorf("c's block range [%d,%d) is not inside b's [%d,%d)", c.Start, c.End, b.Start, b.End)
	}
	if f.Lines[1].Col == 0 {
		t.Errorf("no column in %+v", f.Lines)
	}
	if ups := fn(t, p, "<module>").Upvalues; len(ups) != 0 {
		t.Errorf("module upvalues = %v", ups)
	}

	image, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	q, err := vm.Unmarshal(image)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fn(t, q, "f").Locals, f.Locals) || !reflect.DeepEqual(fn(t, q, "f").Lines, f.Lines) {
		t.Error("debug sections changed in a round trip")
	}
	if !strings.Contains(q.Disassemble(), "local c: number  slot=2") || !strings.Contains(q.Disassemble(), "line 2:3") {
		t.Errorf("the disassembly shows neither locals nor columns:\n%s", q.Disassemble())
	}
}

func TestReleaseStripsDebugSectionsAndRunsIdentically(t *testing.T) {
	p, err := compiler.Build(infoSrc, "t.tsv")
	if err != nil {
		t.Fatal(err)
	}
	dbg, _ := p.Marshal()
	rel := p.Release()
	relImage, err := rel.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if len(relImage) >= len(dbg) {
		t.Errorf("release image is %d bytes, debug %d", len(relImage), len(dbg))
	}
	q, err := vm.Unmarshal(relImage)
	if err != nil {
		t.Fatal(err)
	}
	if q.Flags&vm.FlagDebugInfo != 0 {
		t.Error("release image still says it has debug info")
	}
	for _, f := range q.Functions {
		if len(f.Locals) != 0 {
			t.Errorf("%s keeps %d locals", f.Name, len(f.Locals))
		}
		for _, l := range f.Lines {
			if l.Col != 0 {
				t.Errorf("%s keeps a column", f.Name)
			}
		}
		for _, u := range f.Upvalues {
			if u.Name != "" || u.Type != "" {
				t.Errorf("%s keeps an upvalue name", f.Name)
			}
		}
	}
	if len(p.Functions[0].Locals) == 0 && len(fn(t, p, "f").Locals) == 0 {
		t.Error("Release must not change the program it was called on")
	}
	var a, b bytes.Buffer
	if err := vm.Run(p, &a, &a); err != nil {
		t.Fatal(err)
	}
	if err := vm.Run(q, &b, &b); err != nil {
		t.Fatal(err)
	}
	if a.String() != b.String() || a.Len() == 0 {
		t.Errorf("debug %q, release %q", a.String(), b.String())
	}
}

func TestReleaseKeepsTracesIdentical(t *testing.T) {
	src := "function boom(): void {\n  throw new Error(\"x\")\n}\nboom()\n"
	p, err := compiler.Build(src, "t.tsv")
	if err != nil {
		t.Fatal(err)
	}
	var a, b bytes.Buffer
	ea := vm.Run(p, &a, &a)
	eb := vm.Run(p.Release(), &b, &b)
	if ea == nil || eb == nil || ea.Error() != eb.Error() || !strings.Contains(ea.Error(), "at boom (t.tsv:2)") {
		t.Errorf("debug error %v\nrelease error %v", ea, eb)
	}
}

func TestLoaderRefusesBadDebugSections(t *testing.T) {
	p, err := compiler.Build(infoSrc, "t.tsv")
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(f *vm.Function){
		"slot out of range": func(f *vm.Function) { f.Locals[0].Slot = 99 },
		"range past code":   func(f *vm.Function) { f.Locals[0].End = uint32(len(f.Code)) + 1 },
		"unsorted":          func(f *vm.Function) { f.Locals[0].Start = 99 },
	} {
		q, _ := vm.Unmarshal(mustMarshal(t, p))
		mutate(fn(t, q, "f"))
		if _, err := vm.Unmarshal(mustMarshal(t, q)); err == nil {
			t.Errorf("%s: the loader accepted it", name)
		}
	}
	// BREAK is the debugger's, never an image's.
	q, _ := vm.Unmarshal(mustMarshal(t, p))
	f := fn(t, q, "f")
	f.Code[0] = byte(vm.OpBreak)
	if _, err := vm.Unmarshal(mustMarshal(t, q)); err == nil || !strings.Contains(err.Error(), "BREAK") {
		t.Errorf("an image with BREAK loaded: %v", err)
	}
	// A v8 image is refused.
	image := mustMarshal(t, p)
	image[4] = 8
	if _, err := vm.Unmarshal(image); err == nil || !strings.Contains(err.Error(), "version 8") {
		t.Errorf("v8 image: %v", err)
	}
}

func mustMarshal(t *testing.T, p *vm.Program) []byte {
	t.Helper()
	b, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

package compiler

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// runProject builds dir/main.tsv and returns what it prints.
func runProject(t *testing.T, dir string) string {
	t.Helper()
	p, err := BuildFile(filepath.Join(dir, "main.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	if err := vm.Verify(p); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := vm.RunWith(p, &out, &out, vm.Options{Clock: vm.NewVirtualClock()}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	return strings.TrimSpace(out.String())
}

// A call compiled before an overriding subclass is seen must still dispatch
// (spec/decisions.md "Dispatch fix (2026-12-17)").
func TestOverrideSeenLaterStillDispatches(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"same file", map[string]string{"main.tsv": `
class A { name(): string { return "A" } }
function show(a: A): string { return a.name() }
class B extends A { override name(): string { return "B" } }
console.log(show(new A()), show(new B()))`}, "A B"},
		{"accessor", map[string]string{"main.tsv": `
class A { get name(): string { return "A" } }
function show(a: A): string { return a.name }
class B extends A { override get name(): string { return "B" } }
console.log(show(new A()), show(new B()))`}, "A B"},
		{"across modules", map[string]string{
			"base.tsv": `export class A { name(): string { return "A" } }
export function show(a: A): string { return a.name() }`,
			"main.tsv": `import { A, show } from "./base.tsv"
class B extends A { override name(): string { return "B" } }
console.log(show(new A()), show(new B()))`}, "A B"},
		{"generic instance", map[string]string{"main.tsv": `
class Box<T> { constructor(public v: T) {} tag(): string { return "box" } }
function show(b: Box<number>): string { return b.tag() }
class Sub<T> extends Box<T> { override tag(): string { return "sub" } }
console.log(show(new Box<number>(1)), show(new Sub<number>(2)))`}, "box sub"},
		{"generic self call", map[string]string{"main.tsv": `
class Box<T> { constructor(public v: T) {} tag(): string { return "box" } describe(): string { return this.tag() } }
const b = new Box<number>(1)
function make(): Box<number> { return new Sub<number>(2) }
class Sub<T> extends Box<T> { override tag(): string { return "sub" } }
console.log(b.describe(), make().describe())`}, "box sub"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := runProject(t, writeFiles(t, tc.files)); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// A compiled library cannot see the consumer's subclasses, so its calls of
// overridable methods stay virtual.
func TestLibraryCallsDispatchToConsumerSubclass(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": `
export class A {
  name(): string { return "A" }
  final fixed(): string { return "F" }
}
export function show(a: A): string { return a.name() + a.fixed() }
`})
	buildLib(t, dir, "lib.tsv")
	main := `import { A, show } from "./lib.tsvl"
class B extends A { override name(): string { return "B" } }
console.log(show(new A()), show(new B()))`
	if err := os.WriteFile(filepath.Join(dir, "main.tsv"), []byte(main), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := runProject(t, dir); got != "AF BF" {
		t.Errorf("got %q, want %q", got, "AF BF")
	}
}

// The consumer sees only the library's declarations, not its private
// subclasses, so its calls of the library's methods stay virtual too.
func TestConsumerCallsDispatchToLibraryPrivateSubclass(t *testing.T) {
	dir := writeFiles(t, map[string]string{"lib.tsv": `
export class A { name(): string { return "A" } }
class Hidden extends A { override name(): string { return "H" } }
export function make(): A { return new Hidden() }
`})
	buildLib(t, dir, "lib.tsv")
	main := `import { A, make } from "./lib.tsvl"
const a: A = make()
console.log(new A().name(), a.name())`
	if err := os.WriteFile(filepath.Join(dir, "main.tsv"), []byte(main), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := runProject(t, dir); got != "A H" {
		t.Errorf("got %q, want %q", got, "A H")
	}
}

// Without overrides, calls stay direct.
func TestUnoverriddenCallStaysDirect(t *testing.T) {
	p := buildOK(t, `
class A { name(): string { return "A" } }
class B extends A { other(): number { return 1 } }
function show(a: A): string { return a.name() }
console.log(show(new B()))`)
	if c := code(t, p, "show"); strings.Contains(c, "INVOKE_VIRTUAL") {
		t.Errorf("show dispatches virtually:\n%s", c)
	}
}

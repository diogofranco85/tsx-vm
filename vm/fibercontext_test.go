package vm_test

import (
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// The fiber context belongs to the fiber that set it and to the fibers and
// timers it creates; a sibling never sees it (stage 19).
func TestFiberContextIsInheritedByChildrenAndNotByStrangers(t *testing.T) {
	out, err := runHost(t, `import { container, scoped } from "tsv:di"
let n = 0
@scoped("a") class A { id: number = ++n }
@scoped("b") class B { id: number = ++n }
async function main(): Promise<void> {
  const pa = container.scope("a", async (): Promise<void> => {
    const mine = container.resolve(A)
    const child = (async (): Promise<boolean> => { await Promise.resolve(1); return container.resolve(A) === mine })()
    await Promise.resolve(1)
    console.log("child sees the scope", await child)
  })
  const pb = container.scope("b", async (): Promise<void> => {
    await Promise.resolve(1)
    try { container.resolve(A) } catch (e) { console.log("stranger", e.toString().slice(0, 31)) }
    console.log("b ok", container.resolve(B).id)
  })
  await Promise.all([pa, pb])
}
main()
`, &vm.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "stranger DiError: A: no active scope \"a\"\nb ok 2\nchild sees the scope true\n"; out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

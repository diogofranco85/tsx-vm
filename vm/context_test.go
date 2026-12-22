package vm_test

import (
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func TestNamedFiberContextIsInheritedAndIsolated(t *testing.T) {
	out, err := runHost(t, `import { ContextKey } from "tsv:context"
import { container, scoped } from "tsv:di"
const request = new ContextKey<string>("request")
@scoped("req") class PerRequest { value: number = 7 }
async function main(): Promise<void> {
  await container.scope("req", async (): Promise<void> => {
    await request.runAsync("a", async (): Promise<void> => {
      await Promise.resolve(1)
      console.log(request.get(), container.resolve(PerRequest).value)
      const child = (async (): Promise<void> => { await Promise.resolve(1); console.log("child", request.get()) })()
      await child
    })
    console.log("restored", request.get() === null)
  })
}
main()
`, &vm.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "a 7\nchild a\nrestored true\n"; out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

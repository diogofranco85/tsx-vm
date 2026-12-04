package vm_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// runSignals runs src on a virtual clock with no OS handlers installed; start
// is called with the machine so a test injects signals deterministically.
func runSignals(t *testing.T, src string, start func(*vm.Machine), watch func(string, bool)) (string, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "t.tsv")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := compiler.BuildFile(file)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var out strings.Builder
	h := &vm.Host{Watch: watch}
	if watch == nil {
		h.Watch = func(string, bool) {}
	}
	err = vm.RunWith(p, &out, &out, vm.Options{Clock: vm.NewVirtualClock(), Host: h, Start: start})
	return out.String(), err
}

func TestSignalHandlersRunInFibersInOrder(t *testing.T) {
	got, err := runSignals(t, `
let count = 0
const first = (): void => { count++; console.log("first", count) }
const second = async (): Promise<void> => { await Promise.resolve(1); console.log("second after await") }
process.on("SIGTERM", first)
process.on("SIGTERM", () => { console.log("anonymous") })
process.on("SIGINT", first)
process.off("SIGINT", first)
setTimeout(() => { console.log("timer still ran") }, 5)
console.log("registered")
`, func(m *vm.Machine) { m.Signal("SIGTERM"); m.Signal("SIGTERM") }, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The signals are applied between turns: the main program runs first, then
	// each delivery runs every handler in registration order, before the timer.
	want := "registered\nfirst 1\nanonymous\nfirst 2\nanonymous\ntimer still ran\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestSignalCanResolveAWaitingProgram(t *testing.T) {
	got, err := runSignals(t, `
async function main(): Promise<void> {
  const stop = new Promise<void>((resolve, reject) => { process.on("SIGTERM", () => { console.log("shutting down"); resolve() }) })
  console.log("waiting")
  await stop
  console.log("done")
}
main()
`, func(m *vm.Machine) { m.Signal("SIGTERM") }, nil)
	if err != nil || got != "waiting\nshutting down\ndone\n" {
		t.Errorf("err %v got %q", err, got)
	}
}

func TestSignalSubscriptionFollowsHandlers(t *testing.T) {
	var events []string
	_, err := runSignals(t, `
const a = (): void => { }
const b = (): void => { }
process.on("SIGTERM", a)
process.on("SIGTERM", b)
process.off("SIGTERM", a)
process.off("SIGTERM", b)
process.on("SIGHUP", a)
process.off("SIGINT", a)
`, nil, func(name string, on bool) {
		if on {
			events = append(events, "on "+name)
		} else {
			events = append(events, "off "+name)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "on SIGTERM,off SIGTERM,on SIGHUP"
	if strings.Join(events, ",") != want {
		t.Errorf("subscriptions %v, want %s", events, want)
	}
}

// An unknown signal is now a compile error: process.on is typed by ProcessEvents.
func TestSignalErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "t.tsv")
	if err := os.WriteFile(file, []byte(`process.on("SIGUSR9", () => { })`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := compiler.BuildFile(file)
	if err == nil || !strings.Contains(err.Error(), `t.tsv:1:11: type "SIGUSR9" does not satisfy the constraint`) {
		t.Errorf("err %v", err)
	}
}

func TestSignalAfterOffIsDropped(t *testing.T) {
	got, err := runSignals(t, `
const h = (): void => { console.log("never") }
process.on("SIGTERM", h)
process.off("SIGTERM", h)
console.log("end")
`, func(m *vm.Machine) { m.Signal("SIGTERM") }, nil)
	if err != nil || got != "end\n" {
		t.Errorf("err %v got %q", err, got)
	}
}

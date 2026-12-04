package vm_test

import (
	"errors"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func TestExitEventNormalEnd(t *testing.T) {
	got, err := runSignals(t, `
process.on("exit", (code) => { console.log("exit", code); setTimeout(() => { console.log("never") }, 0); Promise.resolve(1).then(() => { console.log("never too") }) })
console.log("main")
`, nil, nil)
	if err != nil || got != "main\nexit 0\n" {
		t.Errorf("err %v got %q", err, got)
	}
}

func TestBeforeExitFiresAgainWhenLoopEmpties(t *testing.T) {
	got, err := runSignals(t, `
let n = 0
process.on("beforeExit", (code) => { console.log("beforeExit", code, n); if (n < 2) { n++; setTimeout(() => { console.log("work", n) }, 1) } })
process.on("exit", (code) => { console.log("exit", code) })
`, nil, nil)
	want := "beforeExit 0 0\nwork 1\nbeforeExit 0 1\nwork 2\nbeforeExit 0 2\nexit 0\n"
	if err != nil || got != want {
		t.Errorf("err %v got %q", err, got)
	}
}

func TestProcessExitSkipsBeforeExitAndRunsExit(t *testing.T) {
	got, err := runSignals(t, `
process.on("beforeExit", (c) => { console.log("never") })
process.on("exit", (code) => { console.log("exit", code) })
process.exit(3)
`, nil, nil)
	var exit *vm.ExitError
	if !errors.As(err, &exit) || exit.Code != 3 || got != "exit 3\n" {
		t.Errorf("err %v got %q", err, got)
	}
}

func TestExitInsideExitHandlerDoesNotLoop(t *testing.T) {
	got, err := runSignals(t, `
process.on("exit", (code) => { console.log("first", code); process.exit(9) })
process.on("exit", (c) => { console.log("never") })
process.exit(2)
`, nil, nil)
	var exit *vm.ExitError
	if !errors.As(err, &exit) || exit.Code != 9 || got != "first 2\n" {
		t.Errorf("err %v got %q", err, got)
	}
}

func TestExitAfterUncaughtErrorSeesCodeOne(t *testing.T) {
	got, err := runSignals(t, `
process.on("beforeExit", (c) => { console.log("never") })
process.on("exit", (code) => { console.log("exit", code) })
setTimeout(() => { throw new Error("boom") }, 1)
`, nil, nil)
	if err == nil || got != "exit 1\n" {
		t.Errorf("err %v got %q", err, got)
	}
}

func TestExitEventsComeAfterSignals(t *testing.T) {
	got, err := runSignals(t, `
process.on("SIGTERM", () => { console.log("signal") })
process.on("beforeExit", (c) => { console.log("beforeExit") })
process.on("exit", (code) => { console.log("exit", code) })
console.log("main")
`, func(m *vm.Machine) { m.Signal("SIGTERM") }, nil)
	if err != nil || got != "main\nsignal\nbeforeExit\nexit 0\n" {
		t.Errorf("err %v got %q", err, got)
	}
}

func TestOffExitHandler(t *testing.T) {
	got, err := runSignals(t, `
const h = (code: number): void => { console.log("never") }
process.on("exit", h)
process.off("exit", h)
process.on("exit", (code) => { console.log("kept") })
`, nil, nil)
	if err != nil || got != "kept\n" {
		t.Errorf("err %v got %q", err, got)
	}
}

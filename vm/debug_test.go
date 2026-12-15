package vm_test

import (
	"io"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// The debugger patches BREAK into its own copy: the loaded program, which
// other runs share, never contains one, and runs on it still work afterwards.
func TestDebuggerNeverPatchesTheSharedProgram(t *testing.T) {
	p, err := compiler.Build("function f(a: number): number {\n  return a + 1\n}\nconsole.log(f(1))\n", "t.tsv")
	if err != nil {
		t.Fatal(err)
	}
	before, _ := p.Marshal()
	var out strings.Builder
	d, err := vm.NewDebugger(p, ".", &out, io.Discard, vm.Options{Clock: vm.NewVirtualClock()}, false)
	if err != nil {
		t.Fatal(err)
	}
	d.SetBreakpoints("t.tsv", []vm.BreakAt{{Line: 2}})
	d.Start()
	stop := <-d.Events()
	if stop.Stop == nil || stop.Stop.Reason != "breakpoint" {
		t.Fatalf("event = %+v", stop)
	}
	if after, _ := p.Marshal(); string(after) != string(before) {
		t.Error("the shared program changed while the debugger had a BREAK in its copy")
	}
	var plain strings.Builder
	if err := vm.Run(p, &plain, io.Discard); err != nil || plain.String() != "2\n" {
		t.Errorf("a normal run of the same program: %q, %v", plain.String(), err)
	}
	if err := d.Resume(vm.Continue, stop.Stop.Thread); err != nil {
		t.Fatal(err)
	}
	if exit := <-d.Events(); exit.Exit == nil || exit.Exit.Code != 0 || out.String() != "2\n" {
		t.Errorf("exit = %+v, output %q", exit.Exit, out.String())
	}
}

func TestTerminateEndsAParkedProgram(t *testing.T) {
	p, err := compiler.Build("console.log(1)\nconsole.log(2)\n", "t.tsv")
	if err != nil {
		t.Fatal(err)
	}
	d, err := vm.NewDebugger(p, ".", io.Discard, io.Discard, vm.Options{}, true)
	if err != nil {
		t.Fatal(err)
	}
	d.Start()
	if ev := <-d.Events(); ev.Stop == nil || ev.Stop.Reason != "entry" {
		t.Fatalf("event = %+v", ev)
	}
	d.Terminate()
	if ev := <-d.Events(); ev.Exit == nil || ev.Exit.Code != 0 {
		t.Errorf("exit = %+v", ev)
	}
}

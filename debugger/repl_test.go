package debugger

import (
	"strings"
	"testing"
)

func TestREPLSession(t *testing.T) {
	path := program(t, mainSrc)
	script := strings.Join([]string{
		"break prog.tsv:10", "run", "bt", "locals", "print a + b", "next", "print s * 2",
		"out", "threads", "thread 1", "thread 9", "step", "step", "locals", "print this.x * 3",
		"frobnicate", "continue", "quit",
	}, "\n")
	var out strings.Builder
	if err := RunREPL(Config{Path: path, VirtualClock: true}, strings.NewReader(script), &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"breakpoint 1 at prog.tsv:10",
		"stopped at breakpoint [1]",
		"* #0 add  prog.tsv:10:3",
		"  #1 <module>  prog.tsv:22:1",
		"a: number = 1",
		"\n3\n", // print a + b
		"stopped (step)",
		"\n6\n", // print s * 2
		"* thread 1  <module>",
		"thread: give the number of a thread",
		"this: P = P {x: 4}",
		"\n12\n",
		`unknown command "frobnicate"`,
		"22\n",
		"program exited with code 0",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
}

func TestREPLReportsErrorsWithoutDying(t *testing.T) {
	path := program(t, "const x = 1\nconsole.log(x)\n")
	script := "locals\nbreak prog.tsv:99\nbreak nope.tsv:1\nbreak junk\nbreak prog.tsv:2\nrun\nprint y\nprint x = 2\nprint x\nquit"
	var out strings.Builder
	if err := RunREPL(Config{Path: path, VirtualClock: true}, strings.NewReader(script), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"the program is not stopped",
		"no code at or after prog.tsv:99",
		"nope.tsv is not part of the program",
		"usage is `break file:line`",
		"<expr>:1:1: undefined variable \"y\"",
		"<expr>:1:3: evaluation is read-only",
		"\n1\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

// A getter shows up in neither the locals nor the object: inspecting never
// runs user code. An explicit expression may call it.
func TestREPLAccessors(t *testing.T) {
	path := program(t, `class Sq {
  constructor(private s: number) {}
  get area(): number { return this.s * this.s }
  set side(v: number) { this.s = v }
}
function f(q: Sq): number {
  const r = q.area
  return r
}
const q = new Sq(3)
console.log(f(q))
`)
	var out strings.Builder
	script := "break prog.tsv:7\nrun\nlocals\nprint q.area\nprint q.area + 1\ncontinue\nquit"
	if err := RunREPL(Config{Path: path, VirtualClock: true}, strings.NewReader(script), &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"q: Sq = Sq {s: 3}", "\n9\n", "\n10\n", "program exited with code 0"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "area:") {
		t.Errorf("the getter was listed as a field:\n%s", got)
	}
}

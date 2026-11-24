package compiler

import (
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// fnWhere finds the one function whose name satisfies match.
func fnWhere(t *testing.T, p *vm.Program, match func(string) bool) *vm.Function {
	t.Helper()
	for _, f := range p.Functions {
		if match(f.Name) {
			return f
		}
	}
	t.Fatal("no matching function")
	return nil
}

func TestCaptureByValueAndByCell(t *testing.T) {
	p := buildOK(t, `function f(): void {
		const k = 1
		let n = 0
		const g = () => { n += k; return n }
		console.log(g())
	}`)
	outer := strings.Join(mnemonics(fnNamed(t, p, "f")), " ")
	// n is captured and assigned, so it lives in a cell from the start; k is
	// copied by value.
	if !strings.HasPrefix(outer, "NEW_CELL PUSH_CONST STORE_LOCAL PUSH_CONST LOAD_LOCAL STORE_CELL MAKE_CLOSURE") {
		t.Errorf("outer code = %s", outer)
	}
	g := fnNamed(t, p, "g")
	// Upvalues are numbered in order of first use: n, then k.
	if len(g.Upvalues) != 2 || !g.Upvalues[0].Cell || g.Upvalues[1].Cell {
		t.Errorf("upvalues = %+v, want n by cell then k by value", g.Upvalues)
	}
	inner := strings.Join(mnemonics(g), " ")
	if want := "LOAD_UPVALUE LOAD_CELL LOAD_UPVALUE ADD_NUM LOAD_UPVALUE STORE_CELL LOAD_UPVALUE LOAD_CELL RET_VAL"; !strings.HasPrefix(inner, want) {
		t.Errorf("closure code = %s\n want prefix %s", inner, want)
	}
	if strings.Contains(p.Disassemble(), "captures local 1 (cell)") == false {
		t.Errorf("disassembly does not show the cell capture:\n%s", p.Disassemble())
	}
}

func TestDirectCallsStayCall(t *testing.T) {
	code := moduleCode(t, `function sq(x: number): number { return x * x }
		const f = sq
		console.log(sq(2), f(2))`)
	if !strings.Contains(code, "MAKE_CLOSURE STORE_GLOBAL") || !strings.Contains(code, "CALL LOAD_GLOBAL") ||
		!strings.Contains(code, "CALL_CLOSURE") {
		t.Errorf("module code = %s", code)
	}
}

func TestLoopVariableGetsAFreshCellPerIteration(t *testing.T) {
	code := moduleCode(t, `const fs: (() => number)[] = []
		for (let i = 0; i < 3; i++) { fs.push(() => i) }`)
	// The cell is created once before the loop, then renewed with the
	// current value before the post expression runs.
	if strings.Count(code, "NEW_CELL") != 2 || !strings.Contains(code, "LOAD_LOCAL LOAD_CELL NEW_CELL LOAD_LOCAL STORE_CELL") {
		t.Errorf("module code = %s", code)
	}
}

func TestOptionalChainShortCircuits(t *testing.T) {
	code := codeOf(t, `const s: string | null = null; console.log(s?.toUpperCase().length)`)
	// One null test on s; both calls sit between it and the jump target.
	want := "LOAD_LOCAL DUP JUMP_IF_NULL CALL_NATIVE CALL_NATIVE CALL_NATIVE"
	if !strings.Contains(code, want) {
		t.Errorf("code = %s\n want %s", code, want)
	}
	if n := strings.Count(code, "JUMP_IF_NULL"); n != 1 {
		t.Errorf("%d null tests, want 1", n)
	}
	// A void chain pops the null it left on the stack.
	code = codeOf(t, `const s: string | null = null; s?.trim(); const f: (() => void) | null = null; f?.()`)
	if !strings.Contains(code, "DUP JUMP_IF_NULL CALL_CLOSURE JUMP POP") {
		t.Errorf("void chain code = %s", code)
	}
}

func TestCallbackMethodsUseOneHelperPerShape(t *testing.T) {
	p := buildOK(t, `const xs = [1, 2]
		console.log(xs.map(x => x + 1), xs.map(x => x * 2), xs.map(x => String(x)), xs.map((x, i) => i))`)
	var helpers []string
	for _, f := range p.Functions {
		if strings.HasPrefix(f.Name, "<Array.") {
			helpers = append(helpers, f.Name)
		}
	}
	want := "<Array.map:(number) => number> <Array.map:(number) => string> <Array.map:(number, number) => number>"
	if got := strings.Join(helpers, " "); got != want {
		t.Errorf("helpers = %s\n want %s", got, want)
	}
	h := fnWhere(t, p, func(n string) bool { return n == "<Array.map:(number) => number>" })
	if code := strings.Join(mnemonics(h), " "); !strings.Contains(code, "CALL_CLOSURE") {
		t.Errorf("helper does not call its callback: %s", code)
	}
	if len(h.Lines) != 0 {
		t.Errorf("helper has a line table: %+v", h.Lines)
	}
}

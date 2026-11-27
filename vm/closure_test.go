package vm

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// counterProgram is makeCounter from JavaScript, by hand:
//
//	function make() { let n = 0; return () => ++n }
//	const a = make(); a(); console.log(a(), make()())
func counterProgram(t *testing.T) *Program {
	t.Helper()
	module := &Function{Name: "<module>", LocalCount: 1, MaxStack: 4, Code: asm(
		OpCall, u32b(1), byte(0), OpStoreLocal, u16b(0),
		OpLoadLocal, u16b(0), OpCallClosure, byte(0), OpPop,
		OpLoadLocal, u16b(0), OpCallClosure, byte(0),
		OpCall, u32b(1), byte(0), OpCallClosure, byte(0),
		callLog(2), OpRet)}
	make := &Function{Name: "make", LocalCount: 1, MaxStack: 2, LocalNames: []string{"n"}, Code: asm(
		OpNewCell, u16b(0),
		OpPushConst, u32b(0), OpLoadLocal, u16b(0), OpStoreCell,
		OpMakeClosure, u32b(2), OpRetVal)}
	inc := &Function{Name: "inc", MaxStack: 3,
		Upvalues: []Upvalue{{FromLocal: true, Index: 0, Cell: true}},
		Code: asm(
			OpLoadUpvalue, u16b(0), OpLoadCell, OpPushConst, u32b(1), OpAddNum,
			OpDup, OpLoadUpvalue, u16b(0), OpStoreCell, OpRetVal)}
	return load(t, []Constant{num(0), num(1)}, logTable(2), module, make, inc)
}

func TestClosuresShareCells(t *testing.T) {
	if got := output(t, counterProgram(t)); got != "2 1\n" {
		t.Errorf("got %q, want two independent counters", got)
	}
}

func TestUpvalueByValueAndStoreUpvalue(t *testing.T) {
	// The closure gets a copy of local 0 and can overwrite its own copy.
	module := &Function{Name: "<module>", LocalCount: 1, MaxStack: 3, Code: asm(
		OpPushConst, u32b(0), OpStoreLocal, u16b(0),
		OpMakeClosure, u32b(1), OpCallClosure, byte(0),
		OpLoadLocal, u16b(0), callLog(2), OpRet)}
	f := &Function{Name: "f", MaxStack: 2, Upvalues: []Upvalue{{FromLocal: true, Index: 0}}, Code: asm(
		OpPushConst, u32b(1), OpStoreUpvalue, u16b(0), OpLoadUpvalue, u16b(0), OpRetVal)}
	p := load(t, []Constant{num(7), num(9)}, logTable(2), module, f)
	if got := output(t, p); got != "9 7\n" {
		t.Errorf("got %q, want the copy changed and the local not", got)
	}
}

func TestNestedUpvalueFromAnUpvalue(t *testing.T) {
	// <module> -> outer (captures local 0) -> inner (captures outer's upvalue 0).
	module := &Function{Name: "<module>", LocalCount: 1, MaxStack: 2, Code: asm(
		OpPushConst, u32b(0), OpStoreLocal, u16b(0),
		OpMakeClosure, u32b(1), OpCallClosure, byte(0), OpCallClosure, byte(0),
		callLog(1), OpRet)}
	outer := &Function{Name: "outer", MaxStack: 1, Upvalues: []Upvalue{{FromLocal: true, Index: 0}},
		Code: asm(OpMakeClosure, u32b(2), OpRetVal)}
	inner := &Function{Name: "inner", MaxStack: 1, Upvalues: []Upvalue{{FromLocal: false, Index: 0}},
		Code: asm(OpLoadUpvalue, u16b(0), OpRetVal)}
	p := load(t, []Constant{num(5)}, logTable(1), module, outer, inner)
	if got := output(t, p); got != "5\n" {
		t.Errorf("got %q", got)
	}
}

func TestClosureIdentityAndPrinting(t *testing.T) {
	module := &Function{Name: "<module>", MaxStack: 3, Code: asm(
		OpMakeClosure, u32b(1), OpMakeClosure, u32b(1), OpEqRef,
		OpMakeClosure, u32b(1), OpMakeClosure, u32b(2),
		callLog(3), OpRet)}
	named := &Function{Name: "double", Code: asm(OpRet)}
	anon := &Function{Name: "<anonymous>", Code: asm(OpRet)}
	p := load(t, nil, logTable(3), module, named, anon)
	if got := output(t, p); got != "true [Function: double] [Function (anonymous)]\n" {
		t.Errorf("got %q", got)
	}
}

func TestLoadCellBeforeInitializationTraps(t *testing.T) {
	module := &Function{Name: "<module>", LocalCount: 1, MaxStack: 1, LocalNames: []string{"y"}, Code: asm(
		OpNewCell, u16b(0), OpLoadLocal, u16b(0), OpLoadCell, callLog(1), OpRet)}
	p := load(t, nil, logTable(1), module)
	if got := runErr(t, p); !strings.Contains(got, `cannot access "y" before its declaration runs`) {
		t.Errorf("got %q", got)
	}
}

func TestLoaderChecksClosures(t *testing.T) {
	withUp := func(u Upvalue) *Function {
		return &Function{Name: "g", Upvalues: []Upvalue{u}, Code: asm(OpRet)}
	}
	cases := []struct {
		name string
		fns  []*Function
		want string
	}{
		{"local capture out of range", []*Function{
			{Name: "<module>", LocalCount: 1, MaxStack: 1, Code: asm(OpMakeClosure, u32b(1), OpPop, OpRet)},
			withUp(Upvalue{FromLocal: true, Index: 3})},
			`upvalue 0 of "g" captures local slot 3, but "<module>" has 1`},
		{"upvalue capture out of range", []*Function{
			{Name: "<module>", MaxStack: 1, Code: asm(OpMakeClosure, u32b(1), OpPop, OpRet)},
			withUp(Upvalue{Index: 0})},
			`upvalue 0 of "g" captures upvalue 0, but "<module>" has 0`},
		{"LOAD_UPVALUE out of range", []*Function{
			{Name: "<module>", MaxStack: 1, Code: asm(OpLoadUpvalue, u16b(0), OpPop, OpRet)}},
			"upvalue index 0 out of range"},
		{"NEW_CELL slot out of range", []*Function{
			{Name: "<module>", Code: asm(OpNewCell, u16b(2), OpRet)}},
			"local slot 2 out of range"},
		{"CALL to a closure function", []*Function{
			{Name: "<module>", LocalCount: 1, Code: asm(OpCall, u32b(1), byte(0), OpRet)},
			withUp(Upvalue{FromLocal: true, Index: 0})},
			"has upvalues and needs MAKE_CLOSURE"},
		{"CALL with the wrong argument count", []*Function{
			{Name: "<module>", MaxStack: 3, Code: asm(OpPushI32_0, OpPushI32_0, OpCall, u32b(1), byte(2), OpRet)},
			{Name: "f", ParamCount: 1, LocalCount: 1, Code: asm(OpRet)}},
			`CALL at offset 2 passes 2 argument(s) to "f", which takes 1`},
		{"entry with upvalues", []*Function{withUp(Upvalue{FromLocal: true, Index: 0})},
			"entry function \"g\" has upvalues"},
		{"AWAIT with an unknown mode", []*Function{{Name: "<module>", Code: asm(OpAwait, 9, OpRet)}},
			"AWAIT at offset 0 has unknown mode 9"},
	}
	for _, c := range cases {
		image, err := (&Program{Functions: c.fns}).Marshal()
		if err != nil {
			t.Fatalf("%s: Marshal: %v", c.name, err)
		}
		if _, err := Unmarshal(image); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want it to mention %q", c.name, err, c.want)
		}
	}
}

// TestEveryExecutableOpcodeIsInTheInterpreter keeps the loader and the
// interpreter in step: every opcode the loader accepts must have a case in
// machine.go's loop, so reaching the "not implemented" branch stays
// impossible.
func TestEveryExecutableOpcodeIsInTheInterpreter(t *testing.T) {
	src, err := os.ReadFile("machine.go")
	if err != nil {
		t.Fatal(err)
	}
	handled := map[string]bool{}
	for _, line := range regexp.MustCompile(`(?m)^\s*case (Op[^:]*):`).FindAllStringSubmatch(string(src), -1) {
		for _, name := range strings.Split(line[1], ",") {
			handled[strings.TrimSpace(name)] = true
		}
	}
	for _, op := range Opcodes() {
		if op.Implemented() && !handled[goName(op)] {
			t.Errorf("the loader accepts %s, but the interpreter has no case %s", op.Name(), goName(op))
		}
	}
}

// goName turns a mnemonic into its Go constant: LOAD_CELL is OpLoadCell and
// PUSH_I32_0 is OpPushI32_0.
func goName(op Opcode) string {
	var sb strings.Builder
	sb.WriteString("Op")
	for _, part := range strings.Split(op.Name(), "_") {
		if part[0] >= '0' && part[0] <= '9' {
			sb.WriteString("_" + part)
			continue
		}
		sb.WriteString(part[:1] + strings.ToLower(part[1:]))
	}
	return sb.String()
}

func TestDisassemblerShowsCaptures(t *testing.T) {
	text := counterProgram(t).Disassemble()
	for _, want := range []string{
		"MAKE_CLOSURE     2          ; inc; captures local 0 (cell)",
		"LOAD_UPVALUE     0          ; captures local 0 (cell)",
		"NEW_CELL         0          ; cell for n",
		"function inc/0  locals=0 maxStack=3 upvalues=1",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, text)
		}
	}
}

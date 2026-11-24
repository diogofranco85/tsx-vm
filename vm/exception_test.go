package vm

import (
	"strings"
	"testing"
)

// errTypes is a minimal Error hierarchy, laid out like stdlib/error.tsv:
//
//	@1 class Error { message, name, stack }
//	@2 class RangeError extends Error
func errTypes() []TypeInfo {
	fields := []Field{{Name: "message", Slot: 0, Repr: ReprPtr}, {Name: "name", Slot: 1, Repr: ReprPtr},
		{Name: "stack", Slot: 2, Repr: ReprPtr}}
	return []TypeInfo{
		{Name: "<none>"},
		{Kind: TypeClass, Name: "Error", Fields: fields},
		{Kind: TypeClass, Name: "RangeError", SuperIndex: 1, Fields: fields},
	}
}

// errConsts: #0 "boom", #1 "Error", #2 "", #3 number 3, #4 "after", #5 "fin".
func errConsts() []Constant {
	return []Constant{str("boom"), str("Error"), str(""), num(3), str("after"), str("fin")}
}

// newError builds an Error with message #0 and an empty stack, as the
// prelude's constructor would.
func newError() []byte {
	return asm(OpNew, u32b(1),
		OpDup, OpPushConst, u32b(0), OpSetField, u32b(1), u16b(0),
		OpDup, OpPushConst, u32b(1), OpSetField, u32b(1), u16b(1),
		OpDup, OpPushConst, u32b(2), OpSetField, u32b(1), u16b(2))
}

// getField reads field slot of the Error on the stack.
func getField(slot int) []byte { return asm(OpGetField, u32b(1), u16b(slot)) }

func runBoth(t *testing.T, p *Program) (string, error) {
	t.Helper()
	var out, errOut strings.Builder
	err := Run(p, &out, &errOut)
	return out.String(), err
}

func TestThrowCaughtInTheSameFrame(t *testing.T) {
	code := asm(newError(), OpThrow) // 0..end of try
	tryEnd := len(code)
	handler := len(code)
	code = append(code, asm(getField(0), callLog(1), OpRet)...)
	module := &Function{Name: "<module>", MaxStack: 4, Code: code,
		Handlers: []Handler{{StartPC: 0, EndPC: uint32(tryEnd), HandlerPC: uint32(handler)}}}
	p := loadTyped(t, errConsts(), errTypes(), logTable(1), module)
	if got := output(t, p); got != "boom\n" {
		t.Errorf("got %q, want the caught message", got)
	}
}

func TestThrowCaughtTwoFramesUp(t *testing.T) {
	// <module> calls f, f calls g, g throws; <module>'s handler catches it,
	// the stack names the throwing frames.
	g := &Function{Name: "g", MaxStack: 4, Code: asm(newError(), OpThrow),
		Lines: []Line{{Offset: 0, Line: 9}}}
	f := &Function{Name: "f", MaxStack: 1, Code: asm(OpCall, u32b(2), byte(0), OpRet),
		Lines: []Line{{Offset: 0, Line: 5}}}
	code := asm(OpCall, u32b(1), byte(0), OpEndTry, OpRet)
	handler := len(code)
	code = append(code, asm(getField(2), callLog(1), OpRet)...)
	module := &Function{Name: "<module>", MaxStack: 4, Code: code, Lines: []Line{{Offset: 0, Line: 1}},
		Handlers: []Handler{{StartPC: 0, EndPC: 7, HandlerPC: uint32(handler)}}}
	p := loadTyped(t, errConsts(), errTypes(), logTable(1), module, f, g)
	want := "Error: boom\n    at g (line 9)\n    at f (line 5)\n    at <module> (line 1)\n"
	if got := output(t, p); got != want {
		t.Errorf("stack:\n got %q\nwant %q", got, want)
	}
}

func TestTrapCaughtAsRangeError(t *testing.T) {
	// [] [3] reads out of range inside the try; the handler prints whether
	// it is a RangeError, its message and its stack.
	code := asm(OpArrayLit, byte(0), u32b(0), OpPushConst, u32b(3), OpArrayGet, OpPop, OpEndTry, OpRet)
	handler := len(code)
	code = append(code, asm(OpDup, OpIsType, u32b(2), callLog(1),
		OpDup, getField(0), callLog(1), getField(2), callLog(1), OpRet)...)
	module := &Function{Name: "<module>", MaxStack: 4, Code: code, Lines: []Line{{Offset: 0, Line: 4}},
		Handlers: []Handler{{StartPC: 0, EndPC: 13, HandlerPC: uint32(handler)}}}
	p := loadTyped(t, errConsts(), errTypes(), logTable(1), module)
	want := "true\nindex 3 is out of range for an array of length 0\n" +
		"RangeError: index 3 is out of range for an array of length 0\n    at <module> (line 4)\n"
	if got := output(t, p); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestTrapWithoutErrorClassesIsUncatchable(t *testing.T) {
	// Without an Error class in the type table a trap cannot become a value,
	// so it ends the program exactly as before stage 10.
	code := asm(OpArrayLit, byte(0), u32b(0), OpPushConst, u32b(0), OpArrayGet, OpPop, OpEndTry, OpRet)
	handler := len(code)
	code = append(code, asm(OpPop, OpRet)...)
	module := &Function{Name: "<module>", MaxStack: 4, Code: code,
		Handlers: []Handler{{StartPC: 0, EndPC: 13, HandlerPC: uint32(handler)}}}
	p := load(t, []Constant{num(0)}, nil, module)
	if got := runErr(t, p); !strings.HasPrefix(got, "runtime error: index 0 is out of range") {
		t.Errorf("got %q", got)
	}
}

func TestUncaughtErrorOutput(t *testing.T) {
	module := &Function{Name: "<module>", MaxStack: 4, Code: asm(newError(), OpThrow),
		Lines: []Line{{Offset: 0, Line: 2}}}
	p := loadTyped(t, errConsts(), errTypes(), nil, module)
	_, err := runBoth(t, p)
	if err == nil || err.Error() != "Uncaught Error: boom\n    at <module> (line 2)" {
		t.Errorf("got %v", err)
	}
}

func TestUncaughtTrapKeepsTheTrapFormat(t *testing.T) {
	// A trap caught by a finally-style handler and rethrown still prints as
	// a runtime error when nothing else catches it.
	code := asm(OpArrayLit, byte(0), u32b(0), OpPushConst, u32b(0), OpArrayGet, OpPop, OpEndTry, OpRet)
	handler := len(code)
	code = append(code, asm(OpRethrow)...)
	module := &Function{Name: "<module>", MaxStack: 4, Code: code, Lines: []Line{{Offset: 0, Line: 3}},
		Handlers: []Handler{{StartPC: 0, EndPC: 13, HandlerPC: uint32(handler)}}}
	p := loadTyped(t, []Constant{num(0)}, errTypes(), nil, module)
	want := "runtime error: index 0 is out of range for an array of length 0\n\tat <module> (line 3)"
	if got := runErr(t, p); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestRethrowKeepsTheOriginalStack(t *testing.T) {
	// g throws; f catches and rethrows with THROW (`throw e` in a catch);
	// <module> prints the stack, which still names g.
	g := &Function{Name: "g", MaxStack: 4, Code: asm(newError(), OpThrow), Lines: []Line{{Offset: 0, Line: 7}}}
	fcode := asm(OpCall, u32b(2), byte(0), OpEndTry, OpRet)
	fh := len(fcode)
	fcode = append(fcode, asm(OpThrow)...)
	f := &Function{Name: "f", MaxStack: 1, Code: fcode, Lines: []Line{{Offset: 0, Line: 4}},
		Handlers: []Handler{{StartPC: 0, EndPC: 7, HandlerPC: uint32(fh)}}}
	code := asm(OpCall, u32b(1), byte(0), OpEndTry, OpRet)
	h := len(code)
	code = append(code, asm(getField(2), callLog(1), OpRet)...)
	module := &Function{Name: "<module>", MaxStack: 4, Code: code, Lines: []Line{{Offset: 0, Line: 1}},
		Handlers: []Handler{{StartPC: 0, EndPC: 7, HandlerPC: uint32(h)}}}
	p := loadTyped(t, errConsts(), errTypes(), logTable(1), module, f, g)
	want := "Error: boom\n    at g (line 7)\n    at f (line 4)\n    at <module> (line 1)\n"
	if got := output(t, p); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestInnermostHandlerWins(t *testing.T) {
	// Two nested ranges over the same THROW: the first (inner) entry runs.
	code := asm(newError(), OpThrow)
	end := len(code)
	inner := len(code)
	code = append(code, asm(OpPop, OpPushConst, u32b(4), callLog(1), OpRet)...)
	outer := len(code)
	code = append(code, asm(OpPop, OpPushConst, u32b(5), callLog(1), OpRet)...)
	module := &Function{Name: "<module>", MaxStack: 4, Code: code, Handlers: []Handler{
		{StartPC: 0, EndPC: uint32(end), HandlerPC: uint32(inner)},
		{StartPC: 0, EndPC: uint32(end), HandlerPC: uint32(outer)},
	}}
	p := loadTyped(t, errConsts(), errTypes(), logTable(1), module)
	if got := output(t, p); got != "after\n" {
		t.Errorf("got %q, want the inner handler", got)
	}
}

func TestLoaderRejectsBadHandlers(t *testing.T) {
	code := asm(OpPushNull, OpPop, OpRet) // offsets 0, 1, 2
	cases := []struct {
		name string
		h    []Handler
		want string
	}{
		{"empty range", []Handler{{StartPC: 1, EndPC: 1, HandlerPC: 0}}, "is empty or inverted"},
		{"past the code", []Handler{{StartPC: 0, EndPC: 9, HandlerPC: 0}}, "runs past the code"},
		{"target off the code", []Handler{{StartPC: 0, EndPC: 1, HandlerPC: 3}}, "is not an instruction boundary"},
		{"type out of range", []Handler{{StartPC: 0, EndPC: 1, HandlerPC: 2, TypeIndex: 7}}, "is not a class"},
		{"crossing ranges", []Handler{{StartPC: 0, EndPC: 2, HandlerPC: 2}, {StartPC: 1, EndPC: 3, HandlerPC: 2}},
			"without nesting inside it"},
		{"outer listed first", []Handler{{StartPC: 0, EndPC: 3, HandlerPC: 2}, {StartPC: 1, EndPC: 2, HandlerPC: 2}},
			"without nesting inside it"},
	}
	for _, c := range cases {
		p := &Program{Functions: []*Function{{Name: "<module>", MaxStack: 1, Code: code, Handlers: c.h}}}
		image, err := p.Marshal()
		if err != nil {
			t.Fatalf("%s: Marshal: %v", c.name, err)
		}
		if _, err := Unmarshal(image); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want it to mention %q", c.name, err, c.want)
		}
	}
	// A range ending inside an instruction is rejected too.
	p := &Program{Functions: []*Function{{Name: "<module>", MaxStack: 1,
		Code: asm(OpPushConst, u32b(0), OpRet), Handlers: []Handler{{StartPC: 0, EndPC: 2, HandlerPC: 5}}}},
		Constants: []Constant{num(1)}}
	image, _ := p.Marshal()
	if _, err := Unmarshal(image); err == nil || !strings.Contains(err.Error(), "instruction boundaries") {
		t.Errorf("mid-instruction range: %v", err)
	}
}

func TestDisassemblerShowsHandlers(t *testing.T) {
	code := asm(newError(), OpThrow)
	end := len(code)
	code = append(code, asm(OpPop, OpRet)...)
	module := &Function{Name: "<module>", MaxStack: 4, Code: code,
		Handlers: []Handler{{StartPC: 0, EndPC: uint32(end), HandlerPC: uint32(end)}}}
	text := loadTyped(t, errConsts(), errTypes(), nil, module).Disassemble()
	if !strings.Contains(text, "handler [0000,0045) -> 0045  catch any") {
		t.Errorf("disassembly lacks the handler table:\n%s", text)
	}
}

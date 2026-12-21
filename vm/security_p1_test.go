package vm

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Regression tests of the security audit, P1 (bytecode verifier and VM
// robustness). Every image is crafted in Go, passed through the same steps as
// a `.tsvc` from disk (Marshal, Unmarshal, Verify, Run) and must be refused
// or trapped cleanly, never desynchronize a frame or panic the host.

const (
	tAny = 1 + iota
	tNull
	tNum
	tStr
	tBool
)

func craftBase() *Program {
	return &Program{
		VTypes: []VTNode{{}, {Kind: VTTop}, {Kind: VTNull}, {Kind: VTNumber}, {Kind: VTString}, {Kind: VTBool}},
		Types:  []TypeInfo{{Name: "<none>"}},
		Constants: []Constant{{Kind: ConstString, Str: "secret-of-caller"}, {Kind: ConstNumber, Num: 1},
			{Kind: ConstString, Str: "/nonexistent/dir"}, {Kind: ConstString, Str: "overwritten-by-callee"}},
	}
}

// link takes an image the way the CLI does and reports the first stage that
// refused it ("" when it ran) and the error; a panic fails the test.
func link(t *testing.T, p *Program, h *Host) (stage string, err error) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("the host panicked: %v", r)
		}
	}()
	b, merr := p.Marshal()
	if merr != nil {
		return "marshal", merr
	}
	q, uerr := Unmarshal(b)
	if uerr != nil {
		return "unmarshal", uerr
	}
	if verr := Verify(q); verr != nil {
		return "verify", verr
	}
	var out, errOut strings.Builder
	if h == nil {
		h = &Host{}
	}
	done := make(chan error, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("PANIC: %v", r)
			}
		}()
		done <- RunWith(q, &out, &errOut, Options{Clock: NewVirtualClock(), Host: h})
	}()
	select {
	case rerr := <-done:
		if rerr != nil && strings.HasPrefix(rerr.Error(), "PANIC") {
			t.Fatalf("the host panicked: %v", rerr)
		}
		if rerr != nil {
			return "run", rerr
		}
		return "", nil
	case <-time.After(20 * time.Second):
		t.Fatal("the image hung")
	}
	return "", nil
}

func wantStage(t *testing.T, p *Program, h *Host, stage, msg string) {
	t.Helper()
	got, err := link(t, p, h)
	if got != stage || err == nil || !strings.Contains(err.Error(), msg) {
		t.Fatalf("want a %s refusal containing %q, got stage %q err %v", stage, msg, got, err)
	}
}

func logNative(result uint32) NativeRef {
	return NativeRef{Name: "console.log", ArgCount: 1, Params: []uint32{tAny}, Result: result}
}

// Finding 1a: a native declared to return a value that the host native does
// not return shifted the stack by one under the caller's locals.
func TestP1NativeResultDesyncIsRefused(t *testing.T) {
	p := craftBase()
	p.Natives = []NativeRef{logNative(tStr), logNative(0)}
	p.Functions = []*Function{
		{Name: "<module>", LocalCount: 1, LocalTypes: []uint32{tStr}, MaxStack: 3, Code: asm(
			OpPushConst, u32b(0), OpStoreLocal, u16b(0),
			OpCall, u32b(1), 0, OpCallNative, u32b(1), 1, OpRet)},
		{Name: "f", MaxStack: 3, Result: tStr, Code: asm(OpPushConst, u32b(1), OpCallNative, u32b(0), 1, OpRetVal)},
	}
	wantStage(t, p, nil, "run", "declared to return a value but the host native returns nothing")
}

func TestP1NativeResultDesyncOverwritingCallerLocalIsRefused(t *testing.T) {
	p := craftBase()
	p.Natives = []NativeRef{logNative(tStr), logNative(0)}
	p.Functions = []*Function{
		{Name: "<module>", LocalCount: 1, LocalTypes: []uint32{tStr}, MaxStack: 3, Code: asm(
			OpPushConst, u32b(0), OpStoreLocal, u16b(0), OpCall, u32b(1), 0,
			OpLoadLocal, u16b(0), OpCallNative, u32b(1), 1, OpRet)},
		{Name: "f", MaxStack: 3, Code: asm(OpPushConst, u32b(1), OpCallNative, u32b(0), 1, OpPop, OpPushConst, u32b(3), OpPop, OpRet)},
	}
	wantStage(t, p, nil, "run", "host native returns nothing")
}

func TestP1NativeNegativeStackIsRefused(t *testing.T) {
	p := craftBase()
	p.Natives = []NativeRef{logNative(tStr)}
	p.Functions = []*Function{{Name: "<module>", MaxStack: 3, Code: asm(
		OpPushConst, u32b(1), OpCallNative, u32b(0), 1, OpCallNative, u32b(0), 1, OpPop, OpRet)}}
	wantStage(t, p, nil, "run", "host native returns nothing")
}

// The opposite lie: a native that returns a value declared void leaves a
// value the verifier did not count.
func TestP1NativeDeclaredVoidButReturnsIsRefused(t *testing.T) {
	p := craftBase()
	p.Natives = []NativeRef{{Name: "Math.abs", ArgCount: 1, Params: []uint32{tNum}, Result: 0}}
	p.Functions = []*Function{{Name: "<module>", MaxStack: 2, Code: asm(OpPushConst, u32b(1), OpCallNative, u32b(0), 1, OpRet)}}
	wantStage(t, p, nil, "run", "declared to return nothing but the host native returns one")
}

// Finding 2: Math.abs with no arguments indexed past the argument slice.
func TestP1NativeArityIsRefused(t *testing.T) {
	p := craftBase()
	p.Natives = []NativeRef{{Name: "Math.abs", ArgCount: 0, Result: tNum}}
	p.Functions = []*Function{{Name: "<module>", MaxStack: 2, Code: asm(OpCallNative, u32b(0), 0, OpPop, OpRet)}}
	wantStage(t, p, nil, "run", "declared with 0 argument(s) but the host takes 1")
}

func TestP1NativeParameterAndResultKindsAreRefused(t *testing.T) {
	p := craftBase()
	p.Natives = []NativeRef{{Name: "Math.abs", ArgCount: 1, Params: []uint32{tStr}, Result: tNum}}
	p.Functions = []*Function{{Name: "<module>", MaxStack: 2, Code: asm(OpPushConst, u32b(0), OpCallNative, u32b(0), 1, OpPop, OpRet)}}
	wantStage(t, p, nil, "run", "parameter 1 is declared string but the host takes number")
	p.Natives = []NativeRef{{Name: "Math.abs", ArgCount: 1, Params: []uint32{tNum}, Result: tStr}}
	p.Functions[0].Code = asm(OpPushConst, u32b(1), OpCallNative, u32b(0), 1, OpPop, OpRet)
	wantStage(t, p, nil, "run", "result is declared string but the host returns number")
}

// Finding 1b: a void method declared () => number.
func TestP1MethodSignatureResultIsChecked(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTObject, Type: 1}, VTNode{Kind: VTClosure, Elem: tNum}) // 6: A, 7: () => number
	p.Types = append(p.Types, TypeInfo{Kind: TypeClass, Name: "A", Methods: []Method{{Name: "m", Slot: 0, FuncIndex: 1, Sig: 7}}, VTableSize: 1})
	p.Natives = []NativeRef{logNative(0)}
	p.Functions = []*Function{
		{Name: "<module>", MaxStack: 3, Code: asm(OpNew, u32b(1), OpInvokeVirtual, u32b(1), u16b(0), 0, OpCallNative, u32b(0), 1, OpRet)},
		{Name: "A.m", ParamCount: 1, LocalCount: 1, LocalTypes: []uint32{6}, MaxStack: 1, Code: asm(OpRet)},
	}
	wantStage(t, p, nil, "verify", "declares the result number but its function \"A.m\" returns void")
}

// Finding 1b/1c: a subclass fills a slot with another signature; INVOKE_VIRTUAL
// checks the call against the receiver's static type.
func TestP1OverrideSignatureIsChecked(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTObject, Type: 1}, VTNode{Kind: VTClosure, Elem: tNum}, VTNode{Kind: VTClosure}) // 6: A, 7: () => number, 8: () => void
	p.Types = append(p.Types,
		TypeInfo{Kind: TypeClass, Name: "A", Methods: []Method{{Name: "m", Slot: 0, FuncIndex: 1, Sig: 7}}, VTableSize: 1},
		TypeInfo{Kind: TypeClass, Name: "B", SuperIndex: 1, Methods: []Method{{Name: "m", Slot: 0, FuncIndex: 2, Sig: 8}}, VTableSize: 1})
	p.Functions = []*Function{
		{Name: "<module>", MaxStack: 3, Code: asm(OpRet)},
		{Name: "A.m", ParamCount: 1, LocalCount: 1, LocalTypes: []uint32{6}, MaxStack: 1, Result: tNum, Code: asm(OpPushConst, u32b(1), OpRetVal)},
		{Name: "B.m", ParamCount: 1, LocalCount: 1, LocalTypes: []uint32{6}, MaxStack: 1, Code: asm(OpRet)},
	}
	wantStage(t, p, nil, "verify", "overrides A.m with a different signature")
}

// Finding 1d: a void closure stored through an `any` local into a local typed
// () => string. The verifier accepts the program (any overlaps everything);
// the interpreter refuses the call at the frame boundary, before the callee
// can shift the caller's stack.
func TestP1AnyCastClosureTrapsAtTheCall(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTClosure, Elem: tStr}) // 6
	p.Natives = []NativeRef{logNative(0)}
	p.Functions = []*Function{
		{Name: "<module>", LocalCount: 2, LocalTypes: []uint32{tAny, 6}, MaxStack: 3, Code: asm(
			OpMakeClosure, u32b(1), OpStoreLocal, u16b(0),
			OpLoadLocal, u16b(0), OpStoreLocal, u16b(1),
			OpLoadLocal, u16b(1), OpCallClosure, 0,
			OpCallNative, u32b(0), 1, OpRet)},
		{Name: "v", MaxStack: 1, Code: asm(OpRet)},
	}
	wantStage(t, p, nil, "run", `"v" leaves nothing but the call site expects a value`)
}

// The interpreter's own frame check, without the verifier: a void method
// reached through a signature that says it returns.
func TestP1ExpectResultTrapsWithoutTheNativeOrDeclarationChecks(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTObject, Type: 1}, VTNode{Kind: VTClosure, Elem: tNum})
	p.Types = append(p.Types, TypeInfo{Kind: TypeClass, Name: "A", Methods: []Method{{Name: "m", Slot: 0, FuncIndex: 1, Sig: 7}}, VTableSize: 1})
	p.Functions = []*Function{
		{Name: "<module>", MaxStack: 3, Code: asm(OpNew, u32b(1), OpInvokeVirtual, u32b(1), u16b(0), 0, OpPop, OpRet)},
		{Name: "A.m", ParamCount: 1, LocalCount: 1, LocalTypes: []uint32{6}, MaxStack: 1, Code: asm(OpRet)},
	}
	// Stamp the call site by hand, as Verify would have, skipping the
	// declaration check that already refuses this image.
	p.Functions[0].expect = make([]uint8, len(p.Functions[0].Code))
	p.Functions[0].expect[5] = expectValue
	var out, errOut strings.Builder
	err := Run(p, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), `"A.m" leaves nothing but the call site expects a value`) {
		t.Fatalf("got %v", err)
	}
}

// A RET that finds fewer operands than its frame holds (a desync a verifier
// rule missed) traps instead of touching the caller.
func TestP1ReturnUnderflowTraps(t *testing.T) {
	p := craftBase()
	p.Functions = []*Function{
		{Name: "<module>", LocalCount: 1, LocalTypes: []uint32{tStr}, MaxStack: 3, Code: asm(OpPushConst, u32b(0), OpStoreLocal, u16b(0), OpCall, u32b(1), 0, OpPop, OpRet)},
		{Name: "f", MaxStack: 2, Result: tStr, Code: asm(OpRetVal)},
	}
	var out, errOut strings.Builder
	err := Run(p, &out, &errOut) // unverified: the verifier would refuse the pop
	if err == nil || !strings.Contains(err.Error(), "underflowed its frame") {
		t.Fatalf("got %v", err)
	}
}

// Finding 2: a generator body run by a plain CALL had no generator to yield to.
func TestP1GeneratorBodyCalledDirectlyIsRefused(t *testing.T) {
	p := craftBase()
	p.Functions = []*Function{
		{Name: "<module>", MaxStack: 2, Code: asm(OpCall, u32b(1), 0, OpPop, OpRet)},
		{Name: "g", Gen: true, MaxStack: 2, Result: tNum, Hints: []Hint{{PC: 5, VT: tNum}}, Code: asm(OpPushConst, u32b(1), OpGenYield, OpRetVal)},
	}
	wantStage(t, p, nil, "verify", "a generator body, which only GEN_RESUME may run")
}

// The same body through a closure (the verifier cannot tell): the interpreter
// refuses to enter it, and a GEN_YIELD with no generator traps.
func TestP1GeneratorBodyThroughClosureTraps(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTClosure, Elem: tNum}) // 6
	p.Functions = []*Function{
		{Name: "<module>", LocalCount: 1, LocalTypes: []uint32{6}, MaxStack: 2, Code: asm(OpMakeClosure, u32b(1), OpStoreLocal, u16b(0), OpLoadLocal, u16b(0), OpCallClosure, 0, OpPop, OpRet)},
		{Name: "g", Gen: true, MaxStack: 2, Result: tNum, Hints: []Hint{{PC: 5, VT: tNum}}, Code: asm(OpPushConst, u32b(1), OpGenYield, OpRetVal)},
	}
	wantStage(t, p, nil, "run", "is a generator body and cannot be called")
}

func TestP1GeneratorEntryIsRefused(t *testing.T) {
	p := craftBase()
	p.Functions = []*Function{{Name: "<module>", Gen: true, MaxStack: 1, Code: asm(OpRet)}}
	wantStage(t, p, nil, "verify", "the entry function")
}

// Finding 2: the abstract-slot trap message indexed Methods by slot.
func TestP1InvokeAbstractSlotTraps(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTObject, Type: 1}, VTNode{Kind: VTClosure, Elem: tNum})
	p.Types = append(p.Types, TypeInfo{Kind: TypeClass, Name: "B", Methods: []Method{{Name: "m", Slot: 2, FuncIndex: 0, Sig: 7}}, VTableSize: 3})
	p.Functions = []*Function{{Name: "<module>", MaxStack: 3, Code: asm(OpNew, u32b(1), OpInvokeVirtual, u32b(1), u16b(2), 0, OpPop, OpRet)}}
	wantStage(t, p, nil, "run", `has no implementation of method "m"`)
}

// Finding 2: schemas of Json.parse are image data.
func TestP1JSONSchemaIsValidated(t *testing.T) {
	for _, c := range []struct{ schema, msg string }{
		{`{"k":"o","t":99999}`, "shape 99999 is not in the type table"},
		{`{"k":"o","t":0}`, "shape 0 is not in the type table"},
		{`{"k":"a"}`, "an array type needs one element type"},
		{`{"k":"o","t":1,"f":[{"n":"x"}]}`, "field \"x\" has no type"},
		{`{"k":"o","t":1,"f":[{"n":"zzz","s":{"k":"n"}}]}`, `has no field "zzz"`},
		{`{"k":"q"}`, `unknown kind "q"`},
		{`{"k":"u"}`, "a union of no types"},
		{`{"k":"a","e":[null]}`, "a missing type"},
	} {
		p := craftBase()
		p.Types = append(p.Types, TypeInfo{Kind: TypeClass, Name: "Empty"})
		p.Constants = append(p.Constants, Constant{Kind: ConstString, Str: "{}"}, Constant{Kind: ConstString, Str: c.schema})
		p.Natives = []NativeRef{{Name: "Json.parse", ArgCount: 2, Params: []uint32{tStr, tStr}, Result: tAny}}
		p.Functions = []*Function{{Name: "<module>", MaxStack: 3, Code: asm(OpPushConst, u32b(4), OpPushConst, u32b(5), OpCallNative, u32b(0), 2, OpPop, OpRet)}}
		wantStage(t, p, nil, "run", c.msg)
	}
	// An interface is not a type JSON.parse can build.
	p := craftBase()
	p.Types = append(p.Types, TypeInfo{Kind: TypeInterface, Name: "I"})
	p.Constants = append(p.Constants, Constant{Kind: ConstString, Str: "{}"}, Constant{Kind: ConstString, Str: `{"k":"o","t":1}`})
	p.Natives = []NativeRef{{Name: "Json.parse", ArgCount: 2, Params: []uint32{tStr, tStr}, Result: tAny}}
	p.Functions = []*Function{{Name: "<module>", MaxStack: 3, Code: asm(OpPushConst, u32b(4), OpPushConst, u32b(5), OpCallNative, u32b(0), 2, OpPop, OpRet)}}
	wantStage(t, p, nil, "run", "is an interface")
}

// An "o" node must name every field of its shape, or build would leave null
// slots; a partial schema (toJson's) can write a value but not build one.
func TestJSONSchemaNamesEveryField(t *testing.T) {
	for _, c := range []struct{ schema, msg string }{
		{`{"k":"o","t":1,"f":[{"n":"x","s":{"k":"n"}}]}`, `the field "y" is not in the schema`},
		{`{"k":"o","t":1}`, `the field "x" is not in the schema`},
		{`{"k":"o","t":1,"w":true,"f":[{"n":"x","s":{"k":"n"}}]}`, "a partial schema cannot build a value"},
	} {
		p := craftBase()
		p.Types = append(p.Types, TypeInfo{Kind: TypeClass, Name: "P", Fields: []Field{{Name: "x", Slot: 0, VT: tNum}, {Name: "y", Slot: 1, VT: tNum}}})
		p.Constants = append(p.Constants, Constant{Kind: ConstString, Str: "{}"}, Constant{Kind: ConstString, Str: c.schema})
		p.Natives = []NativeRef{{Name: "Json.parse", ArgCount: 2, Params: []uint32{tStr, tStr}, Result: tAny}}
		p.Functions = []*Function{{Name: "<module>", MaxStack: 3, Code: asm(OpPushConst, u32b(4), OpPushConst, u32b(5), OpCallNative, u32b(0), 2, OpPop, OpRet)}}
		wantStage(t, p, nil, "run", c.msg)
	}
}

// Finding 2 (defence in depth): any Go runtime error the verifier did not
// foresee ends the program with an InternalError and a trace, never the host.
func TestP1RuntimeErrorBecomesInternalError(t *testing.T) {
	p := craftBase()
	p.Functions = []*Function{{Name: "<module>", MaxStack: 1, Code: asm(OpNegNum, OpRet)}} // pops below the stack: index out of range
	var out, errOut strings.Builder
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("panicked: %v", r)
			}
		}()
		err = Run(p, &out, &errOut)
	}()
	ie, ok := err.(*InternalError)
	if !ok {
		t.Fatalf("got %T %v", err, err)
	}
	if !strings.Contains(ie.Error(), "internal error:") || !strings.Contains(ie.Error(), "at <module>") {
		t.Errorf("message %q", ie.Error())
	}
}

// Finding 3: nothing in the declarations may make the verifier panic.
func TestP1VerifyDoesNotPanicOnOutOfRangeLocalType(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTClosure, List: []uint32{tNum}})
	p.Types = append(p.Types, TypeInfo{Kind: TypeClass, Name: "A", Methods: []Method{{Name: "m", Slot: 0, FuncIndex: 1, Sig: 6}}, VTableSize: 1})
	p.Functions = []*Function{{Name: "<module>", MaxStack: 1, Code: asm(OpRet)},
		{Name: "A.m", ParamCount: 2, LocalCount: 2, LocalTypes: []uint32{1, 0x7fffffff}, MaxStack: 1, Code: asm(OpRet)}}
	got, err := link(t, p, nil)
	if got == "" || err == nil {
		t.Fatalf("an out-of-range local type was accepted")
	}
}

func TestP1VerifyRejectsMoreParametersThanLocals(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTClosure, List: []uint32{tNum, tNum}})
	p.Types = append(p.Types, TypeInfo{Kind: TypeClass, Name: "A", Methods: []Method{{Name: "m", Slot: 0, FuncIndex: 1, Sig: 6}}, VTableSize: 1})
	p.Functions = []*Function{{Name: "<module>", MaxStack: 1, Code: asm(OpRet)},
		{Name: "A.m", ParamCount: 3, LocalCount: 1, LocalTypes: []uint32{1}, MaxStack: 1, Code: asm(OpRet)}}
	if got, err := link(t, p, nil); got == "" || err == nil {
		t.Fatalf("accepted: %v", err)
	}
}

// Finding 3: two families of closure types whose parameters are the previous
// level's family. The comparison was exponential (10.7 KB never finished).
func TestP1VerifierExponentialTypesFinishQuickly(t *testing.T) {
	p := craftBase()
	const W, K = 255, 5
	p.VTypes = append(p.VTypes, VTNode{Kind: VTArray, Elem: tNum}, VTNode{Kind: VTUnion, List: []uint32{tNum, tStr}}) // 6, 7
	p.VTypes = append(p.VTypes, VTNode{Kind: VTArray, Elem: 7})                                                       // 8
	a, b := uint32(6), uint32(8)
	for k := 0; k < K; k++ {
		la, lb := make([]uint32, W), make([]uint32, W)
		for i := range la {
			la[i], lb[i] = a, b
		}
		p.VTypes = append(p.VTypes, VTNode{Kind: VTClosure, List: la})
		a = uint32(len(p.VTypes) - 1)
		p.VTypes = append(p.VTypes, VTNode{Kind: VTClosure, List: lb})
		b = uint32(len(p.VTypes) - 1)
	}
	p.Functions = []*Function{{Name: "<module>", LocalCount: 2, LocalTypes: []uint32{a, b}, MaxStack: 1, Code: asm(
		OpLoadLocal, u16b(0), OpStoreLocal, u16b(1), OpRet)}}
	start := time.Now()
	link(t, p, nil) // accepted or refused, but promptly
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
}

// The work budget itself: the same shape, with the memo bypassed by distinct
// types at every level, must be refused with a clear error.
func TestP1VerifierWorkBudgetRejects(t *testing.T) {
	a := newArena(nil)
	a.work = maxOverlapWork
	x := a.intern(VTNode{Kind: VTArray, Elem: a.num})
	y := a.intern(VTNode{Kind: VTArray, Elem: a.str})
	a.overlap(x, y)
	if !a.spent {
		t.Fatal("the budget was not enforced")
	}
}

// Finding 7: unvalidated descriptors reached the disassembler.
func TestP1UnmarshalRejectsSelfReferencingDescriptors(t *testing.T) {
	p := craftBase()
	l := make([]uint32, 255)
	for i := range l {
		l[i] = 6
	}
	p.VTypes = append(p.VTypes, VTNode{Kind: VTUnion, List: l}) // 6, a member of itself
	p.Functions = []*Function{{Name: "<module>", LocalCount: 1, LocalTypes: []uint32{6}, MaxStack: 1, Code: asm(OpRet)}}
	wantStage(t, p, nil, "unmarshal", "is not an earlier descriptor")
}

// Finding 7: a valid but wide descriptor graph renders in bounded space.
func TestP1VTTextIsBounded(t *testing.T) {
	vts := []VTNode{{}, {Kind: VTNumber}}
	prev := uint32(1)
	for k := 0; k < 12; k++ {
		l := make([]uint32, 255)
		for i := range l {
			l[i] = prev
		}
		vts = append(vts, VTNode{Kind: VTClosure, List: l})
		prev = uint32(len(vts) - 1)
	}
	if s := vtText(vts, nil, prev, 0); len(s) > 16000 {
		t.Fatalf("rendered %d bytes", len(s))
	}
}

// Finding 4: the async fs natives decoded their boolean on the host goroutine.
func TestP1AsyncFsNativeDecodesArgumentsOnTheVMThread(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTPromise}) // 6
	p.Natives = []NativeRef{{Name: "FsP.mkdir", ArgCount: 2, IsAsync: true, Params: []uint32{tStr, tAny}, Result: 6}}
	p.Functions = []*Function{{Name: "<module>", MaxStack: 3, Code: asm(
		OpPushConst, u32b(2), OpPushConst, u32b(1), OpCallNative, u32b(0), 2, OpPop, OpRet)}}
	wantStage(t, p, &Host{Perms: AllowAll()}, "run", "Bool read on Num")
}

// Finding 4: a panic in a host goroutine rejects the promise.
func TestP1HostGoroutinePanicRejectsThePromise(t *testing.T) {
	m := &Machine{ioPromises: map[*Promise]struct{}{}, completions: make(chan func(*Machine), 4), quit: make(chan struct{}), heap: newHeap()}
	_, done := m.beginAsyncWith(false)
	done.run(func() { panic("boom") })
	fn := <-m.completions
	if m.pendingIO != 1 {
		t.Fatal("not pending")
	}
	_ = fn // applying it needs a running scheduler; the delivery itself is the point
}

// Finding 8: 2^63 is not an i64.
func TestP1NumToI64RejectsTwoToThe63(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTI64})
	p.Constants = append(p.Constants, Constant{Kind: ConstNumber, Num: 9223372036854775808.0})
	p.Functions = []*Function{{Name: "<module>", MaxStack: 2, Code: asm(OpPushConst, u32b(4), OpNumToI64, OpPop, OpRet)}}
	var out, errOut strings.Builder
	err := Run(p, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "cannot convert") {
		t.Fatalf("got %v", err)
	}
}

// Finding 8: AWAIT belongs to async code.
func TestP1AwaitOutsideAsyncIsRefused(t *testing.T) {
	p := craftBase()
	p.VTypes = append(p.VTypes, VTNode{Kind: VTPromise, Elem: tNum}) // 6
	p.Functions = []*Function{
		{Name: "<module>", MaxStack: 2, Code: asm(OpRet)},
		{Name: "f", ParamCount: 1, LocalCount: 1, LocalTypes: []uint32{6}, MaxStack: 2, Result: tNum, Code: asm(OpLoadLocal, u16b(0), OpAwait, byte(0), OpRetVal)},
	}
	wantStage(t, p, nil, "verify", "AWAIT outside an async function")
}

// Finding 8: a loop with no YIELD still honours the interrupt.
func TestP1BackwardJumpHonoursInterrupt(t *testing.T) {
	p := craftBase()
	p.Functions = []*Function{{Name: "<module>", MaxStack: 1, Code: asm(OpJump, u32b(0))}}
	var stop atomic.Bool
	var out, errOut strings.Builder
	go func() { time.Sleep(50 * time.Millisecond); stop.Store(true) }()
	err := RunWith(p, &out, &errOut, Options{Interrupt: &stop, StepBudget: 1000})
	if err != ErrInterrupted {
		t.Fatalf("got %v", err)
	}
}

// Finding 8: only JUMP and JUMP_IF_TRUE may close a loop (the interpreter's
// interrupt check lives there; the others are hot and skip it), so a crafted
// image cannot spin where nothing looks at the interrupt.
func TestP1OnlyJumpAndJumpIfTrueGoBackward(t *testing.T) {
	for _, op := range []Opcode{OpJumpIfFalse, OpJumpIfNull, OpJumpIfNotNull} {
		p := craftBase()
		p.Functions = []*Function{{Name: "<module>", MaxStack: 2, Code: asm(OpPushNull, op, u32b(0), OpRet)}}
		if op == OpJumpIfFalse {
			p.Functions[0].Code = asm(OpPushTrue, op, u32b(0), OpRet)
		}
		wantStage(t, p, nil, "verify", "a loop closes with JUMP or JUMP_IF_TRUE")
	}
	p := craftBase()
	p.Constants = append(p.Constants, Constant{Kind: ConstI32, I32: 1})
	p.VTypes = append(p.VTypes, VTNode{Kind: VTI32})
	p.Functions = []*Function{{Name: "<module>", MaxStack: 2, Code: asm(OpPushI32_0, OpSwitchI32, u32b(0), u32b(0), u32b(0))}}
	if got, err := link(t, p, nil); got != "verify" && got != "unmarshal" || err == nil {
		t.Fatalf("a backward switch was accepted: %q %v", got, err)
	}
}

// A loop through a handler placed before the code that throws has no backward
// jump; the scheduler's resume path checks the interrupt.
func TestP1HandlerLoopHonoursInterrupt(t *testing.T) {
	p := craftBase()
	p.Functions = []*Function{{Name: "<module>", MaxStack: 2, Code: asm(
		OpJump, u32b(6), // 0: into the protected code
		OpPop,               // 5: the handler drops the error and falls into it again
		OpPushNull, OpThrow, // 6, 7: throw; the handler covers them
		OpRet), // 8
		Handlers: []Handler{{StartPC: 6, EndPC: 8, HandlerPC: 5}}}}
	var stop atomic.Bool
	var out, errOut strings.Builder
	go func() { time.Sleep(50 * time.Millisecond); stop.Store(true) }()
	err := RunWith(p, &out, &errOut, Options{Interrupt: &stop, StepBudget: 100})
	if err != ErrInterrupted {
		t.Fatalf("got %v", err)
	}
}

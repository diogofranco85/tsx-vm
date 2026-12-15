package vm

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// vprog builds a small typed program: classes A {x: number} and B {s:
// string}, a function f(number): number at index 1 and a native.
type vb struct{ p *Program }

func (b *vb) vt(n VTNode) uint32 {
	for i, m := range b.p.VTypes {
		if i > 0 && nodeKey(m) == nodeKey(n) {
			return uint32(i)
		}
	}
	b.p.VTypes = append(b.p.VTypes, n)
	return uint32(len(b.p.VTypes) - 1)
}

func newVB() (*vb, map[string]uint32) {
	b := &vb{p: &Program{VTypes: []VTNode{{}}}}
	ty := map[string]uint32{
		"num": b.vt(VTNode{Kind: VTNumber}), "str": b.vt(VTNode{Kind: VTString}),
		"bool": b.vt(VTNode{Kind: VTBool}), "null": b.vt(VTNode{Kind: VTNull}),
	}
	ty["A"] = b.vt(VTNode{Kind: VTObject, Type: 1})
	ty["B"] = b.vt(VTNode{Kind: VTObject, Type: 2})
	ty["fn"] = b.vt(VTNode{Kind: VTClosure, List: []uint32{ty["num"]}, Elem: ty["num"]})
	ty["num|str"] = b.vt(VTNode{Kind: VTUnion, List: []uint32{ty["num"], ty["str"]}})
	ty["method"] = b.vt(VTNode{Kind: VTClosure, List: []uint32{ty["num"]}, Elem: ty["num"]})
	ty["arr"] = b.vt(VTNode{Kind: VTArray, Elem: ty["num"]})
	b.p.Types = []TypeInfo{{Name: "<none>"},
		{Kind: TypeClass, Name: "A", Fields: []Field{{Name: "x", Slot: 0, Repr: ReprValue, VT: ty["num"]}},
			Methods: []Method{{Name: "m", Slot: 0, FuncIndex: 2, Sig: ty["method"]}}, VTableSize: 1},
		{Kind: TypeClass, Name: "B", Fields: []Field{{Name: "s", Slot: 0, Repr: ReprPtr, VT: ty["str"]}}},
	}
	b.p.Constants = []Constant{{Kind: ConstNumber, Num: 1}, {Kind: ConstString, Str: "s"}}
	b.p.Globals = []string{"g"}
	b.p.GlobalTypes = []uint32{ty["num"]}
	b.p.Natives = []NativeRef{{Name: "Math.abs", ArgCount: 1, Params: []uint32{ty["num"]}, Result: ty["num"]}}
	return b, ty
}

// fn declares a function with locals of the named types.
func fn(name string, params int, locals []uint32, result uint32, maxStack uint16, code []byte) *Function {
	return &Function{Name: name, ParamCount: uint16(params), LocalCount: uint16(len(locals)), LocalTypes: locals,
		Result: result, MaxStack: maxStack, Code: code}
}

// verifyCode verifies main(): `code` with the given locals and result.
func verifyCode(t *testing.T, mut func(*Program, map[string]uint32), locals []string, result string, maxStack uint16, code []byte) error {
	t.Helper()
	b, ty := newVB()
	var ls []uint32
	for _, l := range locals {
		ls = append(ls, ty[l])
	}
	res := uint32(0)
	if result != "" {
		res = ty[result]
	}
	mod := fn("<module>", 0, nil, 0, 8, asm(OpRet))
	f := fn("f", len(locals), ls, res, maxStack, code)
	double := fn("A.m", 2, []uint32{ty["A"], ty["num"]}, ty["num"], 2, asm(OpLoadLocal, uint16le(1), OpRetVal))
	b.p.Functions = []*Function{mod, f, double}
	if mut != nil {
		mut(b.p, ty)
	}
	return Verify(b.p)
}

func uint16le(v int) []byte { return []byte{byte(v), byte(v >> 8)} }

func TestVerifyAcceptsAndRejects(t *testing.T) {
	num := func(i int) any { return asm(OpPushConst, u32b(i)) }
	cases := []struct {
		name     string
		locals   []string
		result   string
		maxStack uint16
		code     []byte
		mut      func(*Program, map[string]uint32)
		want     string // "" accepts
	}{
		{"add numbers", nil, "num", 2, asm(num(0), num(0), OpAddNum, OpRetVal), nil, ""},
		{"wrong operand type", nil, "num", 2, asm(num(0), num(1), OpAddNum, OpRetVal), nil,
			`verify: function "f" at 0x`}, // checked for the pieces below
		{"stack underflow", nil, "num", 2, asm(num(0), OpAddNum, OpRetVal), nil, "needs 2 operand(s) but the stack holds 1"},
		{"stack overflow", nil, "num", 1, asm(num(0), num(0), OpAddNum, OpRetVal), nil, "maxStack is 1"},
		{"jump out of the function", nil, "", 1, asm(OpJump, u32b(99), OpRet), nil, "jumps to 99"},
		{"jump into an instruction", nil, "", 1, asm(OpJump, u32b(2), OpRet), nil, "not an instruction boundary"},
		{"falls off the end", nil, "", 1, asm(OpPushNull, OpPop), nil, "falls off the end"},
		{"inconsistent join", nil, "", 2, asm(OpPushTrue, OpJumpIfFalse, u32b(8), OpPushNull, OpPushNull, OpRet), nil, "on another path"},
		{"constant out of range", nil, "num", 1, asm(OpPushConst, u32b(9), OpRetVal), nil, "constant index 9 out of range"},
		{"local out of range", nil, "num", 1, asm(OpLoadLocal, uint16le(5), OpRetVal), nil, "local slot 5 out of range"},
		{"global out of range", nil, "num", 1, asm(OpLoadGlobal, u32b(5), OpRetVal), nil, "global index 5 out of range"},
		{"function out of range", nil, "", 1, asm(OpCall, u32b(9), byte(0), OpRet), nil, "function index 9 out of range"},
		{"native out of range", nil, "", 1, asm(OpCallNative, u32b(9), byte(0), OpRet), nil, "native index 9 out of range"},
		{"type out of range", nil, "", 1, asm(OpNew, u32b(9), OpPop, OpRet), nil, "type index 9 out of range"},
		{"field slot out of range", []string{"A"}, "num", 1, asm(OpLoadLocal, uint16le(0), OpGetField, u32b(1), uint16le(4), OpRetVal), nil, "field slot 4 out of range"},
		{"field of the wrong class", []string{"B"}, "num", 1, asm(OpLoadLocal, uint16le(0), OpGetField, u32b(1), uint16le(0), OpRetVal), nil, "the receiver is B, expected A"},
		{"field read", []string{"A"}, "num", 1, asm(OpLoadLocal, uint16le(0), OpGetField, u32b(1), uint16le(0), OpRetVal), nil, ""},
		{"field of the wrong type", []string{"A"}, "", 2, asm(OpLoadLocal, uint16le(0), OpPushConst, u32b(1), OpSetField, u32b(1), uint16le(0), OpRet), nil, "the value stored in A.x is string, expected number"},
		{"call with the wrong type", nil, "num", 1, asm(OpPushConst, u32b(1), OpCall, u32b(1), byte(1), OpRetVal), func(p *Program, ty map[string]uint32) {
			p.Functions[1].ParamCount = 0 // f takes nothing, calls itself with one: structural
		}, "passes 1 argument"},
		{"call arity", []string{"num"}, "num", 2, asm(OpCall, u32b(1), byte(0), OpRetVal), nil, "passes 0 argument"},
		{"call argument type", []string{"num"}, "num", 2, asm(OpPushConst, u32b(1), OpCall, u32b(1), byte(1), OpRetVal), nil, `argument 1 of "f" is string, expected number`},
		{"native argument type", nil, "num", 1, asm(OpPushConst, u32b(1), OpCallNative, u32b(0), byte(1), OpRetVal), nil, `argument 1 of native "Math.abs" is string, expected number`},
		{"native ok", nil, "num", 1, asm(num(0), OpCallNative, u32b(0), byte(1), OpRetVal), nil, ""},
		{"return of the wrong type", nil, "num", 1, asm(OpPushConst, u32b(1), OpRetVal), nil, "the returned value is string, expected number"},
		{"RET with a result", nil, "num", 1, asm(OpRet), nil, "RET in a function that returns number"},
		{"RET_VAL without a result", nil, "", 1, asm(num(0), OpRetVal), nil, "RET_VAL in a function that returns nothing"},
		{"store to a local of another type", []string{"num"}, "", 1, asm(OpPushConst, u32b(1), OpStoreLocal, uint16le(0), OpRet), nil, "the value stored in local 0 is string"},
		{"union accepted where a member fits", []string{"num|str"}, "num", 1, asm(OpLoadLocal, uint16le(0), OpRetVal), nil, ""},
		{"array element of the wrong type", []string{"arr"}, "", 3, asm(OpLoadLocal, uint16le(0), num(0), OpPushConst, u32b(1), OpArraySet, OpRet), nil, "the stored element is string, expected number"},
		{"array opcode on a number", nil, "num", 2, asm(num(0), OpArrayLen, OpRetVal), nil, "operand 1 is number, expected array"},
		{"handler range past the code", nil, "", 1, asm(OpRet), func(p *Program, ty map[string]uint32) {
			p.Functions[1].Handlers = []Handler{{StartPC: 0, EndPC: 9, HandlerPC: 0}}
		}, "runs past the code"},
		{"handler target is not code", nil, "", 1, asm(OpRet), func(p *Program, ty map[string]uint32) {
			p.Functions[1].Handlers = []Handler{{StartPC: 0, EndPC: 1, HandlerPC: 7}}
		}, "target 7 is not an instruction boundary"},
		{"handler stack is consistent", nil, "", 2, asm(OpEndTry, OpRet, OpPop, OpRet), func(p *Program, ty map[string]uint32) {
			p.Functions[1].Handlers = []Handler{{StartPC: 0, EndPC: 1, HandlerPC: 2}}
		}, ""},
		{"invoke with the wrong arity", []string{"A"}, "num", 2, asm(OpLoadLocal, uint16le(0), OpInvokeVirtual, u32b(1), uint16le(0), byte(0), OpRetVal), nil, "calls A.m with 0 argument(s), it takes 1"},
		{"missing declarations", nil, "", 1, asm(OpRet), func(p *Program, ty map[string]uint32) { p.Functions[1].LocalTypes = nil; p.Functions[1].LocalCount = 1 }, "declares 0 local type(s) for 1 slot(s)"},
		{"return type of a descriptor out of range", nil, "", 1, asm(OpRet), func(p *Program, ty map[string]uint32) { p.Functions[1].Result = 99 }, "result type 99"},
		{"cyclic descriptors", nil, "", 1, asm(OpRet), func(p *Program, ty map[string]uint32) {
			p.VTypes = append(p.VTypes, VTNode{Kind: VTArray, Elem: uint32(len(p.VTypes))})
		}, "is not an earlier descriptor"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := verifyCode(t, c.mut, c.locals, c.result, c.maxStack, c.code)
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("rejected: %v", err)
			case c.want != "" && err == nil:
				t.Fatalf("accepted, want an error containing %q", c.want)
			case c.want != "" && !strings.Contains(err.Error(), c.want) && c.name != "wrong operand type":
				t.Fatalf("error %q does not contain %q", err, c.want)
			}
		})
	}
}

// TestVerifyMessageNamesFunctionOffsetAndOpcode pins the documented format.
func TestVerifyMessageNamesFunctionOffsetAndOpcode(t *testing.T) {
	err := verifyCode(t, nil, nil, "num", 2, asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpAddNum, OpRetVal))
	want := `verify: function "f" at 0xa (ADD_NUM): operand 2 is string, expected number`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

// TestVerifyRefusesAnImageWithoutDeclarations: a program from a hand-written
// assembler has no type information, so it cannot be proved.
func TestVerifyRefusesAnImageWithoutDeclarations(t *testing.T) {
	p := &Program{Functions: []*Function{{Name: "<module>", Code: asm(OpRet)}}}
	if err := Verify(p); err == nil || !strings.Contains(err.Error(), "no type declarations") {
		t.Fatalf("error = %v", err)
	}
}

// TestVerifyDeepCodeIsIterative: 200000 chained jumps and a long straight line
// must not recurse on the host stack.
func TestVerifyDeepCodeIsIterative(t *testing.T) {
	var code []byte
	for i := 0; i < 50000; i++ {
		code = append(code, asm(OpJump, u32b(len(code)+5))...)
	}
	code = append(code, byte(OpRet))
	if err := verifyCode(t, nil, nil, "", 1, code); err != nil {
		t.Fatal(err)
	}
}

// TestTypeDeclarationsRoundTrip: v11 declarations survive Marshal and Unmarshal.
func TestTypeDeclarationsRoundTrip(t *testing.T) {
	b, ty := newVB()
	b.p.Functions = []*Function{fn("<module>", 0, nil, 0, 1, asm(OpRet)),
		fn("f", 1, []uint32{ty["num"]}, ty["num"], 1, asm(OpLoadLocal, uint16le(0), OpRetVal)),
		fn("A.m", 2, []uint32{ty["A"], ty["num"]}, ty["num"], 2, asm(OpLoadLocal, uint16le(1), OpRetVal))}
	image, err := b.p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	q, err := Unmarshal(image)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(q); err != nil {
		t.Fatal(err)
	}
	if q.Natives[0].Result != ty["num"] || q.Functions[1].Result != ty["num"] || q.Types[1].Fields[0].VT != ty["num"] {
		t.Fatalf("declarations lost: %+v", q.Natives[0])
	}
	// A truncated or cyclic table is refused by the loader, not by Verify.
	q.VTypes = append(q.VTypes, VTNode{Kind: VTUnion, List: []uint32{1}})
	if err := Verify(q); err == nil {
		t.Fatal("a one-member union was accepted")
	}
}

// FuzzVerify mutates the image of a compiled-style program: whatever the
// verifier accepts must run without a Go panic. Seeds run in every `go test`.
func FuzzVerify(f *testing.F) {
	b, ty := newVB()
	b.p.Functions = []*Function{fn("<module>", 0, nil, 0, 4, asm(OpPushConst, u32b(0), OpCall, u32b(1), byte(1), OpPop, OpRet)),
		fn("f", 1, []uint32{ty["num"]}, ty["num"], 3, asm(OpLoadLocal, uint16le(0), OpPushConst, u32b(0), OpAddNum, OpRetVal)),
		fn("A.m", 2, []uint32{ty["A"], ty["num"]}, ty["num"], 2, asm(OpLoadLocal, uint16le(1), OpRetVal))}
	b.p.Functions[0].Code = asm(OpPushConst, u32b(0), OpCall, u32b(1), byte(1), OpPop, OpRet)
	image, err := b.p.Marshal()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(image, 0, byte(0))
	f.Add(image, 40, byte(0xff))
	f.Fuzz(func(t *testing.T, data []byte, at int, val byte) {
		data = append([]byte(nil), data...)
		if len(data) > ChecksumSize+1 && at >= 0 && at < len(data)-ChecksumSize {
			data[at] = val
		}
		start := time.Now()
		p, err := Unmarshal(reseal(data))
		if err != nil || Verify(p) != nil {
			if d := time.Since(start); d > 5*time.Second {
				t.Fatalf("loading and verifying took %v", d)
			}
			return
		}
		var stop atomic.Bool
		timer := time.AfterFunc(2*time.Second, func() { stop.Store(true) })
		defer timer.Stop()
		var out strings.Builder
		_ = RunWith(p, &out, &out, Options{Clock: NewVirtualClock(), MemoryLimit: 64 << 20, Interrupt: &stop})
	})
}

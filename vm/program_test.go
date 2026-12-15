package vm

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"strings"
	"testing"
)

func TestDisassembleShape(t *testing.T) {
	p := load(t, []Constant{num(10), str("fib("), i32c(7)}, logTable(1),
		&Function{Name: "<module>", LocalCount: 1, MaxStack: 4,
			Code: append(asm(OpPushConst, u32b(0), OpStoreLocal, u16b(0), OpLoadLocal, u16b(0)),
				append(callLog(1), byte(OpRet))...),
			Lines: []Line{{Offset: 0, Line: 3}, {Offset: 11, Line: 4}}})

	out := p.Disassemble()

	for _, want := range []string{
		"TSX-VM bytecode v11  entry=<module>  globals=0",
		"constants:",
		`#0   number 10`,
		`#1   string "fib("`,
		`#2   i32    7`,
		"natives:",
		"$0   console.log/1",
		"function <module>/0  locals=1 maxStack=4",
		"PUSH_CONST",
		"line 3",
		"line 4",
		"; number 10",
		"; local",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, out)
		}
	}
}

func TestDisassembleAnnotatesOperands(t *testing.T) {
	// A bare index tells a reader nothing; the comment column is the point.
	callee := &Function{Name: "callee", ParamCount: 1, LocalCount: 1, MaxStack: 2,
		Code: asm(OpLoadLocal, u16b(0), OpRetVal)}
	module := &Function{Name: "<module>", LocalCount: 1, MaxStack: 4,
		Code: asm(OpPushConst, u32b(0), OpCall, u32b(1), byte(1), OpPop, OpRet)}

	p := load(t, []Constant{num(1)}, nil, module, callee)
	out := p.Disassemble()

	if !strings.Contains(out, "; callee") {
		t.Errorf("CALL is not annotated with the callee name:\n%s", out)
	}
	// LOAD_LOCAL serves params and locals alike, so the comment distinguishes.
	if !strings.Contains(out, "; param") {
		t.Errorf("the callee's parameter slot is not labelled:\n%s", out)
	}
}

func TestDisassembleIsStable(t *testing.T) {
	p := expr(t, []Constant{num(1)}, asm(OpPushConst, u32b(0)))
	if p.Disassemble() != p.Disassemble() {
		t.Error("Disassemble is not deterministic")
	}
}

func TestDisassembleEmptyPool(t *testing.T) {
	p := load(t, nil, nil, &Function{Name: "<module>", Code: asm(OpRet)})
	if !strings.Contains(p.Disassemble(), "(none)") {
		t.Errorf("an empty pool should say so:\n%s", p.Disassemble())
	}
}

func TestChecksumDetectsAnyChange(t *testing.T) {
	img := validImage(t)
	p, err := Unmarshal(img)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := Checksum(img)
	if p.Checksum != want || !strings.Contains(p.Disassemble(), "checksum sha256:"+want) {
		t.Errorf("checksum not exposed: %q vs %q", p.Checksum, want)
	}
	for i := range img { // a flipped byte anywhere, trailer included
		bad := append([]byte(nil), img...)
		bad[i] ^= 1
		if _, err := Unmarshal(bad); err == nil {
			t.Fatalf("flipping byte %d was accepted", i)
		}
	}
	for n := 0; n < len(img); n++ { // every truncation
		if _, err := Unmarshal(img[:n]); err == nil {
			t.Fatalf("truncation to %d bytes was accepted", n)
		}
	}
	bad := append([]byte(nil), img...)
	bad[len(bad)/2] ^= 1
	if _, err := Unmarshal(bad); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("want checksum mismatch, got %v", err)
	}
}

func TestChecksumIsContentDerived(t *testing.T) {
	a, b := validImage(t), validImage(t)
	if !bytes.Equal(a, b) {
		t.Fatal("same program gave different bytes")
	}
	p := &Program{Constants: []Constant{num(2)}, Functions: []*Function{{Name: "<module>", LocalCount: 1, MaxStack: 1,
		Code: asm(OpPushConst, u32b(0), OpStoreLocal, u16b(0), OpRet)}}}
	c, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := Checksum(a)
	cc, _ := Checksum(c)
	if ca == cc {
		t.Error("different programs share a checksum")
	}
}

func TestMarshalRejectsBadEntry(t *testing.T) {
	p := &Program{Entry: 5, Functions: []*Function{{Name: "<module>", Code: asm(OpRet)}}}
	if _, err := p.Marshal(); err == nil {
		t.Error("Marshal accepted an out-of-range entry index")
	}
}

// validImage builds a small well-formed image for the mutation tests below.
func validImage(t *testing.T) []byte {
	t.Helper()
	p := &Program{Entry: 0, Constants: []Constant{num(1)},
		Functions: []*Function{{Name: "<module>", LocalCount: 1, MaxStack: 1,
			Code: asm(OpPushConst, u32b(0), OpStoreLocal, u16b(0), OpRet)}}}
	b, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// reseal recomputes the checksum trailer after a test edited the body, so the
// structural checks behind the checksum stay reachable.
func reseal(b []byte) []byte {
	if len(b) < ChecksumSize {
		return b
	}
	body := b[:len(b)-ChecksumSize]
	sum := sha256.Sum256(body)
	return append(append([]byte(nil), body...), sum[:]...)
}

func TestUnmarshalRejectsBadImages(t *testing.T) {
	cases := []struct {
		name   string
		mutate func([]byte) []byte
		want   string
	}{
		{"empty", func([]byte) []byte { return nil }, "truncated"},
		{"bad magic", func(b []byte) []byte {
			out := append([]byte(nil), b...)
			binary.LittleEndian.PutUint32(out, 0xdeadbeef)
			return out
		}, "not a .tsvc file"},

		// A v1 image must be refused rather than reinterpreted: v1 had
		// int/float with different division semantics, so running it would
		// silently change results.
		{"version 1 is refused", func(b []byte) []byte {
			out := append([]byte(nil), b...)
			binary.LittleEndian.PutUint16(out[4:], 1)
			return out
		}, "unsupported bytecode version 1"},
		{"version 2 is refused", func(b []byte) []byte {
			out := append([]byte(nil), b...)
			binary.LittleEndian.PutUint16(out[4:], 2)
			return out
		}, "unsupported bytecode version 2"},
		{"huge global count", func(b []byte) []byte {
			out := append([]byte(nil), b...)
			binary.LittleEndian.PutUint32(out[12:], 1<<30)
			return out
		}, "implausible element count"},

		{"future version is refused", func(b []byte) []byte {
			out := append([]byte(nil), b...)
			binary.LittleEndian.PutUint16(out[4:], 99)
			return out
		}, "unsupported bytecode version 99"},

		{"truncated body", func(b []byte) []byte { return b[:len(b)-4] }, "truncated"},

		{"entry out of range", func(b []byte) []byte {
			out := append([]byte(nil), b...)
			binary.LittleEndian.PutUint32(out[8:], 7)
			return out
		}, "entry index"},
	}

	for _, c := range cases {
		_, err := Unmarshal(reseal(c.mutate(validImage(t))))
		if err == nil {
			t.Errorf("%s: Unmarshal accepted an invalid image", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q does not mention %q", c.name, err, c.want)
		}
	}
}

func TestValidateRejectsStructurallyBrokenCode(t *testing.T) {
	cases := []struct {
		name string
		p    *Program
		want string
	}{
		{"unknown opcode",
			&Program{Entry: 0, Functions: []*Function{{Name: "f", Code: []byte{0xfe}}}},
			"unknown opcode"},

		{"truncated operand",
			&Program{Entry: 0, Functions: []*Function{{Name: "f",
				Code: []byte{byte(OpPushConst), 0x00}}}},
			"truncated operand"},

		{"constant index out of range",
			&Program{Entry: 0, Functions: []*Function{{Name: "f",
				Code: asm(OpPushConst, u32b(9), OpRet)}}},
			"constant index 9 out of range"},

		{"local slot out of range",
			&Program{Entry: 0, Functions: []*Function{{Name: "f", LocalCount: 1,
				Code: asm(OpLoadLocal, u16b(5), OpRet)}}},
			"local slot 5 out of range"},

		{"function index out of range",
			&Program{Entry: 0, Functions: []*Function{{Name: "f",
				Code: asm(OpCall, u32b(9), byte(0), OpRet)}}},
			"function index 9 out of range"},

		{"native index out of range",
			&Program{Entry: 0, Functions: []*Function{{Name: "f",
				Code: asm(OpCallNative, u32b(3), byte(0), OpRet)}}},
			"native index 3 out of range"},

		{"native argument count differs from the table",
			&Program{Entry: 0, Natives: []NativeRef{{Name: "Math.abs", ArgCount: 1}}, Functions: []*Function{{Name: "f",
				Code: asm(OpCallNative, u32b(0), byte(9), OpRet)}}},
			"passes 9 argument(s) to \"Math.abs\", which takes 1"},

		// A jump into the middle of an instruction would desynchronize the
		// decoder, which is why the loader walks boundaries first.
		{"jump into the middle of an instruction",
			&Program{Entry: 0, Constants: []Constant{num(1)},
				Functions: []*Function{{Name: "f", MaxStack: 1,
					Code: asm(OpJump, u32b(1), OpPushConst, u32b(0), OpRet)}}},
			"not an instruction boundary"},

		{"more params than locals",
			&Program{Entry: 0, Functions: []*Function{{Name: "f",
				ParamCount: 3, LocalCount: 1, Code: asm(OpRet)}}},
			"only 1 local slot"},

		{"inverted handler range",
			&Program{Entry: 0, Functions: []*Function{{Name: "f", Code: asm(OpRet),
				Handlers: []Handler{{StartPC: 5, EndPC: 2, HandlerPC: 0}}}}},
			"empty or inverted"},

		{"unsorted line table",
			&Program{Entry: 0, Functions: []*Function{{Name: "f", Code: asm(OpRet),
				Lines: []Line{{Offset: 1, Line: 2}, {Offset: 0, Line: 3}}}}},
			"not sorted"},

		{"AWAIT mode out of range",
			&Program{Entry: 0, Functions: []*Function{{Name: "f",
				Code: asm(OpAwait, 2, OpRet)}}},
			"unknown mode 2"},
	}

	for _, c := range cases {
		image, err := c.p.Marshal()
		if err != nil {
			t.Fatalf("%s: Marshal: %v", c.name, err)
		}
		_, err = Unmarshal(image)
		if err == nil {
			t.Errorf("%s: the loader accepted invalid bytecode", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q does not mention %q", c.name, err, c.want)
		}
	}
}

func TestRoundTripPreservesEverything(t *testing.T) {
	// Every table has to survive, or `tsv build` output is unusable. The type
	// and handler tables are exercised here even though stage 6 cannot run
	// them, so the format is pinned before the features arrive.
	original := &Program{
		Entry: 0,
		Flags: FlagDebugInfo,
		Constants: []Constant{
			num(1.5), num(math.Inf(1)), i32c(-7), i64c(1 << 40),
			str("hi"), {Kind: ConstBigint, Str: "123456789012345678901234567890"},
		},
		Types: []TypeInfo{
			{Name: "<none>"},
			{Kind: TypeClass, Name: "Point", VTableSize: 2, Interfaces: []uint32{2},
				Fields:  []Field{{Name: "x", Slot: 0, Repr: ReprValue}, {Name: "label", Slot: 1, Repr: ReprPtr}},
				Methods: []Method{{Name: "norm", Slot: 0, FuncIndex: 0}}},
			{Kind: TypeInterface, Name: "Shape", VTableSize: 1, Methods: []Method{{Name: "norm", Slot: 0}}},
		},
		Natives: []NativeRef{
			{Name: "console.log", ArgCount: 2},
			{Name: "console.error", ArgCount: 1, IsAsync: false},
		},
		Functions: []*Function{{
			Name: "<module>", ParamCount: 0, LocalCount: 2, MaxStack: 4,
			Code:     asm(OpPushConst, u32b(0), OpStoreLocal, u16b(0), OpRet),
			Handlers: []Handler{{StartPC: 0, EndPC: 5, HandlerPC: 0, TypeIndex: 1}},
			Lines:    []Line{{Offset: 0, Line: 1}, {Offset: 5, Line: 2}},
		}, {
			Name: "inner", LocalCount: 0,
			Upvalues: []Upvalue{{FromLocal: true, Index: 1, Cell: true}, {FromLocal: false, Index: 0}},
			Code:     asm(OpRet),
		}},
	}

	image, err := original.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	reloaded, err := Unmarshal(image)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	if reloaded.Flags != original.Flags {
		t.Errorf("flags = %d, want %d", reloaded.Flags, original.Flags)
	}
	if len(reloaded.Constants) != len(original.Constants) {
		t.Fatalf("constants: got %d, want %d", len(reloaded.Constants), len(original.Constants))
	}
	for i, c := range original.Constants {
		got := reloaded.Constants[i]
		if got.Kind != c.Kind || got.I32 != c.I32 || got.I64 != c.I64 || got.Str != c.Str {
			t.Errorf("constant %d = %+v, want %+v", i, got, c)
		}
		// NaN and Inf must survive, which is why floats are stored as bits.
		if c.Kind == ConstNumber && math.Float64bits(got.Num) != math.Float64bits(c.Num) {
			t.Errorf("constant %d = %v, want %v", i, got.Num, c.Num)
		}
	}

	if len(reloaded.Types) != 3 || reloaded.Types[1].Name != "Point" {
		t.Errorf("type table did not survive: %+v", reloaded.Types)
	}
	if reloaded.Types[1].Fields[1].Repr != ReprPtr {
		t.Error("field repr did not survive, which the garbage collector needs")
	}
	if len(reloaded.Natives) != 2 || reloaded.Natives[0].Name != "console.log" {
		t.Errorf("native table did not survive: %+v", reloaded.Natives)
	}

	inner := reloaded.Functions[1]
	if u := inner.Upvalues; len(u) != 2 || !u[0].FromLocal || !u[0].Cell || u[1].FromLocal {
		t.Errorf("upvalues did not survive: %+v", u)
	}
	f := reloaded.Functions[0]
	if len(f.Handlers) != 1 || f.Handlers[0].TypeIndex != 1 {
		t.Errorf("handlers did not survive: %+v", f.Handlers)
	}

	// Marshalling again must be byte-identical, or the format has hidden state.
	again, err := reloaded.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if string(image) != string(again) {
		t.Error("marshal is not stable across a round trip")
	}
}

func TestLineAt(t *testing.T) {
	f := &Function{Lines: []Line{{Offset: 0, Line: 10}, {Offset: 5, Line: 11}, {Offset: 9, Line: 12}}}
	for pc, want := range map[int]int{0: 10, 4: 10, 5: 11, 8: 11, 9: 12, 100: 12} {
		if got := f.LineAt(pc); got != want {
			t.Errorf("LineAt(%d) = %d, want %d", pc, got, want)
		}
	}
	// With no line table, 0 is reported rather than a guess.
	if got := (&Function{}).LineAt(0); got != 0 {
		t.Errorf("LineAt with no table = %d, want 0", got)
	}
}

// TestFormatNumberMatchesJavaScript pins the output rules, since ported code
// has to print the same thing it printed under tsc.
func TestFormatNumberMatchesJavaScript(t *testing.T) {
	cases := map[float64]string{
		0: "0", 1: "1", -1: "-1", 1.5: "1.5", -0.25: "-0.25",
		100: "100", 1e20: "100000000000000000000", 1e21: "1e+21",
		1e-6: "0.000001", 1e-7: "1e-07",
		math.Inf(1): "Infinity", math.Inf(-1): "-Infinity", math.NaN(): "NaN",
	}
	for in, want := range cases {
		if got := FormatNumber(in); got != want {
			t.Errorf("FormatNumber(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestDecodeVariableWidthInstruction(t *testing.T) {
	// A jump table's width depends on its entry count, so the decoder is the
	// one place that knows how to skip it.
	code := asm(OpSwitchI32,
		u32b(2),            // two cases
		u32b(1), u32b(100), // case 1 -> 100
		u32b(2), u32b(200), // case 2 -> 200
		u32b(300), // default
	)
	ins, err := decode(code, 0)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if ins.Size != 1+4+16+4 {
		t.Errorf("size = %d, want %d", ins.Size, 1+4+16+4)
	}
	if len(ins.Table) != 2 || ins.Table[1].Target != 200 || ins.Defalt != 300 {
		t.Errorf("table = %+v default = %d", ins.Table, ins.Defalt)
	}

	// A count that does not fit must be refused rather than read past the end.
	if _, err := decode(asm(OpSwitchI32, u32b(9999)), 0); err == nil {
		t.Error("decode accepted a jump table that does not fit")
	}
}

// The v8 fields survive a round trip: the generator flag of a function and
// the finally flag of a handler, which a version-7 reader would misparse.
func TestGeneratorFlagsAndFinallyHandlerRoundTrip(t *testing.T) {
	p := &Program{Entry: 0, Files: []string{""}, Functions: []*Function{
		{Name: "<module>", Code: []byte{byte(OpRet)}},
		{Name: "body", Gen: true, Async: true, Code: []byte{byte(OpPushNull), byte(OpPop), byte(OpEndTry), byte(OpPushNull), byte(OpRethrow)},
			MaxStack: 2, Handlers: []Handler{{StartPC: 0, EndPC: 3, HandlerPC: 3, Finally: true}}},
	}}
	b, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	q, err := Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	f := q.Functions[1]
	if !f.Gen || !f.Async || len(f.Handlers) != 1 || !f.Handlers[0].Finally {
		t.Fatalf("round trip lost a flag: %+v", f)
	}
	if !strings.Contains(q.Disassemble(), "finally") {
		t.Error("disassembly does not show the finally handler")
	}
}

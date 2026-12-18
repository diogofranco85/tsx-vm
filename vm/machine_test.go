package vm

import (
	"io"
	"math"
	"strings"
	"testing"
)

// num, i32, str build constant pool entries without the field noise.
func num(v float64) Constant { return Constant{Kind: ConstNumber, Num: v} }
func i32c(v int32) Constant  { return Constant{Kind: ConstI32, I32: v} }
func i64c(v int64) Constant  { return Constant{Kind: ConstI64, I64: v} }
func str(v string) Constant  { return Constant{Kind: ConstString, Str: v} }

func u16b(v int) []byte { return []byte{byte(v), byte(v >> 8)} }
func u32b(v int) []byte {
	return []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}
}

// asm concatenates opcodes, raw bytes and immediates into a code slice.
func asm(parts ...any) []byte {
	var out []byte
	for _, p := range parts {
		switch x := p.(type) {
		case Opcode:
			out = append(out, byte(x))
		case byte:
			out = append(out, x)
		case []byte:
			out = append(out, x...)
		case int:
			out = append(out, byte(x))
		}
	}
	return out
}

// logNative builds the native table entry console.log needs, since printing is
// a native rather than an opcode in v2.
func logTable(argc int) []NativeRef {
	return []NativeRef{{Name: "console.log", ArgCount: uint8(argc)}}
}

// callLog emits CALL_NATIVE $0 with the given argument count.
func callLog(argc int) []byte {
	return asm(OpCallNative, u32b(0), byte(argc))
}

// load builds a one-function program and runs it through Marshal/Unmarshal, so
// handwritten bytecode is validated by the real loader instead of bypassing
// it. A broken fixture then fails loudly rather than corrupting the machine.
func load(t *testing.T, consts []Constant, natives []NativeRef, fns ...*Function) *Program {
	t.Helper()
	p := &Program{Entry: 0, Constants: consts, Natives: natives, Functions: fns}
	image, err := p.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	loaded, err := Unmarshal(image)
	if err != nil {
		t.Fatalf("Unmarshal of handwritten program: %v", err)
	}
	return loaded
}

// expr builds a program that evaluates code and prints one value.
func expr(t *testing.T, consts []Constant, code []byte) *Program {
	t.Helper()
	full := append(append([]byte{}, code...), callLog(1)...)
	full = append(full, byte(OpRet))
	return load(t, consts, logTable(1),
		&Function{Name: "<module>", MaxStack: 8, Code: full})
}

// output runs a program and returns everything it printed to stdout.
func output(t *testing.T, p *Program) string {
	t.Helper()
	var out, errOut strings.Builder
	if err := Run(p, &out, &errOut); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	return out.String()
}

// runErr runs a program expected to trap and returns the message.
func runErr(t *testing.T, p *Program) string {
	t.Helper()
	var out, errOut strings.Builder
	err := Run(p, &out, &errOut)
	if err == nil {
		t.Fatal("Run should have failed")
	}
	return err.Error()
}

// TestNumberArithmetic covers the headline change from bytecode v1: `number`
// is float64, so division is true division and nothing here traps.
func TestNumberArithmetic(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"add", []Constant{num(2), num(3)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpAddNum), "5\n"},
		{"sub", []Constant{num(2), num(3)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpSubNum), "-1\n"},
		{"mul", []Constant{num(6), num(7)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpMulNum), "42\n"},

		// 7 / 2 was 3 in v1 and is 3.5 now. This single line is the reason the
		// bytecode version was bumped.
		{"div is true division", []Constant{num(7), num(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpDivNum), "3.5\n"},
		{"div with an integral result drops the point", []Constant{num(4), num(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpDivNum), "2\n"},
		{"negative div", []Constant{num(-7), num(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpDivNum), "-3.5\n"},

		// % is JavaScript's remainder: truncated, with the dividend's sign,
		// and defined for non-integers.
		{"rem keeps the dividend sign", []Constant{num(-7), num(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpRemNum), "-1\n"},
		{"rem on a fraction", []Constant{num(7.5), num(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpRemNum), "1.5\n"},

		{"pow", []Constant{num(2), num(10)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpPowNum), "1024\n"},
		{"neg", []Constant{num(5)},
			asm(OpPushConst, u32b(0), OpNegNum), "-5\n"},
		{"concat", []Constant{str("ab"), str("cd")},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpConcatStr), "abcd\n"},
	}

	for _, c := range cases {
		if got := output(t, expr(t, c.consts, c.code)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestNumberDivisionNeverTraps: IEEE-754 has infinities and NaN instead of a
// division fault, and `number` must not pretend otherwise.
func TestNumberDivisionNeverTraps(t *testing.T) {
	cases := []struct {
		a, b float64
		want string
	}{
		{1, 0, "Infinity\n"},
		{-1, 0, "-Infinity\n"},
		{0, 0, "NaN\n"},
	}
	for _, c := range cases {
		p := expr(t, []Constant{num(c.a), num(c.b)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpDivNum))
		if got := output(t, p); got != c.want {
			t.Errorf("%v / %v gave %q, want %q", c.a, c.b, got, c.want)
		}
	}
}

// TestIntegerArithmetic covers the opt-in integer types, which keep the v1
// semantics: wrap on overflow, trap on division by zero.
func TestIntegerArithmetic(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"i32 add", []Constant{i32c(2), i32c(3)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpAddI32), "5\n"},
		{"i32 div truncates", []Constant{i32c(7), i32c(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpDivI32), "3\n"},
		{"i32 div truncates toward zero", []Constant{i32c(-7), i32c(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpDivI32), "-3\n"},
		{"i32 rem", []Constant{i32c(-7), i32c(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpRemI32), "-1\n"},
		{"i64 mul", []Constant{i64c(1 << 40), i64c(3)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpMulI64), "3298534883328\n"},
		{"i64 keeps precision past 2^53", []Constant{i64c(9007199254740993)},
			asm(OpPushConst, u32b(0)), "9007199254740993\n"},
	}
	for _, c := range cases {
		if got := output(t, expr(t, c.consts, c.code)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestIntegerWraps(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"i32 overflow", []Constant{i32c(math.MaxInt32), i32c(1)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpAddI32), "-2147483648\n"},
		{"i64 overflow", []Constant{i64c(math.MaxInt64), i64c(1)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpAddI64), "-9223372036854775808\n"},

		// MIN / -1 faults in hardware and panics in plain Go, so the
		// interpreter special-cases it to keep the documented wrap rule.
		{"i32 MIN / -1 wraps", []Constant{i32c(math.MinInt32), i32c(-1)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpDivI32), "-2147483648\n"},
		{"i64 MIN / -1 wraps", []Constant{i64c(math.MinInt64), i64c(-1)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpDivI64), "-9223372036854775808\n"},
		{"i32 MIN % -1 is zero", []Constant{i32c(math.MinInt32), i32c(-1)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpRemI32), "0\n"},
	}
	for _, c := range cases {
		if got := output(t, expr(t, c.consts, c.code)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestIntegerDivisionByZeroTraps(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		op     Opcode
		want   string
	}{
		{"i32 div", []Constant{i32c(1), i32c(0)}, OpDivI32, "integer division by zero"},
		{"i32 rem", []Constant{i32c(1), i32c(0)}, OpRemI32, "integer remainder by zero"},
		{"i64 div", []Constant{i64c(1), i64c(0)}, OpDivI64, "integer division by zero"},
		{"i64 rem", []Constant{i64c(1), i64c(0)}, OpRemI64, "integer remainder by zero"},
	}
	for _, c := range cases {
		p := load(t, c.consts, logTable(1), &Function{
			Name: "<module>", MaxStack: 4,
			Code: append(asm(OpPushConst, u32b(0), OpPushConst, u32b(1), c.op),
				append(callLog(1), byte(OpRet))...),
			Lines: []Line{{Offset: 0, Line: 7}},
		})
		msg := runErr(t, p)
		if !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q does not mention %q", c.name, msg, c.want)
		}
		// A trap without a source line is nearly useless, which is the whole
		// reason the line table exists.
		if !strings.Contains(msg, "at <module> (line 7)") {
			t.Errorf("%s: trace is missing the source line: %q", c.name, msg)
		}
	}
}

func TestConversionsTrapWhenLossy(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"non-integral to i32", []Constant{num(1.5)},
			asm(OpPushConst, u32b(0), OpNumToI32), "not an integer in range"},
		{"out of range to i32", []Constant{num(1e18)},
			asm(OpPushConst, u32b(0), OpNumToI32), "not an integer in range"},
		{"NaN to i32", []Constant{num(math.NaN())},
			asm(OpPushConst, u32b(0), OpNumToI32), "not an integer in range"},
		{"i64 too large for i32", []Constant{i64c(1 << 40)},
			asm(OpPushConst, u32b(0), OpI64ToI32), "out of range"},
	}
	for _, c := range cases {
		p := load(t, c.consts, logTable(1), &Function{
			Name: "<module>", MaxStack: 4,
			Code: append(append([]byte{}, c.code...), append(callLog(1), byte(OpRet))...),
		})
		if msg := runErr(t, p); !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q does not mention %q", c.name, msg, c.want)
		}
	}
}

func TestConversionsThatSucceed(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"integral number to i32", []Constant{num(42)},
			asm(OpPushConst, u32b(0), OpNumToI32), "42\n"},
		{"i32 to number", []Constant{i32c(-7)},
			asm(OpPushConst, u32b(0), OpI32ToNum), "-7\n"},
		{"i32 widens to i64", []Constant{i32c(5)},
			asm(OpPushConst, u32b(0), OpI32ToI64), "5\n"},
		{"number to string", []Constant{num(1.5)},
			asm(OpPushConst, u32b(0), OpToStr), "1.5\n"},
	}
	for _, c := range cases {
		if got := output(t, expr(t, c.consts, c.code)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestComparisonsAndLogic(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"lt number", []Constant{num(1), num(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpLtNum), "true\n"},
		{"gt number", []Constant{num(1), num(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpGtNum), "false\n"},
		{"ge number on equals", []Constant{num(2), num(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpGeNum), "true\n"},
		{"NaN is not equal to itself", []Constant{num(math.NaN())},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(0), OpEqNum), "false\n"},
		{"eq string", []Constant{str("a")},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(0), OpEqStr), "true\n"},
		{"ne bool", nil, asm(OpPushTrue, OpPushFalse, OpNeBool), "true\n"},
		{"not", nil, asm(OpPushTrue, OpNot), "false\n"},
		{"i32 lt", []Constant{i32c(1), i32c(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpLtI32), "true\n"},
	}
	for _, c := range cases {
		if got := output(t, expr(t, c.consts, c.code)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestNullComparison: EQ_NULL takes one operand, because testing against null
// is the most frequent comparison in a language with no `undefined`.
func TestNullComparison(t *testing.T) {
	cases := []struct {
		name string
		code []byte
		want string
	}{
		{"null is null", asm(OpPushNull, OpEqNull), "true\n"},
		{"a value is not null", asm(OpPushTrue, OpEqNull), "false\n"},
		{"ne null on null", asm(OpPushNull, OpNeNull), "false\n"},
		{"ne null on a value", asm(OpPushTrue, OpNeNull), "true\n"},
		{"null prints as null", asm(OpPushNull), "null\n"},
	}
	for _, c := range cases {
		if got := output(t, expr(t, nil, c.code)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestBitwise(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"and", []Constant{i32c(0b1100), i32c(0b1010)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpBitAnd), "8\n"},
		{"or", []Constant{i32c(0b1100), i32c(0b1010)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpBitOr), "14\n"},
		{"xor", []Constant{i32c(0b1100), i32c(0b1010)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpBitXor), "6\n"},
		{"not", []Constant{i32c(0)}, asm(OpPushConst, u32b(0), OpBitNot), "-1\n"},
		{"shl", []Constant{i32c(1), i32c(4)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpShl), "16\n"},
		{"shr is arithmetic", []Constant{i32c(-16), i32c(2)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpShr), "-4\n"},
		{"ushr is logical", []Constant{i32c(-16), i32c(28)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpUshr), "15\n"},
		// A shift count is masked to the operand width, as in JavaScript.
		{"shift count wraps", []Constant{i32c(1), i32c(33)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpShl), "2\n"},
		{"i64 shl", []Constant{i64c(1), i64c(40)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpShl), "1099511627776\n"},
		// number follows JavaScript: ToInt32 operands, an unsigned >>> result.
		{"number and", []Constant{num(2*4294967296 + 5), num(-1)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpBitAnd), "5\n"},
		{"number not", []Constant{num(5)}, asm(OpPushConst, u32b(0), OpBitNot), "-6\n"},
		{"number nan is 0", []Constant{num(math.NaN()), num(7)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpBitOr), "7\n"},
		{"number ushr", []Constant{num(-1), num(0)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpUshr), "4294967295\n"},
		{"number shl count 33", []Constant{num(1), num(33)},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpShl), "2\n"},
		{"bigint negative and", []Constant{bigc("-5"), bigc("3")},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpBitAnd), "3n\n"},
		{"bigint shl by a negative count", []Constant{bigc("-9"), bigc("-1")},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpShl), "-5n\n"},
		{"bigint shr floors", []Constant{bigc("-5"), bigc("1")},
			asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpShr), "-3n\n"},
		{"bigint not", []Constant{bigc("5")}, asm(OpPushConst, u32b(0), OpBitNot), "-6n\n"},
	}
	for _, c := range cases {
		if got := output(t, expr(t, c.consts, c.code)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestStackOpcodes(t *testing.T) {
	// DUP and SWAP exist for the later stages; checking them now keeps them
	// honest before anything depends on them.
	p := load(t, []Constant{num(1), num(2)}, logTable(2), &Function{
		Name: "<module>", MaxStack: 8,
		Code: append(asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpSwap),
			append(callLog(2), byte(OpRet))...),
	})
	if got := output(t, p); got != "2 1\n" {
		t.Errorf("SWAP gave %q, want %q", got, "2 1\n")
	}

	p = load(t, []Constant{num(7)}, logTable(2), &Function{
		Name: "<module>", MaxStack: 8,
		Code: append(asm(OpPushConst, u32b(0), OpDup),
			append(callLog(2), byte(OpRet))...),
	})
	if got := output(t, p); got != "7 7\n" {
		t.Errorf("DUP gave %q", got)
	}
}

func TestShorthandConstants(t *testing.T) {
	// PUSH_I32_0 and PUSH_I32_1 save a constant pool entry for the two
	// commonest values.
	if got := output(t, expr(t, nil, asm(OpPushI32_0))); got != "0\n" {
		t.Errorf("PUSH_I32_0 gave %q", got)
	}
	if got := output(t, expr(t, nil, asm(OpPushI32_1))); got != "1\n" {
		t.Errorf("PUSH_I32_1 gave %q", got)
	}
}

func TestLocalsRoundTrip(t *testing.T) {
	p := load(t, []Constant{num(42)}, logTable(1), &Function{
		Name: "<module>", LocalCount: 1, MaxStack: 4,
		Code: append(asm(OpPushConst, u32b(0), OpStoreLocal, u16b(0), OpLoadLocal, u16b(0)),
			append(callLog(1), byte(OpRet))...),
	})
	if got := output(t, p); got != "42\n" {
		t.Errorf("got %q, want 42", got)
	}
}

func TestJumps(t *testing.T) {
	// if (false) log(1); log(2);
	code := asm(
		OpPushFalse,             // 0
		OpJumpIfFalse, u32b(18), // 1..5   -> skip the first log
		OpPushConst, u32b(0), // 6..10
		OpCallNative, u32b(0), byte(1), // 11..16
		OpHalt,               // 17
		OpPushConst, u32b(1), // 18..22
		OpCallNative, u32b(0), byte(1), // 23..28
		OpRet, // 29
	)
	p := load(t, []Constant{num(1), num(2)}, logTable(1),
		&Function{Name: "<module>", MaxStack: 4, Code: code})
	if got := output(t, p); got != "2\n" {
		t.Errorf("got %q, want only the second log", got)
	}
}

func TestNullJumps(t *testing.T) {
	// JUMP_IF_NULL is what makes `?.` and `??` one instruction each.
	code := asm(
		OpPushNull,             // 0
		OpJumpIfNull, u32b(18), // 1..5   -> the "was null" branch
		OpPushConst, u32b(0), // 6..10
		OpCallNative, u32b(0), byte(1), // 11..16
		OpHalt,               // 17
		OpPushConst, u32b(1), // 18..22
		OpCallNative, u32b(0), byte(1), // 23..28
		OpRet, // 29
	)
	p := load(t, []Constant{str("not null"), str("was null")}, logTable(1),
		&Function{Name: "<module>", MaxStack: 4, Code: code})
	if got := output(t, p); got != "was null\n" {
		t.Errorf("got %q", got)
	}
}

func TestCallsAndReturns(t *testing.T) {
	// function twice(n) { return n + n }  <module> { log(twice(21)) }
	twice := &Function{Name: "twice", ParamCount: 1, LocalCount: 1, MaxStack: 4,
		Code: asm(OpLoadLocal, u16b(0), OpLoadLocal, u16b(0), OpAddNum, OpRetVal)}
	module := &Function{Name: "<module>", MaxStack: 4,
		Code: append(asm(OpPushConst, u32b(0), OpCall, u32b(1), byte(1)),
			append(callLog(1), byte(OpRet))...)}

	p := load(t, []Constant{num(21)}, logTable(1), module, twice)
	if got := output(t, p); got != "42\n" {
		t.Errorf("got %q, want 42", got)
	}
}

func TestVoidReturnLeavesNoValue(t *testing.T) {
	noop := &Function{Name: "noop", Code: asm(OpRet)}
	module := &Function{Name: "<module>", MaxStack: 4,
		Code: append(asm(OpCall, u32b(1), byte(0), OpPushConst, u32b(0)),
			append(callLog(1), byte(OpRet))...)}
	p := load(t, []Constant{num(9)}, logTable(1), module, noop)
	if got := output(t, p); got != "9\n" {
		t.Errorf("got %q, want 9", got)
	}
}

// TestDeepRecursionDoesNotUseTheHostStack: the interpreter loop is
// non-recursive and frames live on the VM heap, so a deep call chain is bound
// by MaxFrames rather than by Go's stack.
func TestDeepRecursionDoesNotUseTheHostStack(t *testing.T) {
	// function down(n) { if (n === 0) return 0; return down(n - 1) }
	down := &Function{Name: "down", ParamCount: 1, LocalCount: 1, MaxStack: 6,
		Code: asm(
			OpLoadLocal, u16b(0), // 0..2
			OpPushI32_0,             // 3
			OpEqI32,                 // 4
			OpJumpIfFalse, u32b(12), // 5..9   -> the recursive branch
			OpPushI32_0,          // 10
			OpRetVal,             // 11
			OpLoadLocal, u16b(0), // 12..14
			OpPushI32_1,              // 15
			OpSubI32,                 // 16
			OpCall, u32b(1), byte(1), // 17..22
			OpRetVal, // 23
		)}

	module := &Function{Name: "<module>", MaxStack: 4,
		Code: append(asm(OpPushConst, u32b(0), OpCall, u32b(1), byte(1)),
			append(callLog(1), byte(OpRet))...)}

	// 5000 frames is far past any Go stack frame budget for a recursive
	// interpreter, and still under MaxFrames.
	p := load(t, []Constant{i32c(5000)}, logTable(1), module, down)
	if got := output(t, p); got != "0\n" {
		t.Errorf("deep recursion gave %q", got)
	}
}

func TestCallStackOverflowIsReported(t *testing.T) {
	loop := &Function{Name: "loop", Code: asm(OpCall, u32b(0), byte(0), OpRet),
		Lines: []Line{{Offset: 0, Line: 3}}}
	p := load(t, nil, nil, loop)

	msg := runErr(t, p)
	if !strings.Contains(msg, "call stack overflow") {
		t.Errorf("got %q, want a stack overflow error", msg)
	}
	if !strings.Contains(msg, "at loop (line 3)") {
		t.Errorf("trace is missing frames: %q", msg)
	}
}

func TestStackTraceListsFramesInnermostFirst(t *testing.T) {
	// <module> -> middle -> boom, where boom divides an i32 by zero.
	boom := &Function{Name: "boom", MaxStack: 4,
		Code:  asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpDivI32, OpRetVal),
		Lines: []Line{{Offset: 0, Line: 30}}}
	middle := &Function{Name: "middle", MaxStack: 4,
		Code:  asm(OpCall, u32b(1), byte(0), OpRetVal),
		Lines: []Line{{Offset: 0, Line: 20}}}
	module := &Function{Name: "<module>", MaxStack: 4,
		Code: append(asm(OpCall, u32b(2), byte(0)),
			append(callLog(1), byte(OpRet))...),
		Lines: []Line{{Offset: 0, Line: 10}}}

	p := &Program{Entry: 0,
		Constants: []Constant{i32c(1), i32c(0)},
		Natives:   logTable(1),
		Functions: []*Function{module, boom, middle}}
	image, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Unmarshal(image)
	if err != nil {
		t.Fatal(err)
	}

	msg := runErr(t, loaded)
	want := []string{"at boom (line 30)", "at middle (line 20)", "at <module> (line 10)"}
	prev := -1
	for _, frame := range want {
		at := strings.Index(msg, frame)
		if at < 0 {
			t.Fatalf("trace %q is missing %q", msg, frame)
		}
		if at < prev {
			t.Errorf("trace frames are out of order:\n%s", msg)
		}
		prev = at
	}
}

func TestConsoleErrorGoesToStderr(t *testing.T) {
	p := load(t, []Constant{str("to stdout"), str("to stderr")},
		[]NativeRef{{Name: "console.log", ArgCount: 1}, {Name: "console.error", ArgCount: 1}},
		&Function{Name: "<module>", MaxStack: 4,
			Code: asm(
				OpPushConst, u32b(0), OpCallNative, u32b(0), byte(1),
				OpPushConst, u32b(1), OpCallNative, u32b(1), byte(1),
				OpRet,
			)})

	var out, errOut strings.Builder
	if err := Run(p, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if out.String() != "to stdout\n" {
		t.Errorf("stdout = %q", out.String())
	}
	if errOut.String() != "to stderr\n" {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestOutputBeforeATrapIsNotLost(t *testing.T) {
	// A buffered writer must still be flushed when the program faults, or the
	// output that explains the fault disappears.
	p := load(t, []Constant{str("before"), i32c(1), i32c(0)}, logTable(1),
		&Function{Name: "<module>", MaxStack: 4,
			Code: asm(
				OpPushConst, u32b(0), OpCallNative, u32b(0), byte(1),
				OpPushConst, u32b(1), OpPushConst, u32b(2), OpDivI32,
				OpRet,
			)})

	var out, errOut strings.Builder
	if err := Run(p, &out, &errOut); err == nil {
		t.Fatal("expected a trap")
	}
	if out.String() != "before\n" {
		t.Errorf("stdout = %q, want the output produced before the trap", out.String())
	}
}

func TestUnknownNativeIsRejectedAtLoad(t *testing.T) {
	// Resolving natives at load time means a missing one fails before any code
	// runs, instead of halfway through a program.
	p := load(t, nil, []NativeRef{{Name: "fs.readFile", ArgCount: 1}},
		&Function{Name: "<module>", Code: asm(OpRet)})

	var out, errOut strings.Builder
	err := Run(p, &out, &errOut)
	if err == nil {
		t.Fatal("expected a load failure for an unprovided native")
	}
	if !strings.Contains(err.Error(), "fs.readFile") {
		t.Errorf("error does not name the native: %v", err)
	}
}

func TestHaltStopsExecution(t *testing.T) {
	p := load(t, []Constant{num(1)}, logTable(1), &Function{
		Name: "<module>", MaxStack: 4,
		Code: append(asm(OpHalt, OpPushConst, u32b(0)), append(callLog(1), byte(OpRet))...),
	})
	if got := output(t, p); got != "" {
		t.Errorf("got %q, want no output after HALT", got)
	}
}

// TestGlobalsPersistAcrossCalls: a global outlives the frame that wrote it,
// which is the whole difference from a local.
func TestGlobalsPersistAcrossCalls(t *testing.T) {
	set := &Function{Name: "set", MaxStack: 1,
		Code: asm(OpPushConst, u32b(0), OpStoreGlobal, u32b(0), OpRet)}
	entry := &Function{Name: "<module>", MaxStack: 2, Code: asm(
		OpPushNull, OpStoreGlobal, u32b(0),
		OpLoadGlobal, u32b(0), callLog(1),
		OpCall, u32b(1), byte(0),
		OpLoadGlobal, u32b(0), callLog(1),
		OpRet)}
	p := &Program{Entry: 0, Globals: []string{"g"}, Constants: []Constant{num(7)},
		Natives: logTable(1), Functions: []*Function{entry, set}}
	image, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Unmarshal(image)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := Run(loaded, &out, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "null\n7\n" {
		t.Errorf("got %q, want %q", out.String(), "null\n7\n")
	}
}

func TestGlobalIndexIsValidated(t *testing.T) {
	p := &Program{Entry: 0, Globals: []string{"g"}, Functions: []*Function{{Name: "<module>",
		MaxStack: 1, Code: asm(OpLoadGlobal, u32b(1), OpPop, OpRet)}}}
	image, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Unmarshal(image); err == nil || !strings.Contains(err.Error(), "global index 1 out of range") {
		t.Errorf("got %v, want a global index error", err)
	}
}

// TestGlobalReadBeforeDeclarationTraps: reading a global before its
// declaration ran is JavaScript's temporal dead zone. Reading null instead
// would hand a `number` slot a null and break the typed bytecode.
func TestGlobalReadBeforeDeclarationTraps(t *testing.T) {
	p := &Program{Entry: 0, Globals: []string{"g"}, Natives: logTable(1),
		Functions: []*Function{{Name: "<module>", MaxStack: 1,
			Code: asm(OpLoadGlobal, u32b(0), callLog(1), OpRet)}}}
	image, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if p, err = Unmarshal(image); err != nil {
		t.Fatal(err)
	}
	err = Run(p, &strings.Builder{}, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), `cannot access "g" before its declaration runs`) {
		t.Errorf("got %v, want a TDZ trap", err)
	}
}

// TestFreshLocalsStartNull: locals live on the fiber stack, so a slot a
// previous call wrote must not leak into the next call's fresh locals.
func TestFreshLocalsStartNull(t *testing.T) {
	module := &Function{Name: "<module>", MaxStack: 2, Code: asm(
		OpCall, u32b(1), byte(0),
		OpCall, u32b(2), byte(0), callLog(1), OpRet)}
	leak := &Function{Name: "leak", LocalCount: 2, MaxStack: 1,
		Code: asm(OpPushConst, u32b(0), OpStoreLocal, u16b(1), OpRet)}
	read := &Function{Name: "read", LocalCount: 2, MaxStack: 1,
		Code: asm(OpLoadLocal, u16b(1), OpRetVal)}
	p := load(t, []Constant{num(7)}, logTable(1), module, leak, read)
	if got := output(t, p); got != "null\n" {
		t.Errorf("got %q, want %q", got, "null\n")
	}
}

// TestCallClosureRestoresStackDepth: CALL_CLOSURE drops the closure slot
// under the arguments on return, so repeated calls do not grow the stack.
func TestCallClosureRestoresStackDepth(t *testing.T) {
	var code []byte
	for i := 0; i < 50; i++ {
		code = append(code, asm(OpMakeClosure, u32b(1), OpPushConst, u32b(0), OpCallClosure, byte(1), OpPop)...)
	}
	code = append(code, asm(OpPushConst, u32b(1), callLog(1), OpRet)...)
	module := &Function{Name: "<module>", MaxStack: 2, Code: code}
	id := &Function{Name: "id", ParamCount: 1, LocalCount: 1, MaxStack: 1,
		Code: asm(OpLoadLocal, u16b(0), OpRetVal)}
	p := load(t, []Constant{num(1), num(9)}, logTable(1), module, id)
	m, err := New(p, &strings.Builder{}, &strings.Builder{})
	if err != nil {
		t.Fatal(err)
	}
	// The fiber's stack is gone once <module> returns, so measure the depth
	// from inside the final console.log: only its one argument is left.
	sp := -1
	m.natives[0].fn = func(m *Machine, _ []Value) (Value, error) {
		sp = m.sp
		return Null, nil
	}
	if err := m.Run(); err != nil {
		t.Fatal(err)
	}
	if sp != 1 {
		t.Errorf("sp is %d at the final console.log, want 1", sp)
	}
}

// TestCompactSurvivesEmpty: a number[] popped to empty keeps the compact
// form, so a later push still stores an unboxed float64. The array lives in
// global 0 so the test can inspect it after Run.
func TestCompactSurvivesEmpty(t *testing.T) {
	code := asm(pushAll(0), OpArrayLit, byte(ReprNumber), u32b(1), OpStoreGlobal, u32b(0),
		OpLoadGlobal, u32b(0), OpCallNative, u32b(0), byte(1), OpPop, // pop to empty
		OpLoadGlobal, u32b(0), pushAll(1), OpArrayPush, OpPop,
		OpLoadGlobal, u32b(0), OpCallNative, u32b(1), byte(1), OpRet)
	p := &Program{Entry: 0, Constants: []Constant{num(1), num(7)}, Globals: []string{"xs"},
		Natives:   []NativeRef{{Name: "Array.pop", ArgCount: 1}, {Name: "console.log", ArgCount: 1}},
		Functions: []*Function{{Name: "<module>", MaxStack: 8, Code: code}}}
	image, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if p, err = Unmarshal(image); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	m, err := New(p, &out, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Run(); err != nil {
		t.Fatal(err)
	}
	m.out.Flush()
	if got := out.String(); got != "[ 7 ]\n" {
		t.Errorf("got %q, want %q", got, "[ 7 ]\n")
	}
	if a := asArr(m.globals[0]); !a.compact() || a.Elems != nil {
		t.Error("the array lost its compact form")
	}
}

// A typed read of the wrong kind (only a bug can cause it) ends the program
// with an internal TypeError, never a host panic.
func TestWrongKindReadIsATrapNotAPanic(t *testing.T) {
	p := expr(t, []Constant{str("a"), num(1)},
		asm(OpPushConst, u32b(0), OpPushConst, u32b(1), OpAddNum))
	msg := runErr(t, p)
	if !strings.Contains(msg, "internal: Num read on Str") || !strings.Contains(msg, "at <module>") {
		t.Fatalf("got %q", msg)
	}
}

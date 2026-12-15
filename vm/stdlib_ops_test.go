package vm

import (
	"math"
	"math/big"
	"strings"
	"testing"
)

func bigc(s string) Constant { return Constant{Kind: ConstBigint, Str: s} }

// pushAll emits PUSH_CONST for each constant index in order.
func pushAll(idx ...int) []byte {
	var out []byte
	for _, i := range idx {
		out = append(out, asm(OpPushConst, u32b(i))...)
	}
	return out
}

func TestBigintOpcodes(t *testing.T) {
	big40 := "1099511627776" // 2^40
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"add exact past 2^64", []Constant{bigc("18446744073709551615"), bigc("1")},
			append(pushAll(0, 1), byte(OpAddBig)), "18446744073709551616n\n"},
		{"sub", []Constant{bigc("1"), bigc("3")}, append(pushAll(0, 1), byte(OpSubBig)), "-2n\n"},
		{"mul", []Constant{bigc(big40), bigc(big40)}, append(pushAll(0, 1), byte(OpMulBig)),
			"1208925819614629174706176n\n"},
		{"div truncates toward zero", []Constant{bigc("-7"), bigc("2")},
			append(pushAll(0, 1), byte(OpDivBig)), "-3n\n"},
		{"rem takes the dividend's sign", []Constant{bigc("-7"), bigc("2")},
			append(pushAll(0, 1), byte(OpRemBig)), "-1n\n"},
		{"rem with a negative divisor", []Constant{bigc("7"), bigc("-2")},
			append(pushAll(0, 1), byte(OpRemBig)), "1n\n"},
		{"pow", []Constant{bigc("2"), bigc("100")}, append(pushAll(0, 1), byte(OpPowBig)),
			"1267650600228229401496703205376n\n"},
		{"pow zero", []Constant{bigc("0"), bigc("0")}, append(pushAll(0, 1), byte(OpPowBig)), "1n\n"},
		{"neg", []Constant{bigc("5")}, append(pushAll(0), byte(OpNegBig)), "-5n\n"},
		{"eq", []Constant{bigc("5"), bigc("5")}, append(pushAll(0, 1), byte(OpEqBig)), "true\n"},
		{"ne", []Constant{bigc("5"), bigc("6")}, append(pushAll(0, 1), byte(OpNeBig)), "true\n"},
		{"lt", []Constant{bigc("-10"), bigc("2")}, append(pushAll(0, 1), byte(OpLtBig)), "true\n"},
		{"le on equals", []Constant{bigc("2"), bigc("2")}, append(pushAll(0, 1), byte(OpLeBig)), "true\n"},
		{"le false", []Constant{bigc("3"), bigc("2")}, append(pushAll(0, 1), byte(OpLeBig)), "false\n"},
	}
	for _, c := range cases {
		if got := output(t, expr(t, c.consts, c.code)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestBigintResultsAreFresh: a bigint is never mutated, so an operation must
// not write into its operand, which a constant shares with every execution.
func TestBigintResultsAreFresh(t *testing.T) {
	p := expr(t, []Constant{bigc("5")},
		asm(pushAll(0), OpNegBig, OpPop, pushAll(0), OpNegBig, OpNegBig))
	if got := output(t, p); got != "5n\n" {
		t.Errorf("got %q", got)
	}
}

// trapAt runs code on line 7 and checks the trap message and its position.
func trapAt(t *testing.T, name string, consts []Constant, natives []NativeRef, code []byte, want string) {
	t.Helper()
	p := load(t, consts, natives, &Function{Name: "<module>", MaxStack: 8,
		Code:  append(append([]byte{}, code...), byte(OpRet)),
		Lines: []Line{{Offset: 0, Line: 7}}})
	msg := runErr(t, p)
	if !strings.HasPrefix(msg, "runtime error: "+want+"\n") {
		t.Errorf("%s: message %q, want %q", name, msg, want)
	}
	if !strings.Contains(msg, "at <module> (line 7)") {
		t.Errorf("%s: trace is missing the source line: %q", name, msg)
	}
}

func TestStdlibOpcodeTraps(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"div by zero", []Constant{bigc("1"), bigc("0")},
			append(pushAll(0, 1), byte(OpDivBig)), "bigint division by zero"},
		{"rem by zero", []Constant{bigc("1"), bigc("0")},
			append(pushAll(0, 1), byte(OpRemBig)), "bigint division by zero"},
		{"negative exponent", []Constant{bigc("2"), bigc("-1")},
			append(pushAll(0, 1), byte(OpPowBig)), "bigint exponent must be non-negative"},
		{"fraction to bigint", []Constant{num(1.5)},
			append(pushAll(0), byte(OpToBig)), "cannot convert 1.5 to bigint: it is not an integer"},
		{"NaN to bigint", []Constant{num(math.NaN())},
			append(pushAll(0), byte(OpToBig)), "cannot convert NaN to bigint: it is not an integer"},
		{"Infinity to bigint", []Constant{num(math.Inf(1))},
			append(pushAll(0), byte(OpToBig)), "cannot convert Infinity to bigint: it is not an integer"},
		{"bigint too large for i64", []Constant{bigc("9223372036854775808")},
			append(pushAll(0), byte(OpBigToI64)), "cannot convert 9223372036854775808n to i64: out of range"},
		{"negative array length", []Constant{num(-1)},
			append(pushAll(0), byte(OpNewArray), byte(ReprValue)), "invalid array length -1"},
		{"fractional array length", []Constant{num(2.5)},
			append(pushAll(0), byte(OpNewArray), byte(ReprValue)), "invalid array length 2.5"},
		{"get with a fraction", []Constant{num(1), num(1.5)},
			asm(pushAll(0), OpArrayLit, byte(ReprValue), u32b(1), pushAll(1), OpArrayGet),
			"index 1.5 is not an integer"},
		{"get past the end", []Constant{num(1), num(3)},
			asm(pushAll(0, 0, 0), OpArrayLit, byte(ReprValue), u32b(3), pushAll(1), OpArrayGet),
			"index 3 is out of range for an array of length 3"},
		{"get negative", []Constant{num(1), num(-1)},
			asm(pushAll(0), OpArrayLit, byte(ReprValue), u32b(1), pushAll(1), OpArrayGet),
			"index -1 is out of range for an array of length 1"},
		{"get NaN", []Constant{num(1), num(math.NaN())},
			asm(pushAll(0), OpArrayLit, byte(ReprValue), u32b(1), pushAll(1), OpArrayGet),
			"index NaN is not an integer"},
		{"set past the end never grows", []Constant{num(1)},
			asm(pushAll(0), OpArrayLit, byte(ReprValue), u32b(1), pushAll(0, 0), OpArraySet),
			"index 1 is out of range for an array of length 1"},
		{"set with a fraction", []Constant{num(1), num(0.5)},
			asm(pushAll(0), OpArrayLit, byte(ReprValue), u32b(1), pushAll(1, 0), OpArraySet),
			"index 0.5 is not an integer"},
		{"num get with a fraction", []Constant{num(1), num(1.5)},
			asm(pushAll(0), OpArrayLit, byte(ReprNumber), u32b(1), pushAll(1), OpArrayGet),
			"index 1.5 is not an integer"},
		{"num set out of range", []Constant{num(1), num(3)},
			asm(pushAll(0, 0, 0), OpArrayLit, byte(ReprNumber), u32b(3), pushAll(1, 0), OpArraySet),
			"index 3 is out of range for an array of length 3"},
		{"string in a num literal", []Constant{str("a")},
			asm(pushAll(0), OpArrayLit, byte(ReprNumber), u32b(1)),
			"cannot store string in a number[]"},
		{"string pushed onto a num array", []Constant{num(1), str("a")},
			asm(pushAll(0), OpArrayLit, byte(ReprNumber), u32b(1), pushAll(1), OpArrayPush),
			"cannot store string in a number[]"},
	}
	for _, c := range cases {
		trapAt(t, c.name, c.consts, nil, c.code, c.want)
	}
}

func TestConversionOpcodes(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"number to bigint", []Constant{num(-42)}, append(pushAll(0), byte(OpToBig)), "-42n\n"},
		{"2^60 to bigint is exact", []Constant{num(1 << 60)}, append(pushAll(0), byte(OpToBig)),
			"1152921504606846976n\n"},
		{"-0 to bigint", []Constant{num(math.Copysign(0, -1))}, append(pushAll(0), byte(OpToBig)), "0n\n"},
		{"i32 to bigint", []Constant{i32c(-7)}, append(pushAll(0), byte(OpToBig)), "-7n\n"},
		{"i64 to bigint", []Constant{i64c(math.MaxInt64)}, append(pushAll(0), byte(OpToBig)),
			"9223372036854775807n\n"},
		{"bigint to i64", []Constant{bigc("-9223372036854775808")}, append(pushAll(0), byte(OpBigToI64)),
			"-9223372036854775808\n"},
		{"bigint to string has no n", []Constant{bigc("10")}, append(pushAll(0), byte(OpToStr)), "10\n"},
		{"-0 to string", []Constant{num(math.Copysign(0, -1))}, append(pushAll(0), byte(OpToStr)), "0\n"},
		{"null to string", nil, asm(OpPushNull, OpToStr), "null\n"},
		{"boolean to string", nil, asm(OpPushFalse, OpToStr), "false\n"},
		{"i64 to string", []Constant{i64c(1 << 40)}, append(pushAll(0), byte(OpToStr)), "1099511627776\n"},
	}
	for _, c := range cases {
		if got := output(t, expr(t, c.consts, c.code)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestLtStrUsesUTF16Order(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"a", "b", true},
		{"b", "a", false},
		{"a", "a", false},
		{"", "a", true},
		{"ab", "abc", true},
		{"B", "a", true}, // code units, not locale
		{"é", "z", false},
		{"e", "é", true},
		// U+FF61 is above the surrogates, so in UTF-16 it sorts after 😀
		// (0xD83D 0xDE00), while in UTF-8 byte order it would sort before.
		{"😀", "\uff61", true},
		{"\uff61", "😀", false},
		{"x😀", "x\uff61", true},
		{"😀", "😁", true},
	}
	for _, c := range cases {
		p := expr(t, []Constant{str(c.a), str(c.b)}, append(pushAll(0, 1), byte(OpLtStr)))
		want := "false\n"
		if c.want {
			want = "true\n"
		}
		if got := output(t, p); got != want {
			t.Errorf("%q < %q: got %q, want %q", c.a, c.b, got, want)
		}
	}
}

func TestArrayOpcodes(t *testing.T) {
	cases := []struct {
		name   string
		consts []Constant
		code   []byte
		want   string
	}{
		{"literal", []Constant{num(1), str("a")},
			asm(pushAll(0, 1), OpPushNull, OpArrayLit, byte(ReprPtr), u32b(3)), "[ 1, 'a', null ]\n"},
		{"empty literal", nil, asm(OpArrayLit, byte(ReprPtr), u32b(0)), "[]\n"},
		{"new array is null-filled", []Constant{num(2)},
			asm(pushAll(0), OpNewArray, byte(ReprPtr)), "[ null, null ]\n"},
		{"len", []Constant{num(7)},
			asm(pushAll(0, 0), OpArrayLit, byte(ReprValue), u32b(2), OpArrayLen), "2\n"},
		{"get", []Constant{num(10), num(20), num(1)},
			asm(pushAll(0, 1), OpArrayLit, byte(ReprValue), u32b(2), pushAll(2), OpArrayGet), "20\n"},
		{"set then get", []Constant{num(10), num(0), num(99)},
			asm(pushAll(0), OpArrayLit, byte(ReprValue), u32b(1), OpDup, pushAll(1, 2), OpArraySet,
				pushAll(1), OpArrayGet), "99\n"},
		{"push returns the new length", []Constant{num(10)},
			asm(pushAll(0), OpArrayLit, byte(ReprValue), u32b(1), pushAll(0), OpArrayPush), "2\n"},
		{"push mutates the array", []Constant{num(10)},
			asm(pushAll(0), OpArrayLit, byte(ReprValue), u32b(1), OpDup, pushAll(0), OpArrayPush, OpPop), "[ 10, 10 ]\n"},
		{"nested", []Constant{num(2), num(3)},
			asm(pushAll(0, 1), OpArrayLit, byte(ReprValue), u32b(2), OpArrayLit, byte(ReprPtr), u32b(1)), "[ [ 2, 3 ] ]\n"},
		{"same array is EQ_REF", nil,
			asm(OpArrayLit, byte(ReprValue), u32b(0), OpDup, OpEqRef), "true\n"},
		{"equal contents are not EQ_REF", nil,
			asm(OpArrayLit, byte(ReprValue), u32b(0), OpArrayLit, byte(ReprValue), u32b(0), OpEqRef), "false\n"},
		{"NE_REF", nil,
			asm(OpArrayLit, byte(ReprValue), u32b(0), OpArrayLit, byte(ReprValue), u32b(0), OpNeRef), "true\n"},
		{"num literal", []Constant{num(1.5), num(2)},
			asm(pushAll(0, 1), OpArrayLit, byte(ReprNumber), u32b(2)), "[ 1.5, 2 ]\n"},
		{"num get", []Constant{num(1.5), num(2), num(1)},
			asm(pushAll(0, 1), OpArrayLit, byte(ReprNumber), u32b(2), pushAll(2), OpArrayGet), "2\n"},
		{"num set then get", []Constant{num(10), num(0), num(99)},
			asm(pushAll(0), OpArrayLit, byte(ReprNumber), u32b(1), OpDup, pushAll(1, 2), OpArraySet,
				pushAll(1), OpArrayGet), "99\n"},
		{"num len", []Constant{num(7)},
			asm(pushAll(0, 0), OpArrayLit, byte(ReprNumber), u32b(2), OpArrayLen), "2\n"},
		{"num push returns length", []Constant{num(7)},
			asm(pushAll(0, 0), OpArrayLit, byte(ReprNumber), u32b(2), pushAll(0), OpArrayPush), "3\n"},
		{"num empty literal", nil, asm(OpArrayLit, byte(ReprNumber), u32b(0)), "[]\n"},
		{"null EQ_REF null", nil, asm(OpPushNull, OpPushNull, OpEqRef), "true\n"},
		{"array NE_REF null", nil, asm(OpArrayLit, byte(ReprValue), u32b(0), OpPushNull, OpNeRef), "true\n"},
	}
	for _, c := range cases {
		if got := output(t, expr(t, c.consts, c.code)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestBigintConstantsParseOnceAtLoad(t *testing.T) {
	p := expr(t, []Constant{bigc("-12")}, pushAll(0))
	m, err := New(p, &strings.Builder{}, &strings.Builder{})
	if err != nil {
		t.Fatal(err)
	}
	if b := asBig(m.consts[0]); b.Cmp(big.NewInt(-12)) != 0 {
		t.Errorf("bigint constant was not pre-parsed: %v", b)
	}
}

func TestMalformedBigintConstantIsALoadError(t *testing.T) {
	for _, bad := range []string{"", "-", "+5", "12a", "0x10", "1_000", " 1", "1.5"} {
		p := &Program{Entry: 0, Constants: []Constant{bigc(bad)},
			Functions: []*Function{{Name: "<module>", Code: asm(OpRet)}}}
		image, err := p.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		_, err = Unmarshal(image)
		if err == nil || !strings.Contains(err.Error(), "malformed bigint constant") {
			t.Errorf("%q: got %v, want a malformed bigint error", bad, err)
		}
		// A program built in memory skips Unmarshal, so New checks too.
		if _, err := New(p, &strings.Builder{}, &strings.Builder{}); err == nil {
			t.Errorf("%q: New accepted a malformed bigint constant", bad)
		}
	}
}

func TestLoaderRejectsUnknownArrayRepr(t *testing.T) {
	p := &Program{Entry: 0, Functions: []*Function{{Name: "f", MaxStack: 1,
		Code: asm(OpArrayLit, 7, u32b(0), OpPop, OpRet)}}}
	image, _ := p.Marshal()
	if _, err := Unmarshal(image); err == nil || !strings.Contains(err.Error(), "unknown element repr 7") {
		t.Errorf("got %v", err)
	}
}

func TestLoaderAcceptsNumberReprOnlyOnArrayLit(t *testing.T) {
	lit := load(t, nil, nil, &Function{Name: "f", MaxStack: 1, Code: asm(OpArrayLit, 2, u32b(0), OpPop, OpRet)})
	if out := lit.Disassemble(); !strings.Contains(out, "ARRAY_LIT        num, 0") {
		t.Errorf("disassembly does not spell repr 2 as num:\n%s", out)
	}

	p := &Program{Entry: 0, Constants: []Constant{num(1)}, Functions: []*Function{{Name: "f", MaxStack: 1,
		Code: asm(pushAll(0), OpNewArray, 2, OpPop, OpRet)}}}
	image, _ := p.Marshal()
	if _, err := Unmarshal(image); err == nil || !strings.Contains(err.Error(), "cannot use the number repr") {
		t.Errorf("NEW_ARRAY with repr 2: got %v", err)
	}

	p = &Program{Entry: 0, Functions: []*Function{{Name: "f", Code: asm(OpRet)}},
		Types: []TypeInfo{{Name: "<none>"}, {Kind: TypeClass, Name: "P", Fields: []Field{{Name: "x", Slot: 0, Repr: 2}}}}}
	image, _ = p.Marshal()
	if _, err := Unmarshal(image); err == nil || !strings.Contains(err.Error(), `field "x" has unknown repr 2`) {
		t.Errorf("field with repr 2: got %v", err)
	}
}

func TestLocalNamesRoundTripAndShowInDisasm(t *testing.T) {
	callee := &Function{Name: "add", ParamCount: 1, LocalCount: 2, MaxStack: 2,
		LocalNames: []string{"n", "total"},
		Code:       asm(OpLoadLocal, u16b(0), OpStoreLocal, u16b(1), OpRet)}
	module := &Function{Name: "<module>", LocalCount: 1, Code: asm(OpLoadLocal, u16b(0), OpPop, OpRet)}
	p := load(t, nil, nil, module, callee)

	if got := p.Functions[1].LocalNames; len(got) != 2 || got[0] != "n" || got[1] != "total" {
		t.Fatalf("LocalNames did not survive: %v", got)
	}
	out := p.Disassemble()
	for _, want := range []string{"; param n", "; local total"} {
		if !strings.Contains(out, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, out)
		}
	}
	// Without a name the comment falls back to the bare kind.
	if !strings.Contains(out, "LOAD_LOCAL       0          ; local\n") {
		t.Errorf("unnamed local is not labelled plainly:\n%s", out)
	}
}

func TestLoaderRejectsTooManyLocalNames(t *testing.T) {
	p := &Program{Entry: 0, Functions: []*Function{{Name: "f", LocalCount: 1,
		LocalNames: []string{"a", "b"}, Code: asm(OpRet)}}}
	image, _ := p.Marshal()
	if _, err := Unmarshal(image); err == nil || !strings.Contains(err.Error(), "2 local names but only 1 local slots") {
		t.Errorf("got %v", err)
	}
}

// TestNullReturningNativeKeepsTheStackBalanced: a native that returns null
// still pushes a value, unlike a void native.
func TestNullReturningNativeKeepsTheStackBalanced(t *testing.T) {
	natives := []NativeRef{{Name: "console.log", ArgCount: 1}, {Name: "Array.pop", ArgCount: 1}}
	p := load(t, nil, natives, &Function{Name: "<module>", MaxStack: 4,
		Code: asm(OpArrayLit, byte(ReprPtr), u32b(0), OpCallNative, u32b(1), 1, callLog(1), OpRet)})
	if got := output(t, p); got != "null\n" {
		t.Errorf("got %q", got)
	}
}

func TestNativeErrorTrapsWithPosition(t *testing.T) {
	cases := []struct {
		name   string
		native NativeRef
		consts []Constant
		want   string
	}{
		{"String.index", NativeRef{Name: "String.index", ArgCount: 2}, []Constant{str("abc"), num(3)},
			"String.index: index 3 is out of range for a string of length 3"},
		{"String.repeat", NativeRef{Name: "String.repeat", ArgCount: 2}, []Constant{str("ab"), num(-1)},
			"String.repeat: invalid count value: -1"},
		{"String.repeat infinite", NativeRef{Name: "String.repeat", ArgCount: 2}, []Constant{str("ab"), num(math.Inf(1))},
			"String.repeat: invalid count value: Infinity"},
		{"String.repeat too long", NativeRef{Name: "String.repeat", ArgCount: 2}, []Constant{str("ab"), num(1e9)},
			"String.repeat: invalid string length"},
		{"Number.toFixed", NativeRef{Name: "Number.toFixed", ArgCount: 2}, []Constant{num(1), num(101)},
			"Number.toFixed: toFixed() digits argument must be between 0 and 100"},
		{"BigInt.fromString", NativeRef{Name: "BigInt.fromString", ArgCount: 1}, []Constant{str("abc")},
			`BigInt.fromString: cannot convert "abc" to bigint`},
	}
	for _, c := range cases {
		idx := make([]int, c.native.ArgCount)
		for i := range idx {
			idx[i] = i
		}
		code := append(pushAll(idx...), asm(OpCallNative, u32b(0), c.native.ArgCount, OpPop)...)
		trapAt(t, c.name, c.consts, []NativeRef{c.native}, code, c.want)
	}
}

package vm

import (
	"fmt"
	"math"
	"math/big"
	"strings"
	"testing"
)

// call runs a registered native directly, failing the test on an error.
func call(t *testing.T, name string, args ...Value) Value {
	t.Helper()
	n, ok := builtinNatives[name]
	if !ok {
		t.Fatalf("no native %q", name)
	}
	v, err := n.fn(nil, args)
	if err != nil {
		t.Fatalf("%s%v: %v", name, args, err)
	}
	return v
}

// show renders a native result for comparison, keeping -0 and quoting strings
// inside arrays.
func show(v Value) string {
	if s, ok := tryStr(v); ok {
		return quoteJS(s)
	}
	return Inspect(v)
}

// vals builds a Value list from Go literals, so test tables stay short.
func vals(xs ...any) []Value {
	out := make([]Value, len(xs))
	for i, x := range xs {
		switch x := x.(type) {
		case nil:
			out[i] = Null
		case float64:
			out[i] = Num(x)
		case string:
			out[i] = Str(x)
		case bool:
			out[i] = Bool(x)
		case int32:
			out[i] = I32(x)
		case int64:
			out[i] = I64(x)
		case *big.Int:
			out[i] = Big(x)
		case *Array:
			out[i] = Ref(x)
		case *Object:
			out[i] = Ref(x)
		case Value:
			out[i] = x
		default:
			panic(fmt.Sprintf("vals: unsupported %T", x))
		}
	}
	return out
}

func strs(xs ...string) *Array {
	out := &Array{}
	for _, x := range xs {
		out.Elems = append(out.Elems, Str(x))
	}
	return out
}

// nums is a compact number[]; boxed holds the same numbers as values.
func nums(xs ...float64) *Array { return &Array{nums: append([]float64{}, xs...)} }

func boxed(xs ...float64) *Array {
	out := &Array{}
	for _, x := range xs {
		out.Elems = append(out.Elems, Num(x))
	}
	return out
}

type nativeCase struct {
	name string
	args []Value
	want string
}

func runNativeCases(t *testing.T, cases []nativeCase) {
	t.Helper()
	for _, c := range cases {
		if got := show(call(t, c.name, c.args...)); got != c.want {
			t.Errorf("%s%v = %s, want %s", c.name, c.args, got, c.want)
		}
	}
}

func TestStringNatives(t *testing.T) {
	nan := math.NaN()
	runNativeCases(t, []nativeCase{
		{"String.length", vals("abc"), "3"},
		{"String.length", vals("é"), "1"},
		{"String.length", vals("😀"), "2"}, // a surrogate pair
		{"String.length", vals("a😀é"), "4"},
		{"String.index", vals("aé😀", float64(1)), "'é'"},
		{"String.at", vals("abc", float64(-1)), "'c'"},
		{"String.at", vals("abc", float64(3)), "null"},
		{"String.at", vals("abc", float64(-4)), "null"},
		{"String.at", vals("abc", float64(1.7)), "'b'"},
		{"String.charAt", vals("abc", float64(5)), "''"},
		{"String.charAt", vals("abc", nan), "'a'"},
		{"String.charCodeAt", vals("é", float64(0)), "233"},
		{"String.charCodeAt", vals("😀", float64(0)), "55357"},
		{"String.charCodeAt", vals("😀", float64(1)), "56832"},
		{"String.charCodeAt", vals("a", float64(1)), "NaN"},
		{"String.codePointAt", vals("😀", float64(0)), "128512"},
		{"String.codePointAt", vals("😀", float64(1)), "56832"},
		{"String.codePointAt", vals("a", float64(1)), "null"},
		{"String.indexOf", vals("hello", "l"), "2"},
		{"String.indexOf", vals("hello", "l", float64(3)), "3"},
		{"String.indexOf", vals("hello", "z"), "-1"},
		{"String.indexOf", vals("hello", "", float64(99)), "5"},
		{"String.indexOf", vals("😀é😀", "é"), "2"},
		{"String.indexOf", vals("😀é😀", "😀", float64(1)), "3"},
		{"String.lastIndexOf", vals("hello", "l"), "3"},
		{"String.lastIndexOf", vals("é😀é", "é"), "3"},
		{"String.includes", vals("hello", "ell"), "true"},
		{"String.startsWith", vals("hello", "he"), "true"},
		{"String.endsWith", vals("hello", "lo"), "true"},
		{"String.endsWith", vals("hello", "he"), "false"},
		{"String.slice", vals("hello", float64(1), float64(3)), "'el'"},
		{"String.slice", vals("hello", float64(-3)), "'llo'"},
		{"String.slice", vals("hello", float64(3), float64(1)), "''"},
		{"String.slice", vals("aé😀b", float64(1), float64(4)), "'é😀'"},
		{"String.substring", vals("hello", float64(3), float64(1)), "'el'"},
		{"String.substring", vals("hello", float64(-2), float64(2)), "'he'"},
		{"String.substring", vals("hello", nan), "'hello'"},
		{"String.toUpperCase", vals("aé"), "'AÉ'"},
		{"String.toLowerCase", vals("AÉ"), "'aé'"},
		{"String.trim", vals(" \t x \n\ufeff"), "'x'"},
		{"String.trimStart", vals("  x  "), "'x  '"},
		{"String.trimEnd", vals("  x  "), "'  x'"},
		{"String.repeat", vals("ab", float64(3)), "'ababab'"},
		{"String.repeat", vals("ab", float64(0)), "''"},
		{"String.repeat", vals("ab", float64(2.9)), "'abab'"},
		{"String.padStart", vals("5", float64(3), "0"), "'005'"},
		{"String.padStart", vals("abc", float64(8), "12"), "'12121abc'"},
		{"String.padStart", vals("x", float64(3)), "'  x'"},
		{"String.padEnd", vals("x", float64(3), "ab"), "'xab'"},
		{"String.padEnd", vals("abc", float64(2), "0"), "'abc'"},
		{"String.padEnd", vals("x", float64(5), ""), "'x'"},
		{"String.split", vals("a,b,,c", ","), "[ 'a', 'b', '', 'c' ]"},
		{"String.split", vals("abc"), "[ 'abc' ]"},
		{"String.split", vals("abc", ""), "[ 'a', 'b', 'c' ]"},
		{"String.split", vals("", ""), "[]"},
		{"String.split", vals("", ","), "[ '' ]"},
		{"String.split", vals("aé", ""), "[ 'a', 'é' ]"},
		{"String.replace", vals("a-b-c", "-", "+"), "'a+b-c'"},
		{"String.replace", vals("abc", "b", "[$&]"), "'a[b]c'"},
		{"String.replace", vals("abc", "b", "$`|$'"), "'aa|cc'"},
		{"String.replace", vals("abc", "b", "$$"), "'a$c'"},
		{"String.replace", vals("abc", "b", "$1$"), "'a$1$c'"},
		{"String.replace", vals("abc", "z", "y"), "'abc'"},
		{"String.replace", vals("abc", "", "-"), "'-abc'"},
		{"String.replaceAll", vals("a-b-c", "-", "+"), "'a+b+c'"},
		{"String.replaceAll", vals("aaa", "aa", "b"), "'ba'"},
		{"String.replaceAll", vals("abc", "", "-"), "'-a-b-c-'"},
		{"String.replaceAll", vals("x.y", ".", "[$&]"), "'x[.]y'"},
	})
}

func TestStringIndexTraps(t *testing.T) {
	cases := []struct {
		args []Value
		want string
	}{
		{vals("abc", float64(3)), "index 3 is out of range for a string of length 3"},
		{vals("😀", float64(2)), "index 2 is out of range for a string of length 2"},
		{vals("abc", float64(1.5)), "index 1.5 is not an integer"},
		{vals("abc", float64(-1)), "index -1 is out of range for a string of length 3"},
	}
	for _, c := range cases {
		_, err := builtinNatives["String.index"].fn(nil, c.args)
		if err == nil || err.Error() != c.want {
			t.Errorf("String.index%v: got %v, want %q", c.args, err, c.want)
		}
	}
}

func TestArrayNatives(t *testing.T) {
	nan := math.NaN()
	runNativeCases(t, []nativeCase{
		{"Array.pop", vals(nums(1, 2)), "2"},
		{"Array.pop", vals(nums()), "null"},
		{"Array.shift", vals(nums(1, 2)), "1"},
		{"Array.shift", vals(nums()), "null"},
		{"Array.unshift", vals(nums(2), float64(1)), "2"},
		{"Array.at", vals(nums(1, 2, 3), float64(-1)), "3"},
		{"Array.at", vals(nums(1, 2, 3), float64(3)), "null"},
		{"Array.slice", vals(nums(1, 2, 3, 4), float64(1), float64(-1)), "[ 2, 3 ]"},
		{"Array.slice", vals(nums(1, 2)), "[ 1, 2 ]"},
		{"Array.slice", vals(nums(1, 2), float64(5)), "[]"},
		{"Array.concat", vals(nums(1), nums(2, 3)), "[ 1, 2, 3 ]"},
		{"Array.indexOf", vals(nums(1, 2, 1), float64(1)), "0"},
		{"Array.indexOf", vals(nums(nan), nan), "-1"},
		{"Array.indexOf", vals(nums(math.Copysign(0, -1)), float64(0)), "0"},
		{"Array.indexOf", vals(&Array{Elems: vals(big.NewInt(5))}, big.NewInt(5)), "0"},
		{"Array.indexOf", vals(strs("a", "b"), "b"), "1"},
		{"Array.lastIndexOf", vals(nums(1, 2, 1), float64(1)), "2"},
		{"Array.includes", vals(nums(nan), nan), "true"},
		{"Array.includes", vals(nums(1), float64(2)), "false"},
		{"Array.join", vals(nums(1, 2, 3)), "'1,2,3'"},
		{"Array.join", vals(nums(1, 2), " - "), "'1 - 2'"},
		{"Array.join", vals(&Array{Elems: vals(float64(1), nil, "x")}, "-"), "'1--x'"},
		{"Array.join", vals(&Array{Elems: vals(nums(1, 2), nums(3))}, ";"), "'1,2;3'"},
		{"Array.join", vals(&Array{Elems: vals(big.NewInt(7), math.Copysign(0, -1))}), "'7,0'"},
		{"Array.reverse", vals(nums(1, 2, 3)), "[ 3, 2, 1 ]"},
		{"Array.fill", vals(nums(1, 2), float64(0)), "[ 0, 0 ]"},
		{"Array.sortNumbers", vals(nums(100, nan, 3, 20, -1)), "[ -1, 3, 20, 100, NaN ]"},
		{"Array.sortStrings", vals(strs("b", "B", "a", "｡", "😀")), "[ 'B', 'a', 'b', '😀', '｡' ]"},
	})
}

func TestArrayMethodsMutateOrCopyLikeJS(t *testing.T) {
	a := nums(1, 2, 3)
	if !sameRef(call(t, "Array.reverse", Ref(a)), Ref(a)) {
		t.Error("reverse must return its receiver")
	}
	call(t, "Array.pop", Ref(a))
	call(t, "Array.shift", Ref(a))
	if Inspect(Ref(a)) != "[ 2 ]" {
		t.Errorf("pop/shift did not mutate: %s", Inspect(Ref(a)))
	}
	call(t, "Array.unshift", Ref(a), Num(0))
	if Inspect(Ref(a)) != "[ 0, 2 ]" {
		t.Errorf("unshift: %s", Inspect(Ref(a)))
	}
	if s := asArr(call(t, "Array.slice", Ref(a))); s == a {
		t.Error("slice must return a new array")
	}
	// A self-containing array joins its inner reference as "", like JS.
	self := boxed(1)
	self.Elems = append(self.Elems, Ref(self))
	if got := call(t, "Array.join", Ref(self)); !strictEqual(got, Str("1,")) {
		t.Errorf("cyclic join = %s", Inspect(got))
	}
}

func TestMathNatives(t *testing.T) {
	inf := math.Inf(1)
	nan := math.NaN()
	runNativeCases(t, []nativeCase{
		{"Math.round", vals(-2.5), "-2"},
		{"Math.round", vals(2.5), "3"},
		{"Math.round", vals(-0.5), "-0"},
		{"Math.round", vals(-0.2), "-0"},
		{"Math.round", vals(0.49999999999999994), "0"},
		{"Math.round", vals(4503599627370495.5), "4503599627370496"},
		{"Math.round", vals(-4503599627370495.5), "-4503599627370495"},
		{"Math.round", vals(nan), "NaN"},
		{"Math.abs", vals(-3.0), "3"},
		{"Math.floor", vals(-1.5), "-2"},
		{"Math.ceil", vals(-0.5), "-0"},
		{"Math.trunc", vals(-1.7), "-1"},
		{"Math.sign", vals(-3.0), "-1"},
		{"Math.sign", vals(math.Copysign(0, -1)), "-0"},
		{"Math.sign", vals(nan), "NaN"},
		{"Math.sqrt", vals(-1.0), "NaN"},
		{"Math.cbrt", vals(-27.0), "-3"},
		{"Math.log10", vals(1e15), "15"},
		{"Math.log10", vals(1000.0), "3"},
		{"Math.log2", vals(8.0), "3"},
		{"Math.log", vals(0.0), "-Infinity"},
		{"Math.exp", vals(0.0), "1"},
		{"Math.atan2", vals(1.0, 1.0), "0.7853981633974483"},
		{"Math.pow", vals(2.0, 10.0), "1024"},
		{"Math.pow", vals(1.0, inf), "NaN"},
		{"Math.pow", vals(-1.0, inf), "NaN"},
		{"Math.pow", vals(1.0, nan), "NaN"},
		{"Math.pow", vals(nan, 0.0), "1"},
		{"Math.min", nil, "Infinity"},
		{"Math.max", nil, "-Infinity"},
		{"Math.max", vals(1.0, 3.0, 2.0), "3"},
		{"Math.max", vals(1.0, nan, 3.0), "NaN"},
		{"Math.min", vals(1.0, nan), "NaN"},
		{"Math.min", vals(0.0, math.Copysign(0, -1)), "-0"},
		{"Math.max", vals(math.Copysign(0, -1), 0.0), "0"},
		{"Math.hypot", nil, "0"},
		{"Math.hypot", vals(3.0, 4.0), "5"},
		{"Math.hypot", vals(nan, inf), "Infinity"},
		{"Math.hypot", vals(nan, 1.0), "NaN"},
		{"Math.hypot", vals(1e300, 1e300), "1.4142135623730952e+300"},
	})
	for i := 0; i < 100; i++ {
		if r := asNum(call(t, "Math.random")); r < 0 || r >= 1 {
			t.Fatalf("Math.random() = %v, outside [0, 1)", r)
		}
	}
}

func TestNumberNatives(t *testing.T) {
	inf := math.Inf(1)
	nan := math.NaN()
	runNativeCases(t, []nativeCase{
		{"Number.fromString", vals(""), "0"},
		{"Number.fromString", vals("   "), "0"},
		{"Number.fromString", vals("  12  "), "12"},
		{"Number.fromString", vals("0x1F"), "31"},
		{"Number.fromString", vals("0b101"), "5"},
		{"Number.fromString", vals("0o17"), "15"},
		{"Number.fromString", vals("-0x1F"), "NaN"},
		{"Number.fromString", vals("0x"), "NaN"},
		{"Number.fromString", vals("Infinity"), "Infinity"},
		{"Number.fromString", vals("-Infinity"), "-Infinity"},
		{"Number.fromString", vals("infinity"), "NaN"},
		{"Number.fromString", vals("1e3"), "1000"},
		{"Number.fromString", vals(".5"), "0.5"},
		{"Number.fromString", vals("5."), "5"},
		{"Number.fromString", vals("."), "NaN"},
		{"Number.fromString", vals("-0"), "-0"},
		{"Number.fromString", vals("+1.5"), "1.5"},
		{"Number.fromString", vals("1e"), "NaN"},
		{"Number.fromString", vals("12px"), "NaN"},
		{"Number.fromString", vals("1_000"), "NaN"},
		{"Number.fromString", vals("NaN"), "NaN"},
		{"Number.fromString", vals("1e400"), "Infinity"},
		{"Number.fromBigInt", vals(big.NewInt(-5)), "-5"},
		{"Number.fromBigInt", vals(parseDigits("9007199254740993", 10)), "9007199254740992"},
		{"Number.parseInt", vals("0x1F"), "31"},
		{"Number.parseInt", vals("0x1F", float64(16)), "31"},
		{"Number.parseInt", vals("0x1F", float64(10)), "0"},
		{"Number.parseInt", vals("  -42px"), "-42"},
		{"Number.parseInt", vals("-0"), "-0"},
		{"Number.parseInt", vals("3.9"), "3"},
		{"Number.parseInt", vals("abc"), "NaN"},
		{"Number.parseInt", vals(""), "NaN"},
		{"Number.parseInt", vals("ff", float64(16)), "255"},
		{"Number.parseInt", vals("101", float64(2)), "5"},
		{"Number.parseInt", vals("z", float64(36)), "35"},
		{"Number.parseInt", vals("1", float64(37)), "NaN"},
		{"Number.parseInt", vals("1", float64(1)), "NaN"},
		{"Number.parseInt", vals("10", nan), "10"},
		{"Number.parseFloat", vals("  3.14abc"), "3.14"},
		{"Number.parseFloat", vals("-.5e1x"), "-5"},
		{"Number.parseFloat", vals("1e"), "1"},
		{"Number.parseFloat", vals("Infinityx"), "Infinity"},
		{"Number.parseFloat", vals("0x10"), "0"},
		{"Number.parseFloat", vals("abc"), "NaN"},
		{"Number.isNaN", vals(nan), "true"},
		{"Number.isFinite", vals(inf), "false"},
		{"Number.isFinite", vals(1.0), "true"},
		{"Number.isInteger", vals(5.0), "true"},
		{"Number.isInteger", vals(5.5), "false"},
		{"Number.isInteger", vals(inf), "false"},
		{"Number.isSafeInteger", vals(9007199254740991.0), "true"},
		{"Number.isSafeInteger", vals(9007199254740992.0), "false"},
		{"Number.toFixed", vals(2.5, 0.0), "'3'"},
		{"Number.toFixed", vals(-2.5, 0.0), "'-3'"},
		{"Number.toFixed", vals(0.5, 0.0), "'1'"},
		{"Number.toFixed", vals(1.005, 2.0), "'1.00'"},
		{"Number.toFixed", vals(1.45, 1.0), "'1.4'"},
		{"Number.toFixed", vals(3.14159), "'3'"},
		{"Number.toFixed", vals(0.000001, 7.0), "'0.0000010'"},
		{"Number.toFixed", vals(-0.0001, 2.0), "'-0.00'"},
		{"Number.toFixed", vals(math.Copysign(0, -1), 2.0), "'0.00'"},
		{"Number.toFixed", vals(123.456, 10.0), "'123.4560000000'"},
		{"Number.toFixed", vals(1e21, 2.0), "'1e+21'"},
		{"Number.toFixed", vals(nan, 2.0), "'NaN'"},
		{"Number.toFixed", vals(-inf, 2.0), "'-Infinity'"},
		{"BigInt.fromString", vals("  123  "), "123n"},
		{"BigInt.fromString", vals("-123"), "-123n"},
		{"BigInt.fromString", vals(""), "0n"},
		{"BigInt.fromString", vals("0x1f"), "31n"},
		{"BigInt.fromString", vals("123456789012345678901234567890"), "123456789012345678901234567890n"},
	})
	for _, bad := range []string{"abc", "1.5", "1e3", "-0x1", "0x", "Infinity", "12n"} {
		if _, err := bigFromString(nil, vals(bad)); err == nil {
			t.Errorf("BigInt(%q) did not fail", bad)
		}
	}
}

func TestInspectMatchesNode(t *testing.T) {
	cases := []struct {
		v    Value
		want string
	}{
		{Str("raw"), "raw"},
		{Str("it's"), "it's"},
		{Num(math.Copysign(0, -1)), "-0"},
		{Big(big.NewInt(10)), "10n"},
		{Null, "null"},
		{Ref(&Array{}), "[]"},
		{Ref(&Array{Elems: vals(float64(1), "a", nil, nums(2, 3))}), "[ 1, 'a', null, [ 2, 3 ] ]"},
		{Ref(strs("it's")), `[ "it's" ]`},
		{Ref(strs(`it's "x"`)), "[ `it's \"x\"` ]"},
		{Ref(strs("a'b\"c`d")), `[ 'a\'b"c` + "`" + `d' ]`},
		{Ref(strs("a\nb\t\\")), `[ 'a\nb\t\\' ]`},
		{Ref(strs("\x01\x7f")), `[ '\x01\x7F' ]`},
		{Ref(strs("é😀")), "[ 'é😀' ]"},
		{Ref(&Array{Elems: vals(big.NewInt(-1), math.Copysign(0, -1), true)}), "[ -1n, -0, true ]"},
	}
	for _, c := range cases {
		if got := Inspect(c.v); got != c.want {
			t.Errorf("Inspect(%#v) = %s, want %s", c.v, got, c.want)
		}
	}
	cyclic := boxed(1)
	cyclic.Elems = append(cyclic.Elems, Ref(cyclic))
	if got := Inspect(Ref(cyclic)); got != "[ 1, [Circular] ]" {
		t.Errorf("cyclic = %s", got)
	}
}

// TestFormatIsJSString: TO_STR is String(x), not console.log's inspect.
func TestFormatIsJSString(t *testing.T) {
	cases := []struct {
		v    Value
		want string
	}{
		{Num(math.Copysign(0, -1)), "0"},
		{Big(big.NewInt(10)), "10"},
		{Ref(&Array{Elems: vals(float64(1), nil, strs("a", "b"))}), "1,,a,b"},
	}
	for _, c := range cases {
		if got := Format(c.v); got != c.want {
			t.Errorf("Format(%v) = %q, want %q", c.v, got, c.want)
		}
	}
	if !strings.Contains(joinArgs(vals("a", strs("b"))), "a [ 'b' ]") {
		t.Error("console.log must inspect arrays")
	}
}

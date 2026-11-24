package vm

import (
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
	if s, ok := v.(string); ok {
		return quoteJS(s)
	}
	return Inspect(v)
}

func strs(xs ...string) *Array {
	out := &Array{}
	for _, x := range xs {
		out.Elems = append(out.Elems, x)
	}
	return out
}

func nums(xs ...float64) *Array {
	out := &Array{}
	for _, x := range xs {
		out.Elems = append(out.Elems, x)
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
		{"String.length", []Value{"abc"}, "3"},
		{"String.length", []Value{"é"}, "1"},
		{"String.length", []Value{"😀"}, "2"}, // a surrogate pair
		{"String.length", []Value{"a😀é"}, "4"},
		{"String.index", []Value{"aé😀", float64(1)}, "'é'"},
		{"String.at", []Value{"abc", float64(-1)}, "'c'"},
		{"String.at", []Value{"abc", float64(3)}, "null"},
		{"String.at", []Value{"abc", float64(-4)}, "null"},
		{"String.at", []Value{"abc", float64(1.7)}, "'b'"},
		{"String.charAt", []Value{"abc", float64(5)}, "''"},
		{"String.charAt", []Value{"abc", nan}, "'a'"},
		{"String.charCodeAt", []Value{"é", float64(0)}, "233"},
		{"String.charCodeAt", []Value{"😀", float64(0)}, "55357"},
		{"String.charCodeAt", []Value{"😀", float64(1)}, "56832"},
		{"String.charCodeAt", []Value{"a", float64(1)}, "NaN"},
		{"String.codePointAt", []Value{"😀", float64(0)}, "128512"},
		{"String.codePointAt", []Value{"😀", float64(1)}, "56832"},
		{"String.codePointAt", []Value{"a", float64(1)}, "null"},
		{"String.indexOf", []Value{"hello", "l"}, "2"},
		{"String.indexOf", []Value{"hello", "l", float64(3)}, "3"},
		{"String.indexOf", []Value{"hello", "z"}, "-1"},
		{"String.indexOf", []Value{"hello", "", float64(99)}, "5"},
		{"String.indexOf", []Value{"😀é😀", "é"}, "2"},
		{"String.indexOf", []Value{"😀é😀", "😀", float64(1)}, "3"},
		{"String.lastIndexOf", []Value{"hello", "l"}, "3"},
		{"String.lastIndexOf", []Value{"é😀é", "é"}, "3"},
		{"String.includes", []Value{"hello", "ell"}, "true"},
		{"String.startsWith", []Value{"hello", "he"}, "true"},
		{"String.endsWith", []Value{"hello", "lo"}, "true"},
		{"String.endsWith", []Value{"hello", "he"}, "false"},
		{"String.slice", []Value{"hello", float64(1), float64(3)}, "'el'"},
		{"String.slice", []Value{"hello", float64(-3)}, "'llo'"},
		{"String.slice", []Value{"hello", float64(3), float64(1)}, "''"},
		{"String.slice", []Value{"aé😀b", float64(1), float64(4)}, "'é😀'"},
		{"String.substring", []Value{"hello", float64(3), float64(1)}, "'el'"},
		{"String.substring", []Value{"hello", float64(-2), float64(2)}, "'he'"},
		{"String.substring", []Value{"hello", nan}, "'hello'"},
		{"String.toUpperCase", []Value{"aé"}, "'AÉ'"},
		{"String.toLowerCase", []Value{"AÉ"}, "'aé'"},
		{"String.trim", []Value{" \t x \n\ufeff"}, "'x'"},
		{"String.trimStart", []Value{"  x  "}, "'x  '"},
		{"String.trimEnd", []Value{"  x  "}, "'  x'"},
		{"String.repeat", []Value{"ab", float64(3)}, "'ababab'"},
		{"String.repeat", []Value{"ab", float64(0)}, "''"},
		{"String.repeat", []Value{"ab", float64(2.9)}, "'abab'"},
		{"String.padStart", []Value{"5", float64(3), "0"}, "'005'"},
		{"String.padStart", []Value{"abc", float64(8), "12"}, "'12121abc'"},
		{"String.padStart", []Value{"x", float64(3)}, "'  x'"},
		{"String.padEnd", []Value{"x", float64(3), "ab"}, "'xab'"},
		{"String.padEnd", []Value{"abc", float64(2), "0"}, "'abc'"},
		{"String.padEnd", []Value{"x", float64(5), ""}, "'x'"},
		{"String.split", []Value{"a,b,,c", ","}, "[ 'a', 'b', '', 'c' ]"},
		{"String.split", []Value{"abc"}, "[ 'abc' ]"},
		{"String.split", []Value{"abc", ""}, "[ 'a', 'b', 'c' ]"},
		{"String.split", []Value{"", ""}, "[]"},
		{"String.split", []Value{"", ","}, "[ '' ]"},
		{"String.split", []Value{"aé", ""}, "[ 'a', 'é' ]"},
		{"String.replace", []Value{"a-b-c", "-", "+"}, "'a+b-c'"},
		{"String.replace", []Value{"abc", "b", "[$&]"}, "'a[b]c'"},
		{"String.replace", []Value{"abc", "b", "$`|$'"}, "'aa|cc'"},
		{"String.replace", []Value{"abc", "b", "$$"}, "'a$c'"},
		{"String.replace", []Value{"abc", "b", "$1$"}, "'a$1$c'"},
		{"String.replace", []Value{"abc", "z", "y"}, "'abc'"},
		{"String.replace", []Value{"abc", "", "-"}, "'-abc'"},
		{"String.replaceAll", []Value{"a-b-c", "-", "+"}, "'a+b+c'"},
		{"String.replaceAll", []Value{"aaa", "aa", "b"}, "'ba'"},
		{"String.replaceAll", []Value{"abc", "", "-"}, "'-a-b-c-'"},
		{"String.replaceAll", []Value{"x.y", ".", "[$&]"}, "'x[.]y'"},
	})
}

func TestStringIndexTraps(t *testing.T) {
	cases := []struct {
		args []Value
		want string
	}{
		{[]Value{"abc", float64(3)}, "index 3 is out of range for a string of length 3"},
		{[]Value{"😀", float64(2)}, "index 2 is out of range for a string of length 2"},
		{[]Value{"abc", float64(1.5)}, "index 1.5 is not an integer"},
		{[]Value{"abc", float64(-1)}, "index -1 is out of range for a string of length 3"},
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
		{"Array.pop", []Value{nums(1, 2)}, "2"},
		{"Array.pop", []Value{nums()}, "null"},
		{"Array.shift", []Value{nums(1, 2)}, "1"},
		{"Array.shift", []Value{nums()}, "null"},
		{"Array.unshift", []Value{nums(2), float64(1)}, "2"},
		{"Array.at", []Value{nums(1, 2, 3), float64(-1)}, "3"},
		{"Array.at", []Value{nums(1, 2, 3), float64(3)}, "null"},
		{"Array.slice", []Value{nums(1, 2, 3, 4), float64(1), float64(-1)}, "[ 2, 3 ]"},
		{"Array.slice", []Value{nums(1, 2)}, "[ 1, 2 ]"},
		{"Array.slice", []Value{nums(1, 2), float64(5)}, "[]"},
		{"Array.concat", []Value{nums(1), nums(2, 3)}, "[ 1, 2, 3 ]"},
		{"Array.indexOf", []Value{nums(1, 2, 1), float64(1)}, "0"},
		{"Array.indexOf", []Value{nums(nan), nan}, "-1"},
		{"Array.indexOf", []Value{nums(math.Copysign(0, -1)), float64(0)}, "0"},
		{"Array.indexOf", []Value{&Array{Elems: []Value{big.NewInt(5)}}, big.NewInt(5)}, "0"},
		{"Array.indexOf", []Value{strs("a", "b"), "b"}, "1"},
		{"Array.lastIndexOf", []Value{nums(1, 2, 1), float64(1)}, "2"},
		{"Array.includes", []Value{nums(nan), nan}, "true"},
		{"Array.includes", []Value{nums(1), float64(2)}, "false"},
		{"Array.join", []Value{nums(1, 2, 3)}, "'1,2,3'"},
		{"Array.join", []Value{nums(1, 2), " - "}, "'1 - 2'"},
		{"Array.join", []Value{&Array{Elems: []Value{float64(1), nil, "x"}}, "-"}, "'1--x'"},
		{"Array.join", []Value{&Array{Elems: []Value{nums(1, 2), nums(3)}}, ";"}, "'1,2;3'"},
		{"Array.join", []Value{&Array{Elems: []Value{big.NewInt(7), math.Copysign(0, -1)}}}, "'7,0'"},
		{"Array.reverse", []Value{nums(1, 2, 3)}, "[ 3, 2, 1 ]"},
		{"Array.fill", []Value{nums(1, 2), float64(0)}, "[ 0, 0 ]"},
		{"Array.sortNumbers", []Value{nums(100, nan, 3, 20, -1)}, "[ -1, 3, 20, 100, NaN ]"},
		{"Array.sortStrings", []Value{strs("b", "B", "a", "｡", "😀")}, "[ 'B', 'a', 'b', '😀', '｡' ]"},
	})
}

func TestArrayMethodsMutateOrCopyLikeJS(t *testing.T) {
	a := nums(1, 2, 3)
	if call(t, "Array.reverse", a) != a {
		t.Error("reverse must return its receiver")
	}
	call(t, "Array.pop", a)
	call(t, "Array.shift", a)
	if Inspect(a) != "[ 2 ]" {
		t.Errorf("pop/shift did not mutate: %s", Inspect(a))
	}
	call(t, "Array.unshift", a, float64(0))
	if Inspect(a) != "[ 0, 2 ]" {
		t.Errorf("unshift: %s", Inspect(a))
	}
	if s := call(t, "Array.slice", a).(*Array); s == a {
		t.Error("slice must return a new array")
	}
	// A self-containing array joins its inner reference as "", like JS.
	self := nums(1)
	self.Elems = append(self.Elems, self)
	if got := call(t, "Array.join", self); got != "1," {
		t.Errorf("cyclic join = %q", got)
	}
}

func TestMathNatives(t *testing.T) {
	inf := math.Inf(1)
	nan := math.NaN()
	runNativeCases(t, []nativeCase{
		{"Math.round", []Value{-2.5}, "-2"},
		{"Math.round", []Value{2.5}, "3"},
		{"Math.round", []Value{-0.5}, "-0"},
		{"Math.round", []Value{-0.2}, "-0"},
		{"Math.round", []Value{0.49999999999999994}, "0"},
		{"Math.round", []Value{4503599627370495.5}, "4503599627370496"},
		{"Math.round", []Value{-4503599627370495.5}, "-4503599627370495"},
		{"Math.round", []Value{nan}, "NaN"},
		{"Math.abs", []Value{-3.0}, "3"},
		{"Math.floor", []Value{-1.5}, "-2"},
		{"Math.ceil", []Value{-0.5}, "-0"},
		{"Math.trunc", []Value{-1.7}, "-1"},
		{"Math.sign", []Value{-3.0}, "-1"},
		{"Math.sign", []Value{math.Copysign(0, -1)}, "-0"},
		{"Math.sign", []Value{nan}, "NaN"},
		{"Math.sqrt", []Value{-1.0}, "NaN"},
		{"Math.cbrt", []Value{-27.0}, "-3"},
		{"Math.log10", []Value{1e15}, "15"},
		{"Math.log10", []Value{1000.0}, "3"},
		{"Math.log2", []Value{8.0}, "3"},
		{"Math.log", []Value{0.0}, "-Infinity"},
		{"Math.exp", []Value{0.0}, "1"},
		{"Math.atan2", []Value{1.0, 1.0}, "0.7853981633974483"},
		{"Math.pow", []Value{2.0, 10.0}, "1024"},
		{"Math.pow", []Value{1.0, inf}, "NaN"},
		{"Math.pow", []Value{-1.0, inf}, "NaN"},
		{"Math.pow", []Value{1.0, nan}, "NaN"},
		{"Math.pow", []Value{nan, 0.0}, "1"},
		{"Math.min", nil, "Infinity"},
		{"Math.max", nil, "-Infinity"},
		{"Math.max", []Value{1.0, 3.0, 2.0}, "3"},
		{"Math.max", []Value{1.0, nan, 3.0}, "NaN"},
		{"Math.min", []Value{1.0, nan}, "NaN"},
		{"Math.min", []Value{0.0, math.Copysign(0, -1)}, "-0"},
		{"Math.max", []Value{math.Copysign(0, -1), 0.0}, "0"},
		{"Math.hypot", nil, "0"},
		{"Math.hypot", []Value{3.0, 4.0}, "5"},
		{"Math.hypot", []Value{nan, inf}, "Infinity"},
		{"Math.hypot", []Value{nan, 1.0}, "NaN"},
		{"Math.hypot", []Value{1e300, 1e300}, "1.4142135623730952e+300"},
	})
	for i := 0; i < 100; i++ {
		if r := call(t, "Math.random").(float64); r < 0 || r >= 1 {
			t.Fatalf("Math.random() = %v, outside [0, 1)", r)
		}
	}
}

func TestNumberNatives(t *testing.T) {
	inf := math.Inf(1)
	nan := math.NaN()
	runNativeCases(t, []nativeCase{
		{"Number.fromString", []Value{""}, "0"},
		{"Number.fromString", []Value{"   "}, "0"},
		{"Number.fromString", []Value{"  12  "}, "12"},
		{"Number.fromString", []Value{"0x1F"}, "31"},
		{"Number.fromString", []Value{"0b101"}, "5"},
		{"Number.fromString", []Value{"0o17"}, "15"},
		{"Number.fromString", []Value{"-0x1F"}, "NaN"},
		{"Number.fromString", []Value{"0x"}, "NaN"},
		{"Number.fromString", []Value{"Infinity"}, "Infinity"},
		{"Number.fromString", []Value{"-Infinity"}, "-Infinity"},
		{"Number.fromString", []Value{"infinity"}, "NaN"},
		{"Number.fromString", []Value{"1e3"}, "1000"},
		{"Number.fromString", []Value{".5"}, "0.5"},
		{"Number.fromString", []Value{"5."}, "5"},
		{"Number.fromString", []Value{"."}, "NaN"},
		{"Number.fromString", []Value{"-0"}, "-0"},
		{"Number.fromString", []Value{"+1.5"}, "1.5"},
		{"Number.fromString", []Value{"1e"}, "NaN"},
		{"Number.fromString", []Value{"12px"}, "NaN"},
		{"Number.fromString", []Value{"1_000"}, "NaN"},
		{"Number.fromString", []Value{"NaN"}, "NaN"},
		{"Number.fromString", []Value{"1e400"}, "Infinity"},
		{"Number.fromBigInt", []Value{big.NewInt(-5)}, "-5"},
		{"Number.fromBigInt", []Value{parseDigits("9007199254740993", 10)}, "9007199254740992"},
		{"Number.parseInt", []Value{"0x1F"}, "31"},
		{"Number.parseInt", []Value{"0x1F", float64(16)}, "31"},
		{"Number.parseInt", []Value{"0x1F", float64(10)}, "0"},
		{"Number.parseInt", []Value{"  -42px"}, "-42"},
		{"Number.parseInt", []Value{"-0"}, "-0"},
		{"Number.parseInt", []Value{"3.9"}, "3"},
		{"Number.parseInt", []Value{"abc"}, "NaN"},
		{"Number.parseInt", []Value{""}, "NaN"},
		{"Number.parseInt", []Value{"ff", float64(16)}, "255"},
		{"Number.parseInt", []Value{"101", float64(2)}, "5"},
		{"Number.parseInt", []Value{"z", float64(36)}, "35"},
		{"Number.parseInt", []Value{"1", float64(37)}, "NaN"},
		{"Number.parseInt", []Value{"1", float64(1)}, "NaN"},
		{"Number.parseInt", []Value{"10", nan}, "10"},
		{"Number.parseFloat", []Value{"  3.14abc"}, "3.14"},
		{"Number.parseFloat", []Value{"-.5e1x"}, "-5"},
		{"Number.parseFloat", []Value{"1e"}, "1"},
		{"Number.parseFloat", []Value{"Infinityx"}, "Infinity"},
		{"Number.parseFloat", []Value{"0x10"}, "0"},
		{"Number.parseFloat", []Value{"abc"}, "NaN"},
		{"Number.isNaN", []Value{nan}, "true"},
		{"Number.isFinite", []Value{inf}, "false"},
		{"Number.isFinite", []Value{1.0}, "true"},
		{"Number.isInteger", []Value{5.0}, "true"},
		{"Number.isInteger", []Value{5.5}, "false"},
		{"Number.isInteger", []Value{inf}, "false"},
		{"Number.isSafeInteger", []Value{9007199254740991.0}, "true"},
		{"Number.isSafeInteger", []Value{9007199254740992.0}, "false"},
		{"Number.toFixed", []Value{2.5, 0.0}, "'3'"},
		{"Number.toFixed", []Value{-2.5, 0.0}, "'-3'"},
		{"Number.toFixed", []Value{0.5, 0.0}, "'1'"},
		{"Number.toFixed", []Value{1.005, 2.0}, "'1.00'"},
		{"Number.toFixed", []Value{1.45, 1.0}, "'1.4'"},
		{"Number.toFixed", []Value{3.14159}, "'3'"},
		{"Number.toFixed", []Value{0.000001, 7.0}, "'0.0000010'"},
		{"Number.toFixed", []Value{-0.0001, 2.0}, "'-0.00'"},
		{"Number.toFixed", []Value{math.Copysign(0, -1), 2.0}, "'0.00'"},
		{"Number.toFixed", []Value{123.456, 10.0}, "'123.4560000000'"},
		{"Number.toFixed", []Value{1e21, 2.0}, "'1e+21'"},
		{"Number.toFixed", []Value{nan, 2.0}, "'NaN'"},
		{"Number.toFixed", []Value{-inf, 2.0}, "'-Infinity'"},
		{"BigInt.fromString", []Value{"  123  "}, "123n"},
		{"BigInt.fromString", []Value{"-123"}, "-123n"},
		{"BigInt.fromString", []Value{""}, "0n"},
		{"BigInt.fromString", []Value{"0x1f"}, "31n"},
		{"BigInt.fromString", []Value{"123456789012345678901234567890"}, "123456789012345678901234567890n"},
	})
	for _, bad := range []string{"abc", "1.5", "1e3", "-0x1", "0x", "Infinity", "12n"} {
		if _, err := bigFromString(nil, []Value{bad}); err == nil {
			t.Errorf("BigInt(%q) did not fail", bad)
		}
	}
}

func TestInspectMatchesNode(t *testing.T) {
	cases := []struct {
		v    Value
		want string
	}{
		{"raw", "raw"},
		{"it's", "it's"},
		{math.Copysign(0, -1), "-0"},
		{big.NewInt(10), "10n"},
		{nil, "null"},
		{&Array{}, "[]"},
		{&Array{Elems: []Value{float64(1), "a", nil, nums(2, 3)}}, "[ 1, 'a', null, [ 2, 3 ] ]"},
		{strs("it's"), `[ "it's" ]`},
		{strs(`it's "x"`), "[ `it's \"x\"` ]"},
		{strs("a'b\"c`d"), `[ 'a\'b"c` + "`" + `d' ]`},
		{strs("a\nb\t\\"), `[ 'a\nb\t\\' ]`},
		{strs("\x01\x7f"), `[ '\x01\x7F' ]`},
		{strs("é😀"), "[ 'é😀' ]"},
		{&Array{Elems: []Value{big.NewInt(-1), math.Copysign(0, -1), true}}, "[ -1n, -0, true ]"},
	}
	for _, c := range cases {
		if got := Inspect(c.v); got != c.want {
			t.Errorf("Inspect(%#v) = %s, want %s", c.v, got, c.want)
		}
	}
	cyclic := nums(1)
	cyclic.Elems = append(cyclic.Elems, cyclic)
	if got := Inspect(cyclic); got != "[ 1, [Circular] ]" {
		t.Errorf("cyclic = %s", got)
	}
}

// TestFormatIsJSString: TO_STR is String(x), not console.log's inspect.
func TestFormatIsJSString(t *testing.T) {
	cases := []struct {
		v    Value
		want string
	}{
		{math.Copysign(0, -1), "0"},
		{big.NewInt(10), "10"},
		{&Array{Elems: []Value{float64(1), nil, strs("a", "b")}}, "1,,a,b"},
	}
	for _, c := range cases {
		if got := Format(c.v); got != c.want {
			t.Errorf("Format(%v) = %q, want %q", c.v, got, c.want)
		}
	}
	if !strings.Contains(joinArgs([]Value{"a", strs("b")}), "a [ 'b' ]") {
		t.Error("console.log must inspect arrays")
	}
}

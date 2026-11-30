package vm

import (
	"math"
	"strings"
	"testing"
)

// TestCompactAndBoxedAgree runs every array native on the compact and the
// boxed form of the same numbers: the result, and the receiver afterwards,
// must print the same.
func TestCompactAndBoxedAgree(t *testing.T) {
	nan, negZero := math.NaN(), math.Copysign(0, -1)
	cases := []struct {
		native   string
		receiver []float64
		rest     []Value
		want     string
		after    string // the receiver afterwards, when the native mutates it
	}{
		{"Array.pop", []float64{1, negZero}, nil, "-0", "[ 1 ]"},
		{"Array.pop", nil, nil, "null", "[]"},
		{"Array.shift", []float64{1, 2}, nil, "1", "[ 2 ]"},
		{"Array.unshift", []float64{1, 2}, vals(float64(9)), "3", "[ 9, 1, 2 ]"},
		{"Array.at", []float64{1, 2}, vals(float64(-1)), "2", ""},
		{"Array.slice", []float64{1, 2, 3}, vals(float64(1)), "[ 2, 3 ]", ""},
		{"Array.indexOf", []float64{1, nan}, vals(nan), "-1", ""},
		{"Array.indexOf", []float64{1, 2}, vals("2"), "-1", ""},
		{"Array.includes", []float64{1, nan}, vals(nan), "true", ""},
		{"Array.includes", []float64{0}, vals(negZero), "true", ""},
		{"Array.includes", []float64{1}, vals("1"), "false", ""},
		{"Array.lastIndexOf", []float64{2, 1, 2}, vals(float64(2)), "2", ""},
		{"Array.join", []float64{1, nan}, vals("-"), "'1-NaN'", ""},
		{"Array.reverse", []float64{1, 2, 3}, nil, "[ 3, 2, 1 ]", ""},
		{"Array.fill", []float64{1, 2}, vals(float64(7)), "[ 7, 7 ]", ""},
		{"Array.sortNumbers", []float64{3, nan, 1}, nil, "[ 1, 3, NaN ]", ""},
		{"Array.reduce", []float64{5}, nil, "5", ""},
		{"Array.reduceRight", []float64{5, 6}, nil, "6", ""},
		{"Array.lastIndexOf", []float64{0, 1, 0}, vals(negZero), "2", ""},
		{"Array.shift", nil, nil, "null", "[]"},
		{"Array.unshift", nil, vals(float64(5)), "1", "[ 5 ]"},
		{"Array.at", []float64{1, 2}, vals(float64(5)), "null", ""},
		{"Array.sortNumbers", []float64{0, negZero, 1}, nil, "[ 0, -0, 1 ]", ""},
	}
	for _, c := range cases {
		for _, a := range []*Array{nums(c.receiver...), boxed(c.receiver...)} {
			got := show(call(t, c.native, append([]Value{Ref(a)}, c.rest...)...))
			if got != c.want {
				t.Errorf("%s on %v (compact %v) = %s, want %s", c.native, c.receiver, a.compact(), got, c.want)
			}
			if c.after != "" && Inspect(Ref(a)) != c.after {
				t.Errorf("%s on %v (compact %v): receiver %s, want %s", c.native, c.receiver, a.compact(), Inspect(Ref(a)), c.after)
			}
		}
	}
	for _, c := range []struct {
		other   *Array
		compact bool
	}{{nums(4), true}, {boxed(4), false}} {
		r := asArr(call(t, "Array.concat", Ref(nums(1, 2)), Ref(c.other)))
		if Inspect(Ref(r)) != "[ 1, 2, 4 ]" || r.compact() != c.compact {
			t.Errorf("concat = %s compact %v, want compact %v", Inspect(Ref(r)), r.compact(), c.compact)
		}
	}
	if !asArr(call(t, "Array.slice", Ref(nums(1)), Num(1))).compact() {
		t.Error("an empty slice of a compact array must stay compact")
	}
	grown := nums()
	call(t, "Array.unshift", Ref(grown), Num(5))
	if !grown.compact() {
		t.Error("unshift onto an empty compact array must stay compact")
	}
	for _, a := range []*Array{nums(), boxed()} {
		_, err := builtinNatives["Array.reduce"].fn(nil, []Value{Ref(a)})
		if err == nil || err.Error() != "reduce of an empty array with no initial value" {
			t.Errorf("reduce of empty (compact %v): err = %v", a.compact(), err)
		}
	}
}

// A native traps, never panics, when a non-number is bound for a number[].
func TestNativeRejectsNonNumberOnCompact(t *testing.T) {
	for _, name := range []string{"Array.unshift", "Array.fill"} {
		a := nums(1)
		_, err := builtinNatives[name].fn(nil, []Value{Ref(a), Str("x")})
		if err == nil || !strings.Contains(err.Error(), "cannot store string in a number[]") {
			t.Errorf("%s: err = %v", name, err)
		}
		if got := show(Ref(a)); got != "[ 1 ]" {
			t.Errorf("%s: receiver changed to %s", name, got)
		}
	}
}

func TestJSONNumberArraysAreCompact(t *testing.T) {
	m := &Machine{heap: newHeap()}
	n, err := scanJSON("[1,2]")
	if err != nil {
		t.Fatal(err)
	}
	num := &jsonSchema{Kind: "n"}
	for _, c := range []struct {
		schema  *jsonSchema
		compact bool
	}{
		{&jsonSchema{Kind: "a", Elems: []*jsonSchema{num}}, true},
		{&jsonSchema{Kind: "a", Elems: []*jsonSchema{{Kind: "u", Elems: []*jsonSchema{num, {Kind: "z"}}}}}, false},
		{&jsonSchema{Kind: "t", Elems: []*jsonSchema{num, num}}, false},
	} {
		v := m.build(c.schema, n)
		if asArr(v).compact() != c.compact {
			t.Errorf("schema %s: compact %v, want %v", c.schema.Kind, asArr(v).compact(), c.compact)
		}
		var sb strings.Builder
		if _, err := stringifyValue(&sb, v, "", "", nil); err != nil || sb.String() != "[1,2]" {
			t.Errorf("stringify = %s, %v", sb.String(), err)
		}
	}
}

package vm

import (
	"math"
	"testing"
)

func arr(vs ...Value) Value { return Ref(&Array{Elems: vs}) }

func TestSameValueIsObjectIs(t *testing.T) {
	nan := Num(math.NaN())
	if !sameValue(nan, nan) {
		t.Error("NaN must be the same value as NaN")
	}
	if sameValue(Num(0), Num(math.Copysign(0, -1))) {
		t.Error("+0 and -0 differ")
	}
	if !sameValue(Str("a"), Str("a")) || sameValue(Str("a"), Str("b")) {
		t.Error("strings compare by text")
	}
	if sameValue(arr(Num(1)), arr(Num(1))) {
		t.Error("two arrays are two values")
	}
}

func TestDeepEqualArraysAndCycles(t *testing.T) {
	if !DeepEqual(arr(Num(1), arr(Str("x"))), arr(Num(1), arr(Str("x"))), false) {
		t.Error("equal nested arrays")
	}
	if DeepEqual(arr(Num(1)), arr(Num(1), Num(2)), false) || DeepEqual(arr(Num(1)), arr(Num(2)), true) {
		t.Error("different arrays")
	}
	a := &Array{}
	a.Elems = []Value{Ref(a)}
	b := &Array{}
	b.Elems = []Value{Ref(b)}
	if !DeepEqual(Ref(a), Ref(b), false) {
		t.Error("equal cycles must terminate and compare equal")
	}
}

func TestPrettyMultiline(t *testing.T) {
	if got := Pretty(arr(Num(1), Str("a")), false); got != `[ 1, "a" ]` {
		t.Errorf("one line: %q", got)
	}
	if got := Pretty(arr(Num(1)), true); got != "[\n  1,\n]" {
		t.Errorf("multi line: %q", got)
	}
}

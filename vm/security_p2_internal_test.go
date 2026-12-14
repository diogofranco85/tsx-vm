package vm

import (
	"strconv"
	"strings"
	"testing"
)

// Array.join and String() follow nesting without recursion cost per level
// that copies, stop at maxJoinDepth, and keep the cycle rule.
func TestJoinArrayBounded(t *testing.T) {
	nest := func(depth int) *Array {
		a := &Array{Elems: []Value{Str("x")}}
		for i := 0; i < depth; i++ {
			a = &Array{Elems: []Value{Ref(a), Str("y")}}
		}
		return a
	}
	if s, err := joinArray(nest(3), ","); err != nil || s != "x,y,y,y" {
		t.Errorf("shallow: %q %v", s, err)
	}
	if _, err := joinArray(nest(maxJoinDepth+5), ","); err == nil || !strings.Contains(err.Error(), "nesting") {
		t.Errorf("deep: %v", err)
	}
	cyc := &Array{Elems: []Value{Str("a"), Null}}
	cyc.Elems[1] = Ref(cyc)
	if s, err := joinArray(cyc, "-"); err != nil || s != "a-" {
		t.Errorf("cycle: %q %v", s, err)
	}
	big := &Array{Elems: []Value{Str("x"), Str("x")}}
	if _, err := joinLimit(big, strings.Repeat("s", 100), 50, errStringLength); err != errStringLength {
		t.Errorf("limit: %v", err)
	}
}

// ${A}${A} chains double every level: the expansion stops at the cap.
func TestDotenvExpansionBomb(t *testing.T) {
	pairs := []EnvPair{{Key: "V0", Value: "xxxxxxxxxxxxxxxx", Expand: true}}
	for i := 1; i < 40; i++ {
		prev := "${V" + strconv.Itoa(i-1) + "}"
		pairs = append(pairs, EnvPair{Key: "V" + strconv.Itoa(i), Value: prev + prev, Expand: true})
	}
	_, err := ExpandDotenv(pairs, func(string) (string, bool) { return "", false }, false)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("err = %v", err)
	}
}

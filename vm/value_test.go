package vm

import (
	"math"
	"math/big"
	"testing"
	"unsafe"
)

func TestValueAPIRoundTrips(t *testing.T) {
	a := &Array{}
	checks := []struct {
		name string
		ok   bool
	}{
		{"-0 keeps its sign", math.Signbit(asNum(Num(math.Copysign(0, -1))))},
		{"NaN survives", math.IsNaN(asNum(Num(math.NaN())))},
		{"max int64", asI64(I64(math.MaxInt64)) == math.MaxInt64},
		{"utf-8 string", asStr(Str("é😀")) == "é😀"},
		{"null kind", kindOf(Null) == KindNull},
		{"nil pointer is null", isNull(Ref((*Object)(nil)))},
		{"array kind", kindOf(Ref(&Array{})) == KindArray},
		{"tdz", isTDZ(tdz) && !isTDZ(Null)},
		{"null is null", sameRef(Null, Null)},
		{"same array", sameRef(Ref(a), Ref(a)) && !sameRef(Ref(a), Ref(&Array{}))},
		{"string ===", strictEqual(Str("a"), Str("a"))},
		{"NaN !== NaN", !strictEqual(Num(math.NaN()), Num(math.NaN()))},
		{"sameValueZero NaN", sameValueZero(Num(math.NaN()), Num(math.NaN()))},
		{"bigint ===", strictEqual(Big(big.NewInt(5)), Big(big.NewInt(5)))},
	}
	for _, c := range checks {
		if !c.ok {
			t.Errorf("%s failed", c.name)
		}
	}
}

func TestValueIs16Bytes(t *testing.T) {
	if n := unsafe.Sizeof(Value{}); n != 16 {
		t.Fatalf("Sizeof(Value) = %d, want 16", n)
	}
}

func TestZeroValueIsNull(t *testing.T) {
	if !isNull(Value{}) || kindOf(make([]Value, 3)[1]) != KindNull || Inspect(Value{}) != "null" {
		t.Fatal("the zero Value is not null")
	}
}

var valueSink Value

func TestScalarsDoNotAllocate(t *testing.T) {
	n := testing.AllocsPerRun(1000, func() {
		valueSink = Num(1.5)
		valueSink = Bool(true)
		valueSink = I64(7)
	})
	if n != 0 {
		t.Fatalf("scalars allocate %v times per run", n)
	}
}

func TestNumberKeepsEveryBit(t *testing.T) {
	for _, x := range []float64{math.Copysign(0, -1), math.Float64frombits(0x7ff8000000000001), math.Inf(1), math.SmallestNonzeroFloat64} {
		if got := math.Float64bits(asNum(Num(x))); got != math.Float64bits(x) {
			t.Errorf("bits %#x became %#x", math.Float64bits(x), got)
		}
	}
}

func TestWrongKindReadPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("asNum on a string did not panic")
		}
	}()
	asNum(Str("x"))
}

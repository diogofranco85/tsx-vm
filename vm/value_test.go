package vm

import (
	"math"
	"math/big"
	"testing"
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

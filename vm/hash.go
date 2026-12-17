package vm

import (
	"math"
)

// Hash natives (stage 13): the primitive under Map and Set. Hash.key turns a
// value into a comparable Go key with SameValueZero semantics for primitives
// (NaN equals NaN, -0 equals 0) and identity for objects, so the TSX-VM side
// can keep an ordinary bucket table of numbers.
//
// ponytail: the key is computed by the host and compared in TSX-VM through a
// bucket of equal-hash candidates, because a native may not call back into
// the interpreter. Hash.code is only a hash; Hash.same decides equality.

func init() {
	register(map[string]NativeFunc{
		"Hash.code": func(m *Machine, a []Value) (Value, error) { return Num(float64(hashCode(m, a[0]))), nil },
		"Hash.same": func(_ *Machine, a []Value) (Value, error) { return Bool(sameValueZero(a[0], a[1])), nil },
		// Record.text is the toString of a record: what console.log prints.
		"Record.text": func(_ *Machine, a []Value) (Value, error) { return Str(Inspect(a[0])), nil },
	}, true)
}

// hashCode is a 32-bit hash consistent with sameValueZero.
func hashCode(m *Machine, v Value) uint32 {
	switch kindOf(v) {
	case KindNull:
		return 0x9e3779b1
	case KindBool:
		if asBool(v) {
			return 1
		}
		return 2
	case KindNumber:
		x := asNum(v)
		if math.IsNaN(x) {
			return 0x7ff80000
		}
		if x == 0 {
			return 0 // -0 and 0 are the same key
		}
		b := math.Float64bits(x)
		return mix(uint32(b) ^ uint32(b>>32)*0x85ebca6b)
	case KindI32:
		return mix(uint32(asI32(v)))
	case KindI64:
		x := asI64(v)
		return mix(uint32(x) ^ uint32(x>>32)*0x85ebca6b)
	case KindString:
		x := asStr(v)
		h := uint32(2166136261)
		for i := 0; i < len(x); i++ {
			h = (h ^ uint32(x[i])) * 16777619
		}
		return h
	case KindBigint:
		x := asBig(v)
		return mix(uint32(x.Int64()) ^ uint32(x.BitLen()))
	}
	// Anything else is a heap value with identity: number it on first use.
	if h := header(v); h != nil {
		if h.id == 0 {
			m.hashIDs++
			h.id = m.hashIDs
		}
		return mix(h.id)
	}
	return 0
}

func mix(h uint32) uint32 {
	h ^= h >> 16
	h *= 0x7feb352d
	h ^= h >> 15
	h *= 0x846ca68b
	h ^= h >> 16
	return h
}

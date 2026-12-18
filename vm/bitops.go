package vm

import "math/big"

// bitwise runs BIT_AND, BIT_OR, BIT_XOR, BIT_NOT, SHL, SHR and USHR on the
// type of the operands: i32 and i64 wrap at their width, number follows
// JavaScript (ToInt32 operands, a shift count masked to 5 bits, a float64
// result) and bigint is arbitrary precision in two's complement. The verifier
// proves both operands share one of those types.
func (m *Machine) bitwise(op Opcode) error {
	if op == OpBitNot {
		switch v := m.pop(); kindOf(v) {
		case KindI32:
			m.push(I32(^asI32(v)))
		case KindNumber:
			m.push(Num(float64(^toInt32(asNum(v)))))
		case KindBigint:
			return m.pushAlloc(Big(new(big.Int).Not(asBig(v))))
		default:
			m.push(I64(^asI64(v)))
		}
		return nil
	}
	b, a := m.pop(), m.pop()
	switch kindOf(b) {
	case KindI32:
		x, y := asI32(a), asI32(b)
		m.push(I32(bitI32(op, x, y)))
	case KindNumber:
		x, y := toInt32(asNum(a)), toInt32(asNum(b))
		if op == OpUshr {
			m.push(Num(float64(uint32(x) >> (uint32(y) & 31))))
		} else {
			m.push(Num(float64(bitI32(op, x, y))))
		}
	case KindBigint:
		return m.bitBig(op, asBig(a), asBig(b))
	default:
		x, y := asI64(a), asI64(b)
		var r int64
		switch op {
		case OpBitAnd:
			r = x & y
		case OpBitOr:
			r = x | y
		case OpBitXor:
			r = x ^ y
		case OpShl:
			r = x << (uint64(y) & 63)
		case OpShr:
			r = x >> (uint64(y) & 63)
		default:
			r = int64(uint64(x) >> (uint64(y) & 63))
		}
		m.push(I64(r))
	}
	return nil
}

func bitI32(op Opcode, x, y int32) int32 {
	switch op {
	case OpBitAnd:
		return x & y
	case OpBitOr:
		return x | y
	case OpBitXor:
		return x ^ y
	case OpShl:
		return x << (uint32(y) & 31)
	case OpShr:
		return x >> (uint32(y) & 31)
	}
	return int32(uint32(x) >> (uint32(y) & 31))
}

func (m *Machine) bitBig(op Opcode, a, b *big.Int) error {
	r := new(big.Int)
	switch op {
	case OpBitAnd:
		r.And(a, b)
	case OpBitOr:
		r.Or(a, b)
	case OpBitXor:
		r.Xor(a, b)
	case OpUshr:
		return m.trapKind(KindTypeError, "BigInts have no unsigned right shift, use >> instead")
	default:
		// a << b shifts left by b; a >> b is a << -b. A negative count
		// flips the direction, as in JavaScript.
		left := new(big.Int).Set(b)
		if op == OpShr {
			left.Neg(left)
		}
		if left.Sign() >= 0 {
			if a.Sign() != 0 {
				if !left.IsUint64() || left.Uint64() > maxBigBits {
					return m.trapKind(KindRangeError, "Maximum BigInt size exceeded")
				}
				if err := m.bigFits(uint64(a.BitLen()) + left.Uint64()); err != nil {
					return err
				}
				r.Lsh(a, uint(left.Uint64()))
			}
		} else if n := left.Neg(left); n.IsUint64() && n.Uint64() < 1<<40 {
			r.Rsh(a, uint(n.Uint64()))
		} else if a.Sign() < 0 {
			r.SetInt64(-1)
		}
	}
	return m.pushAlloc(Big(r))
}

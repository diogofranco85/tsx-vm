package vm

import (
	"math"
	"math/rand"
)

// mathNatives are the Math functions. Go's math package already follows
// IEEE-754 the way JavaScript does (signed zeros, NaN, infinities); only round,
// pow, min, max and hypot need JS-specific code.
//
// ponytail: sin, cos, exp and friends come from Go, which can differ from V8's
// fdlibm in the last bit for some inputs. Port fdlibm if exact parity matters.
var mathNatives = map[string]NativeFunc{
	"Math.abs":    unary(math.Abs),
	"Math.floor":  unary(math.Floor),
	"Math.ceil":   unary(math.Ceil),
	"Math.round":  unary(jsRound),
	"Math.trunc":  unary(math.Trunc),
	"Math.sign":   unary(jsSign),
	"Math.sqrt":   unary(math.Sqrt),
	"Math.cbrt":   unary(math.Cbrt),
	"Math.exp":    unary(math.Exp),
	"Math.log":    unary(math.Log),
	"Math.log2":   unary(math.Log2),
	"Math.log10":  unary(jsLog10),
	"Math.sin":    unary(math.Sin),
	"Math.cos":    unary(math.Cos),
	"Math.tan":    unary(math.Tan),
	"Math.asin":   unary(math.Asin),
	"Math.acos":   unary(math.Acos),
	"Math.atan":   unary(math.Atan),
	"Math.atan2":  binaryNum(math.Atan2),
	"Math.pow":    binaryNum(jsPow),
	"Math.hypot":  variadic(jsHypot),
	"Math.min":    variadic(func(xs []float64) float64 { return fold(xs, math.Inf(1), math.Min) }),
	"Math.max":    variadic(func(xs []float64) float64 { return fold(xs, math.Inf(-1), math.Max) }),
	"Math.random": func(*Machine, []Value) (Value, error) { return Num(rand.Float64()), nil },
}

func unary(f func(float64) float64) NativeFunc {
	return func(_ *Machine, args []Value) (Value, error) { return Num(f(asNum(args[0]))), nil }
}

func binaryNum(f func(a, b float64) float64) NativeFunc {
	return func(_ *Machine, args []Value) (Value, error) {
		return Num(f(asNum(args[0]), asNum(args[1]))), nil
	}
}

func variadic(f func([]float64) float64) NativeFunc {
	return func(_ *Machine, args []Value) (Value, error) {
		xs := make([]float64, len(args))
		for i, a := range args {
			xs[i] = asNum(a)
		}
		return Num(f(xs)), nil
	}
}

// fold applies math.Min or math.Max, which already propagate NaN and order
// -0 below +0 the way Math.min and Math.max do.
func fold(xs []float64, start float64, f func(a, b float64) float64) float64 {
	for _, x := range xs {
		start = f(start, x)
	}
	return start
}

// jsRound rounds halves toward +Infinity. Comparing x with its floor, rather
// than computing floor(x + 0.5), keeps 0.49999999999999994 at 0: the addition
// would round up to 1. A negative input that rounds to zero gives -0, as in JS.
func jsRound(x float64) float64 {
	r := math.Floor(x)
	if x-r >= 0.5 {
		r++
	}
	if r == 0 && x < 0 {
		return math.Copysign(0, -1)
	}
	return r
}

func jsSign(x float64) float64 {
	switch {
	case x > 0:
		return 1
	case x < 0:
		return -1
	}
	return x // NaN, +0 and -0 are their own sign
}

// jsLog10 snaps to an exact integer at powers of ten, where Go's
// log(x)*(1/ln 10) is off by one ulp (math.Log10(1e15) is 14.999999999999998).
func jsLog10(x float64) float64 {
	r := math.Log10(x)
	if n := math.Round(r); n != r && math.Abs(n) <= 22 && math.Pow(10, n) == x {
		return n
	}
	return r
}

// jsPow is JavaScript's Number::exponentiate, which differs from C and Go
// where the base's magnitude is 1 and the exponent is infinite or NaN: Go
// returns 1, JavaScript NaN.
func jsPow(x, y float64) float64 {
	if math.IsNaN(y) || (math.IsInf(y, 0) && math.Abs(x) == 1) {
		return math.NaN()
	}
	return math.Pow(x, y)
}

// jsHypot is Math.hypot over any number of arguments: an infinity wins over
// NaN, and scaling by the largest magnitude avoids overflow.
func jsHypot(xs []float64) float64 {
	largest, sawNaN := 0.0, false
	for _, x := range xs {
		switch {
		case math.IsInf(x, 0):
			return math.Inf(1)
		case math.IsNaN(x):
			sawNaN = true
		default:
			largest = math.Max(largest, math.Abs(x))
		}
	}
	if sawNaN {
		return math.NaN()
	}
	if largest == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range xs {
		r := x / largest
		sum += r * r
	}
	return largest * math.Sqrt(sum)
}

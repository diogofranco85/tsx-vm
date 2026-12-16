package vm

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
)

var numberNatives = map[string]NativeFunc{
	"Number.fromString":    strToNum(jsNumber),
	"Number.fromBigInt":    func(_ *Machine, a []Value) (Value, error) { return Num(bigToFloat(asBig(a[0]))), nil },
	"Number.parseInt":      numParseInt,
	"Number.parseFloat":    strToNum(jsParseFloat),
	"Number.isNaN":         numPredicate(math.IsNaN),
	"Number.isFinite":      numPredicate(isFinite),
	"Number.isInteger":     numPredicate(isInteger),
	"Number.isSafeInteger": numPredicate(func(x float64) bool { return isInteger(x) && math.Abs(x) <= 1<<53-1 }),
	"Number.toFixed":       numToFixed,
	"BigInt.fromString":    bigFromString,
}

func strToNum(f func(string) float64) NativeFunc {
	return func(_ *Machine, a []Value) (Value, error) { return Num(f(asStr(a[0]))), nil }
}

func numPredicate(f func(float64) bool) NativeFunc {
	return func(_ *Machine, a []Value) (Value, error) { return Bool(f(asNum(a[0]))), nil }
}

func isFinite(x float64) bool  { return !math.IsNaN(x) && !math.IsInf(x, 0) }
func isInteger(x float64) bool { return isFinite(x) && x == math.Trunc(x) }

// digitValue is the value of an ASCII digit or letter in bases up to 36, or
// 36 for anything else.
func digitValue(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'z':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'Z':
		return int(c-'A') + 10
	}
	return 36
}

// isDigits reports whether s is non-empty and every byte is a digit in radix.
func isDigits(s string, radix int) bool {
	return s != "" && digitPrefix(s, radix) == len(s)
}

// digitPrefix is the length of the longest prefix of s made of radix digits.
func digitPrefix(s string, radix int) int {
	i := 0
	for i < len(s) && digitValue(s[i]) < radix {
		i++
	}
	return i
}

// parseDigits converts validated digits exactly, so the float is the nearest
// one (ties to even), as JavaScript requires for every radix.
func parseDigits(digits string, radix int) *big.Int {
	b, _ := new(big.Int).SetString(digits, radix)
	return b
}

// maxBigParseDigits bounds the digits of a bigint parsed in a radix that is
// not a power of two: Go's conversion is quadratic (1e6 digits took 4 s), so
// the cap keeps one parse near 0.2 s. A power of two radix is linear and only
// meets maxBigBits.
const maxBigParseDigits = 200_000

// bigDigitsErr reports, before anything is parsed, whether digits in radix
// would make a bigint over the caps (leading zeros do not count).
func bigDigitsErr(digits string, radix int) error {
	n := len(strings.TrimLeft(digits, "0"))
	pow2 := radix&(radix-1) == 0
	if float64(n)*math.Log2(float64(radix)) > maxBigBits || !pow2 && n > maxBigParseDigits {
		return rangeError("Maximum BigInt size exceeded")
	}
	return nil
}

// bigFromDigits is parseDigits under the caps of bigDigitsErr.
func bigFromDigits(digits string, radix int) (*big.Int, error) {
	if err := bigDigitsErr(digits, radix); err != nil {
		return nil, err
	}
	return parseDigits(digits, radix), nil
}

// floatFromDigits is the number the digits denote, for parseInt and
// Number("0x..."): a run whose value is beyond the float range is Infinity
// without being converted (the conversion is quadratic in the digits).
func floatFromDigits(digits string, radix int) float64 {
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return 0
	}
	if float64(len(digits)-1)*math.Log2(float64(radix)) >= 1100 {
		return math.Inf(1)
	}
	return bigToFloat(parseDigits(digits, radix))
}

func bigToFloat(b *big.Int) float64 {
	f, _ := new(big.Float).SetInt(b).Float64()
	return f
}

// radixPrefix recognizes 0x, 0o and 0b in either case.
func radixPrefix(s string) (radix int, rest string) {
	if len(s) > 2 && s[0] == '0' {
		switch s[1] {
		case 'x', 'X':
			return 16, s[2:]
		case 'o', 'O':
			return 8, s[2:]
		case 'b', 'B':
			return 2, s[2:]
		}
	}
	return 10, s
}

// scanDecimal returns the length of the longest prefix of s that is an
// unsigned StrDecimalLiteral: Infinity, or digits with an optional fraction
// and exponent. 0 means there is none.
func scanDecimal(s string) int {
	if strings.HasPrefix(s, "Infinity") {
		return len("Infinity")
	}
	intLen := digitPrefix(s, 10)
	i, fracLen := intLen, 0
	if i < len(s) && s[i] == '.' {
		fracLen = digitPrefix(s[i+1:], 10)
		i += 1 + fracLen
	}
	if intLen+fracLen == 0 {
		return 0
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if n := digitPrefix(s[j:], 10); n > 0 {
			i = j + n
		}
	}
	return i
}

// parseDecimal converts a literal scanDecimal accepted, with its sign.
// Overflow yields an infinity and underflow zero, as in JavaScript.
func parseDecimal(lit string) float64 {
	f, err := strconv.ParseFloat(lit, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return math.NaN()
	}
	return f
}

func signLen(s string) int {
	if s != "" && (s[0] == '+' || s[0] == '-') {
		return 1
	}
	return 0
}

// jsNumber is Number(string): surrounding whitespace is ignored, "" is 0,
// 0x/0o/0b take no sign, and anything left over makes the result NaN.
func jsNumber(s string) float64 {
	s = strings.TrimFunc(s, isJSSpace)
	if s == "" {
		return 0
	}
	if radix, digits := radixPrefix(s); radix != 10 {
		if !isDigits(digits, radix) {
			return math.NaN()
		}
		return floatFromDigits(digits, radix)
	}
	sign := signLen(s)
	if n := scanDecimal(s[sign:]); n == 0 || sign+n != len(s) {
		return math.NaN()
	}
	return parseDecimal(s)
}

// jsParseFloat parses the longest decimal prefix after leading whitespace.
func jsParseFloat(s string) float64 {
	s = strings.TrimLeftFunc(s, isJSSpace)
	sign := signLen(s)
	n := scanDecimal(s[sign:])
	if n == 0 {
		return math.NaN()
	}
	return parseDecimal(s[:sign+n])
}

// numParseInt is parseInt(s, radix?): the longest run of digits after
// whitespace and a sign, with 0x stripped when the radix is 16 or omitted.
func numParseInt(_ *Machine, a []Value) (Value, error) {
	s := strings.TrimLeftFunc(asStr(a[0]), isJSSpace)
	neg := strings.HasPrefix(s, "-")
	s = s[signLen(s):]

	radix := int(toInt32(optNum(a, 1, 0)))
	stripPrefix := radix == 0 || radix == 16
	if radix == 0 {
		radix = 10
	}
	if radix < 2 || radix > 36 {
		return Num(math.NaN()), nil
	}
	if stripPrefix && len(s) >= 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') {
		s, radix = s[2:], 16
	}
	n := digitPrefix(s, radix)
	if n == 0 {
		return Num(math.NaN()), nil
	}
	v := floatFromDigits(s[:n], radix)
	if neg {
		v = -v
	}
	return Num(v), nil
}

// toInt32 is ECMAScript ToInt32: truncate, then wrap modulo 2^32.
func toInt32(x float64) int32 {
	if !isFinite(x) {
		return 0
	}
	return int32(uint32(int64(math.Mod(math.Trunc(x), 1<<32))))
}

// numToFixed is Number.prototype.toFixed. It rounds the exact binary value of
// x, picking the larger magnitude on a tie, which is why (1.005).toFixed(2) is
// "1.00": 1.005 is really 1.00499999999999989...
func numToFixed(_ *Machine, a []Value) (Value, error) {
	x := asNum(a[0])
	digits := toInteger(optNum(a, 1, 0))
	if digits < 0 || digits > 100 {
		return Null, rangeError("toFixed() digits argument must be between 0 and 100")
	}
	if !isFinite(x) || math.Abs(x) >= 1e21 {
		return Str(Format(Num(x))), nil
	}
	f := int(digits)
	sign := ""
	if x < 0 {
		sign, x = "-", -x
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(f)), nil)
	r := new(big.Rat).SetFloat64(x)
	r.Mul(r, new(big.Rat).SetInt(scale))
	r.Add(r, big.NewRat(1, 2))
	n := new(big.Int).Quo(r.Num(), r.Denom()) // floor, since r > 0

	text := n.String()
	if f == 0 {
		return Str(sign + text), nil
	}
	if len(text) <= f {
		text = strings.Repeat("0", f+1-len(text)) + text
	}
	return Str(sign + text[:len(text)-f] + "." + text[len(text)-f:]), nil
}

// bigFromString is BigInt(string): like Number(string) but integers only.
func bigFromString(_ *Machine, a []Value) (Value, error) {
	raw := asStr(a[0])
	s := strings.TrimFunc(raw, isJSSpace)
	if s == "" {
		return Big(new(big.Int)), nil
	}
	if radix, digits := radixPrefix(s); radix != 10 {
		if isDigits(digits, radix) {
			b, err := bigFromDigits(digits, radix)
			if err != nil {
				return Null, err
			}
			return Big(b), nil
		}
	} else if sign := signLen(s); isDigits(s[sign:], 10) {
		b, err := bigFromDigits(s[sign:], 10)
		if err != nil {
			return Null, err
		}
		if s[0] == '-' {
			b.Neg(b)
		}
		return Big(b), nil
	}
	return Null, syntaxError("cannot convert %q to bigint", raw)
}

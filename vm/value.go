package vm

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Array is the runtime form of every T[]. Arrays are reference types: two
// values holding the same *Array alias one another, which EQ_REF observes.
//
// ponytail: elements are boxed Values on the Go heap and Go's GC owns them.
// The stage-11 collector replaces this with a VM heap that honours the
// NEW_ARRAY/ARRAY_LIT repr byte.
type Array struct{ Elems []Value }

// Closure is a function value: code plus the captured upvalues, each a
// copied value or a *Cell shared with the frame that declared it.
//
// ponytail: closures and cells live on the Go heap and Go's GC owns them,
// like arrays; the stage-11 collector takes them over.
type Closure struct {
	Fn *Function
	Up []Value
}

// Cell is a heap box for a variable captured by a closure and assigned
// after the capture, shared by the frame and every closure over it. It
// starts uninitialized; name is for the temporal-dead-zone trap.
type Cell struct {
	V    Value
	name string
}

// functionName is how console.log shows a closure, like Node.
func functionName(c *Closure) string {
	if c.Fn.Name == "" || strings.HasPrefix(c.Fn.Name, "<") {
		return "[Function (anonymous)]"
	}
	return "[Function: " + c.Fn.Name + "]"
}

// Format is JavaScript's String(x), which TO_STR implements: -0 is "0", a
// bigint has no "n" suffix, and an array is its elements joined with ",".
func Format(v Value) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case float64:
		return FormatNumber(x)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case bool:
		return strconv.FormatBool(x)
	case string:
		return x
	case *big.Int:
		return x.String()
	case *Array:
		return joinArray(x, ",", nil)
	case *Object:
		return "[object Object]"
	default:
		return "<unprintable>"
	}
}

// typeofKind is JavaScript's typeof of a runtime value; null is "object".
func typeofKind(v Value) TypeofKind {
	switch v.(type) {
	case string:
		return TypeofString
	case float64, int32, int64:
		return TypeofNumber
	case *big.Int:
		return TypeofBigint
	case bool:
		return TypeofBoolean
	case *Closure:
		return TypeofFunction
	}
	return TypeofObject
}

// joinArray is Array.prototype.join: null elements become "", nested arrays
// join with ",", and an array reached again through itself contributes "" the
// way JavaScript's cycle detection does.
func joinArray(a *Array, sep string, path []*Array) string {
	for _, p := range path {
		if p == a {
			return ""
		}
	}
	path = append(path, a)
	parts := make([]string, len(a.Elems))
	for i, e := range a.Elems {
		switch x := e.(type) {
		case nil:
		case *Array:
			parts[i] = joinArray(x, ",", path)
		default:
			parts[i] = Format(x)
		}
	}
	return strings.Join(parts, sep)
}

// Inspect renders a value the way Node's console.log does: a top-level string
// is raw, -0 is "-0", a bigint ends in "n", and arrays print as
// `[ 1, 'a', [ 2 ] ]` with quoted strings.
//
// ponytail: always one line. Node wraps past 72 columns and elides past 100
// items; add both when programs print large arrays.
func Inspect(v Value) string {
	if s, ok := v.(string); ok {
		return s
	}
	// An Error prints its stack, as in Node.
	if o, ok := v.(*Object); ok && isError(o.Shape) {
		return errorText(o)
	}
	return inspectNested(v, nil)
}

func inspectNested(v Value, path []Value) string {
	switch x := v.(type) {
	case string:
		return quoteJS(x)
	case float64:
		if x == 0 && math.Signbit(x) {
			return "-0"
		}
		return FormatNumber(x)
	case *big.Int:
		return x.String() + "n"
	case *Array:
		return inspectArray(x, path)
	case *Closure:
		return functionName(x)
	case *Object:
		if isError(x.Shape) {
			// ponytail: Node prints a nested Error's stack over several
			// lines; output stays one line, so it shows `[Name: message]`.
			return "[" + errorHeader(x) + "]"
		}
		return inspectObject(x, path)
	default:
		return Format(v)
	}
}

func inspectArray(a *Array, path []Value) string {
	for _, p := range path {
		if p == Value(a) {
			return "[Circular]"
		}
	}
	if len(a.Elems) == 0 {
		return "[]"
	}
	path = append(path, a)
	parts := make([]string, len(a.Elems))
	for i, e := range a.Elems {
		parts[i] = inspectNested(e, path)
	}
	return "[ " + strings.Join(parts, ", ") + " ]"
}

// quoteJS quotes a string the way Node's util.inspect does: single quotes by
// default, double quotes when the text has a ' but no ", backticks when it has
// both but no `, and escapes for control characters.
func quoteJS(s string) string {
	q := byte('\'')
	if strings.IndexByte(s, '\'') >= 0 {
		switch {
		case strings.IndexByte(s, '"') < 0:
			q = '"'
		case strings.IndexByte(s, '`') < 0:
			q = '`'
		}
	}
	var sb strings.Builder
	sb.WriteByte(q)
	for _, r := range s {
		switch {
		case r == rune(q) || r == '\\':
			sb.WriteByte('\\')
			sb.WriteRune(r)
		case r == '\b':
			sb.WriteString(`\b`)
		case r == '\t':
			sb.WriteString(`\t`)
		case r == '\n':
			sb.WriteString(`\n`)
		case r == '\f':
			sb.WriteString(`\f`)
		case r == '\r':
			sb.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			sb.WriteString(`\x` + strings.ToUpper(strconv.FormatInt(int64(r)|0x100, 16)[1:]))
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte(q)
	return sb.String()
}

// strictEqual is === on runtime values: numbers by IEEE-754 (so NaN is never
// equal), bigints by value, arrays by identity, everything else by Go ==.
func strictEqual(a, b Value) bool {
	if x, ok := a.(*big.Int); ok {
		y, ok := b.(*big.Int)
		return ok && x.Cmp(y) == 0
	}
	return a == b
}

// sameValueZero is strictEqual except that NaN equals NaN, which is what
// Array.prototype.includes uses.
func sameValueZero(a, b Value) bool {
	if x, ok := a.(float64); ok && math.IsNaN(x) {
		y, ok := b.(float64)
		return ok && math.IsNaN(y)
	}
	return strictEqual(a, b)
}

// isASCII reports whether s is pure ASCII, where a byte offset and a UTF-16
// index coincide.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// LessUTF16 orders strings by UTF-16 code units, as JavaScript's < does. Byte
// order on UTF-8 is code point order, which differs from UTF-16 order only
// where an astral character (a surrogate pair, 0xD800-0xDFFF) meets a BMP
// character at or above 0xE000, so only the first differing rune needs care.
func LessUTF16(a, b string) bool {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	if i == len(a) || i == len(b) {
		return len(a) < len(b)
	}
	// Back up to the start of the rune containing the first differing byte.
	for i > 0 && !utf8.RuneStart(a[i]) {
		i--
	}
	ra, _ := utf8.DecodeRuneInString(a[i:])
	rb, _ := utf8.DecodeRuneInString(b[i:])
	return utf16Key(ra) < utf16Key(rb)
}

// utf16Key maps a rune so that integer order is UTF-16 order: a surrogate
// pair (0xD800-0xDBFF first) sorts below the BMP characters from 0xE000 up.
func utf16Key(r rune) rune {
	if r >= 0xe000 && r <= 0xffff {
		return r + 0x110000
	}
	return r
}

// isJSSpace is JavaScript's WhiteSpace plus LineTerminator, the set trim and
// Number() strip. It differs from unicode.IsSpace: U+FEFF is in, U+0085 out.
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// toInteger is ToIntegerOrInfinity: NaN becomes 0 and the rest truncates
// toward zero (so -0 becomes 0).
func toInteger(x float64) float64 {
	if math.IsNaN(x) {
		return 0
	}
	return math.Trunc(x) + 0
}

// relativeIndex resolves a slice-style position: negative counts from the
// end, and the result is clamped to [0, n].
func relativeIndex(x float64, n int) int {
	rel := toInteger(x)
	if rel < 0 {
		return int(math.Max(float64(n)+rel, 0))
	}
	return int(math.Min(rel, float64(n)))
}

// clampIndex truncates x like toInteger and clamps it to [0, n].
func clampIndex(x float64, n int) int {
	return int(math.Min(math.Max(toInteger(x), 0), float64(n)))
}

// checkIndex validates an element index for ARRAY_GET, ARRAY_SET and
// String.index: it must be an integer in [0, n).
func checkIndex(x float64, n int, what string) (int, error) {
	if x != math.Trunc(x) || math.IsInf(x, 0) {
		return 0, rangeError("index %s is not an integer", FormatNumber(x))
	}
	if x < 0 || x >= float64(n) {
		return 0, rangeError("index %s is out of range for %s of length %d", FormatNumber(x), what, n)
	}
	return int(x), nil
}

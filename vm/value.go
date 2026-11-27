package vm

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Kind is the dynamic kind of a Value. The bytecode is typed, so the
// interpreter rarely asks; the collector, printing and natives over unions do.
type Kind uint8

const (
	KindNull Kind = iota
	KindNumber
	KindBool
	KindI32
	KindI64
	KindTDZ
	KindString
	KindBigint
	KindArray
	KindObject
	KindClosure
	KindCell
	KindPromise
	KindBytes
)

// uninitialized marks a global or cell whose declaration has not run yet. It
// is distinct from null, which is an ordinary value a variable can hold.
type uninitialized struct{}

// Null is the zero Value; tdz marks a declaration that has not run yet.
var (
	Null Value
	tdz  Value = uninitialized{}
)

// Every Value is built and read through the functions below, so the
// representation lives in this file alone.

func Num(f float64) Value  { return f }
func Str(s string) Value   { return s }
func Bool(b bool) Value    { return b }
func I32(v int32) Value    { return v }
func I64(v int64) Value    { return v }
func Big(b *big.Int) Value { return b }

type heapPtr interface {
	*Array | *Object | *Closure | *Cell | *Promise | *Bytes
}

// Ref wraps a heap pointer; a nil pointer is Null.
func Ref[T heapPtr](p T) Value {
	if p == nil {
		return Null
	}
	return p
}

func kindOf(v Value) Kind {
	switch v.(type) {
	case nil:
		return KindNull
	case float64:
		return KindNumber
	case bool:
		return KindBool
	case int32:
		return KindI32
	case int64:
		return KindI64
	case uninitialized:
		return KindTDZ
	case string:
		return KindString
	case *big.Int:
		return KindBigint
	case *Array:
		return KindArray
	case *Object:
		return KindObject
	case *Closure:
		return KindClosure
	case *Cell:
		return KindCell
	case *Promise:
		return KindPromise
	case *Bytes:
		return KindBytes
	}
	panic("vm: value of unknown kind")
}

func isNull(v Value) bool { return v == nil }

func isTDZ(v Value) bool {
	_, ok := v.(uninitialized)
	return ok
}

// sameRef is identity (EQ_REF): the same reference, or both null.
func sameRef(a, b Value) bool { return a == b }

// The asX readers panic on the wrong kind, as a type assertion did.

func asNum(v Value) float64      { return v.(float64) }
func asStr(v Value) string       { return v.(string) }
func asBool(v Value) bool        { return v.(bool) }
func asI32(v Value) int32        { return v.(int32) }
func asI64(v Value) int64        { return v.(int64) }
func asBig(v Value) *big.Int     { return v.(*big.Int) }
func asArr(v Value) *Array       { return v.(*Array) }
func asObj(v Value) *Object      { return v.(*Object) }
func asClosure(v Value) *Closure { return v.(*Closure) }
func asCell(v Value) *Cell       { return v.(*Cell) }
func asPromise(v Value) *Promise { return v.(*Promise) }
func asBytes(v Value) *Bytes     { return v.(*Bytes) }

// The tryX readers are the checked form of `x, ok := v.(T)`.

func tryNum(v Value) (float64, bool) {
	x, ok := v.(float64)
	return x, ok
}

func tryStr(v Value) (string, bool) {
	x, ok := v.(string)
	return x, ok
}

func tryObj(v Value) (*Object, bool) {
	x, ok := v.(*Object)
	return x, ok
}

func tryArr(v Value) (*Array, bool) {
	x, ok := v.(*Array)
	return x, ok
}

func tryClosure(v Value) (*Closure, bool) {
	x, ok := v.(*Closure)
	return x, ok
}

func tryBytes(v Value) (*Bytes, bool) {
	x, ok := v.(*Bytes)
	return x, ok
}

// Array is the runtime form of every T[]. Arrays are reference types: two
// values holding the same *Array alias one another, which EQ_REF observes.
//
// The VM heap (heap.go) registers every Array and the collector frees it.
type Array struct {
	gcHeader
	Elems []Value
}

// Closure is a function value: code plus the captured upvalues, each a
// copied value or a *Cell shared with the frame that declared it.
type Closure struct {
	gcHeader
	Fn *Function
	Up []Value
}

// Cell is a heap box for a variable captured by a closure and assigned
// after the capture, shared by the frame and every closure over it. It
// starts uninitialized; name is for the temporal-dead-zone trap.
type Cell struct {
	gcHeader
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
	switch kindOf(v) {
	case KindNull:
		return "null"
	case KindNumber:
		return FormatNumber(asNum(v))
	case KindI32:
		return strconv.FormatInt(int64(asI32(v)), 10)
	case KindI64:
		return strconv.FormatInt(asI64(v), 10)
	case KindBool:
		return strconv.FormatBool(asBool(v))
	case KindString:
		return asStr(v)
	case KindBigint:
		return asBig(v).String()
	case KindArray:
		return joinArray(asArr(v), ",", nil)
	case KindObject:
		return "[object Object]"
	default:
		return "<unprintable>"
	}
}

// typeofKind is JavaScript's typeof of a runtime value; null is "object".
func typeofKind(v Value) TypeofKind {
	switch kindOf(v) {
	case KindString:
		return TypeofString
	case KindNumber, KindI32, KindI64:
		return TypeofNumber
	case KindBigint:
		return TypeofBigint
	case KindBool:
		return TypeofBoolean
	case KindClosure:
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
		switch kindOf(e) {
		case KindNull:
		case KindArray:
			parts[i] = joinArray(asArr(e), ",", path)
		default:
			parts[i] = Format(e)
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
	if s, ok := tryStr(v); ok {
		return s
	}
	// An Error prints its stack, as in Node.
	if o, ok := tryObj(v); ok && isError(o.Shape) {
		return errorText(o)
	}
	return inspectNested(v, nil)
}

func inspectNested(v Value, path []Value) string {
	switch kindOf(v) {
	case KindString:
		return quoteJS(asStr(v))
	case KindNumber:
		x := asNum(v)
		if x == 0 && math.Signbit(x) {
			return "-0"
		}
		return FormatNumber(x)
	case KindBigint:
		return asBig(v).String() + "n"
	case KindArray:
		return inspectArray(asArr(v), path)
	case KindClosure:
		return functionName(asClosure(v))
	case KindPromise:
		return inspectPromise(asPromise(v), path)
	case KindObject:
		x := asObj(v)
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
		if sameRef(p, Ref(a)) {
			return "[Circular]"
		}
	}
	if len(a.Elems) == 0 {
		return "[]"
	}
	path = append(path, Ref(a))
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
	if kindOf(a) == KindBigint {
		return kindOf(b) == KindBigint && asBig(a).Cmp(asBig(b)) == 0
	}
	return a == b
}

// sameValueZero is strictEqual except that NaN equals NaN, which is what
// Array.prototype.includes uses.
func sameValueZero(a, b Value) bool {
	if x, ok := tryNum(a); ok && math.IsNaN(x) {
		y, ok := tryNum(b)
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

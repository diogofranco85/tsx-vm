package vm

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
	"unsafe"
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
	KindGen
)

// Value is a runtime value: a 16-byte tagged word, built and read only
// through this file. p == nil is null. A scalar (number, boolean, i32, i64,
// tdz) points p at a static per-kind sentinel header and keeps its payload in
// bits, so it never allocates. Every other value points p at its object,
// whose first field is a gcHeader carrying the kind. p only ever holds nil or
// a pointer to a live Go object, so Go's collector sees it. The bytecode is
// typed, so the interpreter never inspects a kind to decide what an
// instruction means; the asX readers only unbox what the opcode guarantees.
type Value struct {
	bits uint64
	p    unsafe.Pointer
}

// gcHeader is embedded first in every heap value: kind (byte 0) is how
// kindOf reads the kind through p; marked is the collector's mark bit and
// reg records that the heap's registry already holds the value (a bigint
// constant starts with reg set so it never enters the registry).
type gcHeader struct {
	kind        Kind
	marked, reg bool
	// id is the identity hash of Hash.code, assigned on first use.
	id uint32
}

func (h *gcHeader) mark() bool {
	was := h.marked
	h.marked = true
	return !was
}

// header returns the header of a collectable value, or nil (scalars and
// strings, which stay outside the registry).
func header(v Value) *gcHeader {
	switch kindOf(v) {
	case KindArray, KindObject, KindClosure, KindCell, KindPromise, KindBytes, KindBigint, KindGen:
		return (*gcHeader)(v.p)
	}
	return nil
}

// strBox is an immutable string. It stays outside the heap registry and has
// no identity, as a Go string did.
//
// ponytail: every non-empty string allocates its box; a {data pointer,
// length} encoding would not, at the cost of a second tag scheme. Add it
// when a benchmark shows the box.
type strBox struct {
	gcHeader
	s string
	// UTF-16 index cache, filled on first use by ustrOf (the VM is
	// single-threaded and strings are immutable, so it is safe):
	// 0 unknown, 1 ASCII, 2 non-ASCII with units.
	// ponytail: the units are not counted by --max-memory (strBox is outside
	// the registry); they cost at most 2 bytes per code unit while the box lives.
	state uint8
	units []uint16
}

// bigBox is a bigint; it enters the heap registry like an array.
type bigBox struct {
	gcHeader
	v *big.Int
}

// The sentinels scalars point at; only their address and kind matter.
var (
	numTag  = gcHeader{kind: KindNumber}
	boolTag = gcHeader{kind: KindBool}
	i32Tag  = gcHeader{kind: KindI32}
	i64Tag  = gcHeader{kind: KindI64}
	tdzTag  = gcHeader{kind: KindTDZ}

	emptyStr = &strBox{gcHeader: gcHeader{kind: KindString}}
)

// Null is the zero Value; tdz marks a global or cell whose declaration has
// not run yet, distinct from null, which a variable can hold.
var (
	Null Value
	tdz  = Value{p: unsafe.Pointer(&tdzTag)}
)

// Every Value is built and read through the functions below, so the
// representation lives in this file alone.

func Num(f float64) Value { return Value{math.Float64bits(f), unsafe.Pointer(&numTag)} }
func I32(v int32) Value   { return Value{uint64(v), unsafe.Pointer(&i32Tag)} }
func I64(v int64) Value   { return Value{uint64(v), unsafe.Pointer(&i64Tag)} }

func Bool(b bool) Value {
	v := Value{p: unsafe.Pointer(&boolTag)}
	if b {
		v.bits = 1
	}
	return v
}

func Str(s string) Value {
	if s == "" {
		return Value{p: unsafe.Pointer(emptyStr)}
	}
	return Value{p: unsafe.Pointer(&strBox{gcHeader: gcHeader{kind: KindString}, s: s})}
}

// Big wraps a bigint; a nil pointer is Null.
func Big(b *big.Int) Value {
	if b == nil {
		return Null
	}
	return Value{p: unsafe.Pointer(&bigBox{gcHeader{kind: KindBigint}, b})}
}

// bigConst is Big for a pool constant: its box never enters the registry.
func bigConst(b *big.Int) Value {
	return Value{p: unsafe.Pointer(&bigBox{gcHeader{kind: KindBigint, reg: true}, b})}
}

type heapPtr interface {
	*Array | *Object | *Closure | *Cell | *Promise | *Bytes | *Gen
}

// Ref wraps a heap pointer; a nil pointer is Null. It stamps the kind on the
// pointee's header (idempotent), so no literal has to.
func Ref[T heapPtr](p T) Value {
	if p == nil {
		return Null
	}
	var k Kind
	switch any(p).(type) {
	case *Array:
		k = KindArray
	case *Object:
		k = KindObject
	case *Closure:
		k = KindClosure
	case *Cell:
		k = KindCell
	case *Promise:
		k = KindPromise
	case *Bytes:
		k = KindBytes
	case *Gen:
		k = KindGen
	}
	ptr := unsafe.Pointer(p)
	(*gcHeader)(ptr).kind = k
	return Value{p: ptr}
}

func kindOf(v Value) Kind {
	if v.p == nil {
		return KindNull
	}
	return (*gcHeader)(v.p).kind
}

func isNull(v Value) bool { return v.p == nil }
func isTDZ(v Value) bool  { return v.p == unsafe.Pointer(&tdzTag) }

// sameRef is identity (EQ_REF): the same reference, or both null.
func sameRef(a, b Value) bool { return a == b }

var kindNames = [...]string{
	KindNull: "Null", KindNumber: "Num", KindBool: "Bool", KindI32: "I32",
	KindI64: "I64", KindTDZ: "TDZ", KindString: "Str", KindBigint: "Big",
	KindArray: "Array", KindObject: "Object", KindClosure: "Closure",
	KindCell: "Cell", KindPromise: "Promise", KindBytes: "Bytes", KindGen: "Gen",
}

// kindMismatch is the panic value of a typed read of the wrong kind. It can
// only come from a bug (the checker types every read); safeExec turns it into
// a TypeError trap with the stack trace instead of a host crash.
type kindMismatch string

// want panics with a kindMismatch unless v has kind k.
func want(v Value, k Kind) {
	if kindOf(v) != k {
		panic(kindMismatch("internal: " + kindNames[k] + " read on " + kindNames[kindOf(v)]))
	}
}

// The asX readers panic on the wrong kind, as a type assertion did.

func asNum(v Value) float64 {
	if v.p != unsafe.Pointer(&numTag) {
		want(v, KindNumber)
	}
	return math.Float64frombits(v.bits)
}

func asStr(v Value) string       { want(v, KindString); return (*strBox)(v.p).s }
func asBool(v Value) bool        { want(v, KindBool); return v.bits != 0 }
func asI32(v Value) int32        { want(v, KindI32); return int32(v.bits) }
func asI64(v Value) int64        { want(v, KindI64); return int64(v.bits) }
func asBig(v Value) *big.Int     { want(v, KindBigint); return (*bigBox)(v.p).v }
func asArr(v Value) *Array       { want(v, KindArray); return (*Array)(v.p) }
func asObj(v Value) *Object      { want(v, KindObject); return (*Object)(v.p) }
func asClosure(v Value) *Closure { want(v, KindClosure); return (*Closure)(v.p) }
func asCell(v Value) *Cell       { want(v, KindCell); return (*Cell)(v.p) }
func asPromise(v Value) *Promise { want(v, KindPromise); return (*Promise)(v.p) }
func asBytes(v Value) *Bytes     { want(v, KindBytes); return (*Bytes)(v.p) }
func asGen(v Value) *Gen         { want(v, KindGen); return (*Gen)(v.p) }

// The tryX readers are the checked form of `x, ok := v.(T)`.

func tryNum(v Value) (float64, bool) {
	if v.p != unsafe.Pointer(&numTag) {
		return 0, false
	}
	return math.Float64frombits(v.bits), true
}

func tryStr(v Value) (string, bool) {
	if kindOf(v) != KindString {
		return "", false
	}
	return (*strBox)(v.p).s, true
}

func tryObj(v Value) (*Object, bool) {
	if kindOf(v) != KindObject {
		return nil, false
	}
	return (*Object)(v.p), true
}

func tryArr(v Value) (*Array, bool) {
	if kindOf(v) != KindArray {
		return nil, false
	}
	return (*Array)(v.p), true
}

func tryClosure(v Value) (*Closure, bool) {
	if kindOf(v) != KindClosure {
		return nil, false
	}
	return (*Closure)(v.p), true
}

func tryBytes(v Value) (*Bytes, bool) {
	if kindOf(v) != KindBytes {
		return nil, false
	}
	return (*Bytes)(v.p), true
}

// Array is the runtime form of every T[]. Arrays are reference types: two
// values holding the same *Array alias one another, which EQ_REF observes.
//
// The VM heap (heap.go) registers every Array and the collector frees it.
//
// A number[] is stored compact, as nums: 8 bytes a slot and no pointers for
// the Go collector to scan. Exactly one of Elems and nums is non-nil, or both
// are nil for an empty general array; an empty compact array has nums = []
// (non-nil), so the form survives popping to zero.
type Array struct {
	gcHeader
	Elems []Value   // general form
	nums  []float64 // compact form
}

// newNumArray is a compact array of n zeros.
func newNumArray(n int) *Array { return &Array{nums: make([]float64, n)} }

func (a *Array) compact() bool { return a.nums != nil }

func (a *Array) Len() int {
	if a.nums != nil {
		return len(a.nums)
	}
	return len(a.Elems)
}

func (a *Array) At(i int) Value {
	if a.nums != nil {
		return Num(a.nums[i])
	}
	return a.Elems[i]
}

// Slots is the elements as values: a fresh boxed copy of the compact form,
// or Elems itself.
func (a *Array) Slots() []Value {
	if a.nums == nil {
		return a.Elems
	}
	s := make([]Value, len(a.nums))
	for i, x := range a.nums {
		s[i] = Num(x)
	}
	return s
}

// slotBytes is what one element costs in --gc-stats.
func (a *Array) slotBytes() int {
	if a.nums != nil {
		return 8
	}
	return slotSize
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
		s, _ := joinArray(asArr(v), ",") // ponytail: past the nesting or size bound String() keeps what was built; Array.join throws
		return s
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

// maxJoinDepth bounds the nesting join and String() follow.
const maxJoinDepth = 10000

// joinArray is Array.prototype.join: null elements become "", nested arrays
// join with ",", and an array reached again through itself contributes "" the
// way JavaScript's cycle detection does. It writes into one builder (nesting
// is linear, not a copy per level), detects cycles with a set, and fails past
// maxJoinDepth levels or maxStringUnits bytes.
func joinArray(a *Array, sep string) (string, error) {
	return joinLimit(a, sep, maxStringUnits, errStringLength)
}

// joinLimit is joinArray with its own size bound and the error to fail with.
func joinLimit(a *Array, sep string, limit int, tooBig error) (string, error) {
	var sb strings.Builder
	err := joinInto(&sb, a, sep, map[*Array]struct{}{}, 0, limit, tooBig)
	return sb.String(), err
}

func joinInto(sb *strings.Builder, a *Array, sep string, open map[*Array]struct{}, depth, limit int, tooBig error) error {
	if _, cyc := open[a]; cyc {
		return nil
	}
	if depth > maxJoinDepth {
		return rangeError("maximum nesting depth exceeded")
	}
	open[a] = struct{}{}
	defer delete(open, a)
	for i, n := 0, a.Len(); i < n; i++ {
		if i > 0 {
			sb.WriteString(sep)
		}
		e := a.At(i)
		switch kindOf(e) {
		case KindNull:
		case KindArray:
			if err := joinInto(sb, asArr(e), ",", open, depth+1, limit, tooBig); err != nil {
				return err
			}
		default:
			sb.WriteString(Format(e))
		}
		if sb.Len() > limit {
			return tooBig
		}
	}
	return nil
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

// maxInspectDepth is how many containers deep Inspect prints, as Node's
// default `depth: 2`: a container nested deeper shows as [Object], [Array] or
// [ClassName]. It also keeps the printer's recursion (and its cycle scan of
// path) bounded on adversarial nesting.
const maxInspectDepth = 2

func inspectNested(v Value, path []Value) string {
	if len(path) > maxInspectDepth {
		switch kindOf(v) {
		case KindArray:
			if asArr(v).Len() > 0 {
				return "[Array]"
			}
		case KindObject:
			if x := asObj(v); !isError(x.Shape) && len(x.Fields) > 0 {
				if x.Shape.Info.Kind == TypeClass {
					return "[" + x.Shape.Info.Name + "]"
				}
				return "[Object]"
			}
		}
	}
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
	if a.Len() == 0 {
		return "[]"
	}
	path = append(path, Ref(a))
	parts := make([]string, a.Len())
	for i := range parts {
		parts[i] = inspectNested(a.At(i), path)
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
// equal and -0 equals 0), strings by content, bigints by value, the other
// scalars by payload and heap values by identity.
func strictEqual(a, b Value) bool {
	k := kindOf(a)
	if k != kindOf(b) {
		return false
	}
	switch k {
	case KindNumber:
		return asNum(a) == asNum(b)
	case KindString:
		return asStr(a) == asStr(b)
	case KindBigint:
		return asBig(a).Cmp(asBig(b)) == 0
	case KindNull, KindBool, KindI32, KindI64, KindTDZ:
		return a.bits == b.bits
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

package compiler

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Type is a TSX-VM type. The low byte is the kind, bit 8 marks `T | null`
// and, for arrays, the bits above index the element type in an interned
// table. Interning keeps Type comparable with ==, so array types are equal
// exactly when their element types are, which is what invariance needs.
type Type int

const (
	kindMask Type = 0xff
	// nullBit marks `T | null`. TypeNull itself never carries it.
	nullBit   Type = 1 << 8
	elemShift      = 9
)

const (
	TypeInvalid Type = iota
	// TypeNumber is IEEE-754 float64, exactly like TypeScript's number.
	TypeNumber
	// TypeI32 and TypeI64 are explicit two's-complement integers. They are
	// opt-in: no expression produces them without an annotation or a
	// conversion, so `7 / 2` stays 3.5.
	TypeI32
	TypeI64
	// TypeBigInt is an arbitrary-precision integer, written `10n`.
	TypeBigInt
	TypeBool
	TypeString
	TypeNull
	TypeVoid
	// typeArray is the kind of every `T[]`; ArrayOf builds the full type.
	typeArray
	// typeFunc is the kind of every function type; FuncOf builds it.
	typeFunc
	// typeObject is the kind of every structural object type: an object
	// type literal, an interface, or the type of an object literal.
	typeObject
	// typeClass is the kind of every class type, which is nominal.
	typeClass
	// typeUnion is the kind of a union of two or more members, none of them
	// null (nullability is the null bit, as for any type); UnionOf builds it.
	typeUnion
	// typeLiteral is the kind of a literal type: "a", 1, true, or an enum
	// member, which is a literal of its own enum (spec/types.md §4).
	typeLiteral
	// TypeNever is the empty type: what a variable narrowed to nothing has.
	TypeNever
	// typeTuple is the kind of a tuple `[A, B]`; TupleOf builds it. At
	// runtime a tuple is an array.
	typeTuple
	// typePromise is the kind of every `Promise<T>`; PromiseOf builds it.
	typePromise
	// typeROArray is the kind of `readonly T[]`: an array nothing may write
	// through. At runtime it is an ordinary array (stage 20).
	typeROArray
)

var typeNames = map[Type]string{
	TypeInvalid: "<invalid>",
	TypeNumber:  "number",
	TypeI32:     "i32",
	TypeI64:     "i64",
	TypeBigInt:  "bigint",
	TypeBool:    "boolean",
	TypeString:  "string",
	TypeNull:    "null",
	TypeVoid:    "void",
	TypeNever:   "never",
}

// interned holds the element type of each T[] and the signature of each
// function type, indexed by the bits above elemShift. It is shared by every
// compilation in the process, hence the lock; it only grows by one entry per
// distinct type.
var interned = struct {
	sync.Mutex
	elems     []Type
	arrays    map[Type]Type
	roArrays  map[Type]Type
	promises  map[Type]Type
	sigs      []funcSig
	funcIndex map[string]Type
	objs      []*objInfo
	objIndex  map[string]Type
	unions    [][]Type
	unionIdx  map[string]Type
	lits      []litInfo
	litIdx    map[string]Type
	tuples    [][]Type
	tupleIdx  map[string]Type
}{arrays: map[Type]Type{}, roArrays: map[Type]Type{}, promises: map[Type]Type{}, funcIndex: map[string]Type{}, objIndex: map[string]Type{}, unionIdx: map[string]Type{},
	litIdx: map[string]Type{}, tupleIdx: map[string]Type{}}

// UnionOf is the union of ms, flattened, deduplicated and sorted so that
// equal unions are one Type. A null member makes the result nullable, never
// members vanish, and a literal next to its base is absorbed by it
// (`"a" | string` is string). One member is just that member; none is never.
func UnionOf(ms []Type) Type {
	var flat []Type
	nullable := false
	for _, m := range ms {
		for _, p := range m.parts() {
			if p == TypeNull {
				nullable = true
			} else if !containsType(flat, p) {
				flat = append(flat, p)
			}
		}
	}
	var out []Type
	for _, p := range flat {
		if !p.IsLiteral() || !containsType(flat, p.litBase()) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return typeLess(out[i], out[j]) })
	var t Type
	switch len(out) {
	case 0:
		if nullable {
			return TypeNull
		}
		return TypeNever
	case 1:
		t = out[0]
	default:
		t = internUnion(out)
	}
	if nullable {
		t = t.OrNull()
	}
	return t
}

func internUnion(out []Type) Type {
	var key strings.Builder
	for _, m := range out {
		key.WriteString(strconv.Itoa(int(m)) + ",")
	}
	interned.Lock()
	defer interned.Unlock()
	if t, ok := interned.unionIdx[key.String()]; ok {
		return t
	}
	t := Type(len(interned.unions))<<elemShift | typeUnion
	interned.unions = append(interned.unions, out)
	interned.unionIdx[key.String()] = t
	return t
}

func containsType(ts []Type, t Type) bool {
	for _, x := range ts {
		if x == t {
			return true
		}
	}
	return false
}

// typeLess orders union members so that a union prints the same way in
// every compilation: primitives first, then literals (an enum's in
// declaration order), then the other types by name.
func typeLess(a, b Type) bool {
	if ra, rb := sortRank(a), sortRank(b); ra != rb {
		return ra < rb
	}
	if a.IsLiteral() {
		la, lb := a.lit(), b.lit()
		switch {
		case la.enum != lb.enum && (la.enum == nil || lb.enum == nil):
			return la.enum == nil
		case la.enum != lb.enum:
			return la.enum.name < lb.enum.name
		case la.enum != nil:
			return la.order < lb.order
		case la.base == TypeNumber:
			return la.num < lb.num
		case la.base == TypeString:
			return la.str < lb.str
		}
		return !la.b && lb.b
	}
	if sa, sb := a.String(), b.String(); sa != sb {
		return sa < sb
	}
	return a < b
}

func sortRank(t Type) int {
	switch k := t & kindMask; {
	case k == typeLiteral:
		return 100 + int(t.litBase())
	case k < typeArray || k == TypeNever:
		return int(k)
	default:
		return 200 + int(k)
	}
}

// IsUnion reports a union type, nullable or not.
func (t Type) IsUnion() bool { return t&kindMask == typeUnion }

// Members lists the members of a union, none of them null.
func (t Type) Members() []Type {
	interned.Lock()
	defer interned.Unlock()
	return interned.unions[t>>elemShift]
}

// parts lists what a value of type t may be: a union's members, or t
// itself, plus null for a nullable type. never has no parts.
func (t Type) parts() []Type {
	var out []Type
	switch b := t.NonNull(); {
	case b == TypeNever || b == TypeNull:
	case b.IsUnion():
		out = append(out, b.Members()...)
	default:
		out = append(out, b)
	}
	if t.IsNullable() || t == TypeNull {
		out = append(out, TypeNull)
	}
	return out
}

// every reports whether f holds for every part of t.
func (t Type) every(f func(Type) bool) bool {
	for _, p := range t.parts() {
		if !f(p) {
			return false
		}
	}
	return true
}

// widen replaces literal types by their base, so `"a" | "b"` is string and
// `0 | 1 | null` is `number | null`. A union whose members widen to
// different types is returned unchanged.
func widen(t Type) Type {
	base := TypeInvalid
	for _, p := range t.parts() {
		if p == TypeNull {
			continue
		}
		if p.IsLiteral() {
			p = p.litBase()
		}
		if base != TypeInvalid && base != p {
			return t
		}
		base = p
	}
	if base == TypeInvalid {
		return t
	}
	if t.IsNullable() {
		return base.OrNull()
	}
	return base
}

// finite reports a type whose values can be listed: a union of literals,
// such as an enum. A switch over one can be exhaustive.
func finite(t Type) bool {
	return len(t.parts()) > 0 && t.every(Type.IsLiteral)
}

// litInfo describes a literal type: its base (number, string or boolean)
// and value, and for an enum member its enum, name and position.
type litInfo struct {
	base  Type
	str   string
	num   float64
	b     bool
	enum  *enumInfo
	name  string
	order int
}

// enumInfo is a declared enum. Its type is the union of its members'
// literal types, which are distinct from plain literals, so the enum is
// nominal.
type enumInfo struct {
	name    string
	typ     Type
	members map[string]Type
	names   []string
	// count is the number of distinct member values.
	count int
	// variants are the members of an enum with data, by name (stage 20);
	// nil for a plain enum.
	variants map[string]*variantInfo
}

// variantInfo is one variant of an enum with data: its fields, in order,
// and its object type `{ $tag: "Name"; fields }`.
type variantInfo struct {
	fields []string
	typ    Type
}

// literalType interns a literal type. An enum's members with one value
// share one type, named after the first of them.
func literalType(l litInfo) Type {
	if l.num == 0 {
		l.num = 0 // -0 and 0 are one literal
	}
	key := fmt.Sprintf("%d:%q:%s:%v:%p", l.base, l.str, strconv.FormatFloat(l.num, 'g', -1, 64), l.b, l.enum)
	interned.Lock()
	defer interned.Unlock()
	if t, ok := interned.litIdx[key]; ok {
		return t
	}
	t := Type(len(interned.lits))<<elemShift | typeLiteral
	interned.lits = append(interned.lits, l)
	interned.litIdx[key] = t
	return t
}

// literalNode is the literal type of a string, number or boolean literal.
func literalNode(e Expr) (Type, bool) {
	switch x := e.(type) {
	case *StringLit:
		return literalType(litInfo{base: TypeString, str: x.Value}), true
	case *NumberLit:
		return literalType(litInfo{base: TypeNumber, num: x.Value}), true
	case *BoolLit:
		return literalType(litInfo{base: TypeBool, b: x.Value}), true
	}
	return TypeInvalid, false
}

// IsLiteral reports a literal type.
func (t Type) IsLiteral() bool { return t&kindMask == typeLiteral }

func (t Type) lit() litInfo {
	interned.Lock()
	defer interned.Unlock()
	return interned.lits[t>>elemShift]
}

// litBase is number, string or boolean.
func (t Type) litBase() Type { return t.lit().base }

// sameValue reports two literal types holding the same runtime value,
// whatever enum they belong to.
func sameValue(a, b Type) bool {
	la, lb := a.lit(), b.lit()
	return la.base == lb.base && la.str == lb.str && la.num == lb.num && la.b == lb.b
}

func (l litInfo) String() string {
	switch {
	case l.enum != nil && l.enum.count == 1:
		return l.enum.name // a one-member enum's type is its member
	case l.enum != nil:
		return l.enum.name + "." + l.name
	case l.base == TypeString:
		return strconv.Quote(l.str)
	case l.base == TypeNumber:
		return vm.FormatNumber(l.num)
	}
	return strconv.FormatBool(l.b)
}

type funcSig struct {
	params []Type
	result Type
	// rest marks a function type whose last parameter is a rest parameter
	// (`(...xs: number[]) => R`): it is distinct from the one that takes
	// the array as an ordinary parameter, and a call packs the trailing
	// arguments.
	rest bool
}

// ArrayOf is `elem[]`.
func ArrayOf(elem Type) Type {
	interned.Lock()
	defer interned.Unlock()
	if t, ok := interned.arrays[elem]; ok {
		return t
	}
	t := Type(len(interned.elems))<<elemShift | typeArray
	interned.elems = append(interned.elems, elem)
	interned.arrays[elem] = t
	return t
}

// PromiseOf is `Promise<elem>`. Its element lives in the same table as an
// array's, so Elem works on both; elem may be void.
func PromiseOf(elem Type) Type {
	interned.Lock()
	defer interned.Unlock()
	if t, ok := interned.promises[elem]; ok {
		return t
	}
	t := Type(len(interned.elems))<<elemShift | typePromise
	interned.elems = append(interned.elems, elem)
	interned.promises[elem] = t
	return t
}

// IsPromise reports `Promise<T>` or `Promise<T> | null`.
func (t Type) IsPromise() bool { return t&kindMask == typePromise }

// FuncOf is `(params) => result`. Interning makes two function types equal
// exactly when their signatures are, which is the invariance of spec §7.
func FuncOf(params []Type, result Type) Type { return funcOf(params, result, false) }

// RestFuncOf is `(a, ...rest) => result`: params ends with the array or tuple
// the rest parameter collects.
func RestFuncOf(params []Type, result Type) Type { return funcOf(params, result, true) }

func funcOf(params []Type, result Type, rest bool) Type {
	var key strings.Builder
	if rest {
		key.WriteString("...")
	}
	for _, p := range params {
		key.WriteString(strconv.Itoa(int(p)))
		key.WriteByte(',')
	}
	key.WriteString(">" + strconv.Itoa(int(result)))
	interned.Lock()
	defer interned.Unlock()
	if t, ok := interned.funcIndex[key.String()]; ok {
		return t
	}
	t := Type(len(interned.sigs))<<elemShift | typeFunc
	interned.sigs = append(interned.sigs, funcSig{append([]Type{}, params...), result, rest})
	interned.funcIndex[key.String()] = t
	return t
}

// TupleOf is the tuple `[elems...]`, interned like a function type so two
// tuples are equal exactly when their element types are.
func TupleOf(elems []Type) Type {
	var key strings.Builder
	for _, e := range elems {
		key.WriteString(strconv.Itoa(int(e)))
		key.WriteByte(',')
	}
	interned.Lock()
	defer interned.Unlock()
	if t, ok := interned.tupleIdx[key.String()]; ok {
		return t
	}
	t := Type(len(interned.tuples))<<elemShift | typeTuple
	interned.tuples = append(interned.tuples, append([]Type{}, elems...))
	interned.tupleIdx[key.String()] = t
	return t
}

// IsTuple reports a tuple type, nullable or not.
func (t Type) IsTuple() bool { return t&kindMask == typeTuple }

// TupleElems lists a tuple's element types, by position.
func (t Type) TupleElems() []Type {
	interned.Lock()
	defer interned.Unlock()
	return interned.tuples[t>>elemShift]
}

// IsArray reports `T[]` or `T[] | null`.
func (t Type) IsArray() bool { return t&kindMask == typeArray || t&kindMask == typeROArray }

// IsReadonlyArray reports `readonly T[]`, which can be read but not written.
func (t Type) IsReadonlyArray() bool { return t&kindMask == typeROArray }

// ReadonlyArrayOf is `readonly elem[]`. It shares the element table with
// ArrayOf, so Elem works on both.
func ReadonlyArrayOf(elem Type) Type {
	interned.Lock()
	defer interned.Unlock()
	if t, ok := interned.roArrays[elem]; ok {
		return t
	}
	t := Type(len(interned.elems))<<elemShift | typeROArray
	interned.elems = append(interned.elems, elem)
	interned.roArrays[elem] = t
	return t
}

// IsFunc reports a function type, nullable or not.
func (t Type) IsFunc() bool { return t&kindMask == typeFunc }

// IsObject reports a structural object type, nullable or not.
func (t Type) IsObject() bool { return t&kindMask == typeObject }

// IsClass reports a class type, nullable or not.
func (t Type) IsClass() bool { return t&kindMask == typeClass }

// hasMembers reports a type whose values are objects with properties.
func (t Type) hasMembers() bool { return t.IsObject() || t.IsClass() }

// isObjectish reports a type whose values are objects: a class, a
// structural type, or a union of those.
func (t Type) isObjectish() bool {
	if t.IsUnion() {
		return t.NonNull().every(Type.isObjectish)
	}
	return t.hasMembers()
}

// isRef reports a type compared by identity: arrays, functions, objects and
// unions of those.
func (t Type) isRef() bool {
	if t.IsUnion() {
		return t.NonNull().every(Type.isRef)
	}
	return t.IsArray() || t.IsTuple() || t.IsFunc() || t.IsPromise() || t.hasMembers()
}

// isPrimitive reports a type TO_STR can print: a primitive, a literal or
// null, or a union of those.
func (t Type) isPrimitive() bool {
	return t.every(func(p Type) bool {
		return p.IsLiteral() || p == TypeNull || (p > TypeInvalid && p < TypeVoid)
	})
}

// classy reports a class or a union of classes, the types `?:` and array
// literals may mix into a union without an annotation.
func (t Type) classy() bool { return t.NonNull().every(Type.IsClass) && len(t.parts()) > 0 }

// Elem is the element type of an array type.
func (t Type) Elem() Type {
	interned.Lock()
	defer interned.Unlock()
	return interned.elems[t>>elemShift]
}

// Params and Result describe a function type.
func (t Type) Params() []Type {
	interned.Lock()
	defer interned.Unlock()
	return interned.sigs[t>>elemShift].params
}

// IsRestFunc reports a function type whose last parameter is a rest parameter.
func (t Type) IsRestFunc() bool {
	if !t.IsFunc() {
		return false
	}
	interned.Lock()
	defer interned.Unlock()
	return interned.sigs[t>>elemShift].rest
}

// Func is the function type of a signature.
func (s Signature) Func() Type { return funcOf(s.Params, s.Result, s.Rest) }

func (t Type) Result() Type {
	interned.Lock()
	defer interned.Unlock()
	return interned.sigs[t>>elemShift].result
}

// String prints a type the way it is written. A function type lists only
// its parameter types: `(number, string) => boolean`.
func (t Type) String() string { return t.str(false) }

// str is String; src writes a function type's parameters with names, so the text
// parses as a type (`(p0: number) => string`, for the .d.tsv of a library).
func (t Type) str(src bool) string {
	s := typeNames[t&kindMask]
	switch {
	case t.IsArray():
		e := t.Elem()
		s = e.str(src)
		if e.IsNullable() || e.IsFunc() || e.IsUnion() {
			s = "(" + s + ")"
		}
		s += "[]"
		if t.IsReadonlyArray() {
			s = "readonly " + s
		}
	case t.IsPromise():
		s = "Promise<" + t.Elem().str(src) + ">"
	case t.IsTuple():
		elems := t.TupleElems()
		parts := make([]string, len(elems))
		for i, e := range elems {
			parts[i] = e.str(src)
		}
		s = "[" + strings.Join(parts, ", ") + "]"
	case t.hasMembers():
		s = t.obj().String()
	case t.IsLiteral():
		s = t.lit().String()
	case t.IsUnion():
		s = unionString(t.Members(), src)
	case t.IsFunc():
		params := t.Params()
		parts := make([]string, len(params))
		for i, p := range params {
			parts[i] = p.str(src)
			if src {
				parts[i] = fmt.Sprintf("p%d: %s", i, parts[i])
			}
		}
		if t.IsRestFunc() {
			parts[len(parts)-1] = "..." + parts[len(parts)-1]
		}
		s = "(" + strings.Join(parts, ", ") + ") => " + t.Result().str(src)
		if t.IsNullable() {
			s = "(" + s + ")"
		}
	}
	if t.IsNullable() {
		s += " | null"
	}
	return s
}

// unionString prints a union, as the enum's name when it is exactly one
// enum's members.
func unionString(ms []Type, src bool) string {
	if e := ms[0]; e.IsLiteral() && e.lit().enum != nil && e.lit().enum.count == len(ms) {
		en := e.lit().enum
		same := true
		for _, m := range ms {
			same = same && m.IsLiteral() && m.lit().enum == en
		}
		if same {
			return en.name
		}
	}
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = m.str(src)
		if m.IsFunc() {
			parts[i] = "(" + parts[i] + ")"
		}
	}
	return strings.Join(parts, " | ")
}

// OrNull is `t | null`.
func (t Type) OrNull() Type {
	switch t {
	case TypeNever:
		return TypeNull
	case TypeNull, TypeVoid, TypeInvalid:
		return t
	}
	return t | nullBit
}

// NonNull drops `| null`; on any other type it is the identity.
func (t Type) NonNull() Type { return t &^ nullBit }

// IsNullable reports a `T | null` type. The type `null` alone is not
// nullable in this sense: it has no non-null part to narrow to.
func (t Type) IsNullable() bool { return t&nullBit != 0 }

// assignable reports whether a value of type from can be stored where to is
// expected (spec/types.md §9). Without coercions the widenings are into
// `T | null`, from a class to its bases, and from an object to a structural
// type it satisfies. Arrays and function types are invariant: their element,
// parameter and result types must be equivalent, so `string[]` does not
// widen to `(string | null)[]`.
func assignable(from, to Type) bool { return assignableIn(from, to, map[typePair]bool{}) }

type typePair struct{ from, to Type }

func assignableIn(from, to Type, seen map[typePair]bool) bool {
	if from == to || from == TypeNever || (to == typeOpaque && from != TypeVoid) {
		return true
	}
	if to.IsNullable() {
		return from == TypeNull || assignableIn(from.NonNull(), to.NonNull(), seen)
	}
	if from.IsNullable() {
		return false
	}
	if from.IsUnion() {
		for _, m := range from.Members() {
			if !assignableIn(m, to, seen) {
				return false
			}
		}
		return true
	}
	switch {
	case to.IsUnion():
		for _, m := range to.Members() {
			undo := snapshot(seen)
			if assignableIn(from, m, seen) {
				return true
			}
			undo() // a failed branch must not leave its assumptions behind
		}
		return false
	case from.IsLiteral():
		return to == from.litBase()
	case from.IsArray() && to.IsArray():
		// A mutable array may be read through a readonly view, never the
		// other way round.
		return (to.IsReadonlyArray() || !from.IsReadonlyArray()) && equivalentIn(from.Elem(), to.Elem(), seen)
	case from.IsPromise() && to.IsPromise():
		// Invariant like an array, except that Promise<never> (what
		// Promise.reject returns) is a promise of anything.
		return from.Elem() == TypeNever || equivalentIn(from.Elem(), to.Elem(), seen)
	case from.IsTuple() && to.IsTuple():
		// Invariant, like arrays: a tuple is a mutable array at runtime.
		fe, te := from.TupleElems(), to.TupleElems()
		if len(fe) != len(te) {
			return false
		}
		for i := range fe {
			if !equivalentIn(fe[i], te[i], seen) {
				return false
			}
		}
		return true
	case from.IsFunc() && to.IsFunc():
		fp, tp := from.Params(), to.Params()
		if len(fp) != len(tp) || from.IsRestFunc() != to.IsRestFunc() || !equivalentIn(from.Result(), to.Result(), seen) {
			return false
		}
		for i := range fp {
			if !equivalentIn(fp[i], tp[i], seen) {
				return false
			}
		}
		return true
	case to.IsClass():
		return from.IsClass() && from.obj().class.extends(to.obj().class)
	case to.IsObject() && from.hasMembers():
		return structural(from, to, seen)
	}
	return false
}

// equivalent reports two types that are assignable both ways: the same type,
// or structural types with the same members.
func equivalent(a, b Type) bool { return equivalentIn(a, b, map[typePair]bool{}) }

func equivalentIn(a, b Type, seen map[typePair]bool) bool {
	return a == b || (assignableIn(a, b, seen) && assignableIn(b, a, seen))
}

// snapshot returns a function that drops every pair added to seen since: the
// coinductive assumptions of a failed attempt must not count as proofs for
// the next one.
func snapshot(seen map[typePair]bool) func() {
	before := make(map[typePair]bool, len(seen))
	for k := range seen {
		before[k] = true
	}
	return func() {
		for k := range seen {
			if !before[k] {
				delete(seen, k)
			}
		}
	}
}

// structural reports whether from has every member of the structural type
// to. A mutable member must have an equivalent type and stay mutable, since
// it may be written through either type; a readonly one may be narrower. A
// method member may be a method or a property holding an equivalent function.
// Optional members are no exception: they must exist, typed `T | null`, so
// assignability stays transitive and every view of an object agrees on it.
// A pair already under test counts as satisfied, which makes recursive
// interfaces work (the check is coinductive).
func structural(from, to Type, seen map[typePair]bool) bool {
	key := typePair{from, to}
	if seen[key] {
		return true
	}
	undo := snapshot(seen)
	seen[key] = true
	if structuralMismatch(from, to, seen) != "" {
		undo()
		return false
	}
	return true
}

// structuralMismatch describes the first member of to that from lacks or
// gets wrong, or returns "" when from satisfies to.
func structuralMismatch(from, to Type, seen map[typePair]bool) string {
	src := from.obj()
	for _, want := range to.obj().members {
		got, ok := src.member(want.Name)
		switch {
		case !ok:
			if k := src.class; k != nil {
				if g, st := k.accessors(want.Name); g != nil || st != nil {
					return fmt.Sprintf("'%s' is a getter or setter, which a structural type or interface cannot be satisfied by; use a field or a method", want.Name)
				}
			}
			return fmt.Sprintf("property '%s' is missing", want.Name)
		case want.Method:
			if !got.Type.IsFunc() || !equivalentIn(got.Type, want.Type, seen) {
				return fmt.Sprintf("method '%s' has type %s, not %s", want.Name, got.Type, want.Type)
			}
		case got.Method:
			return fmt.Sprintf("'%s' is a method, not a property", want.Name)
		case want.Readonly:
			if !assignableIn(got.Type, want.Type, seen) {
				return fmt.Sprintf("property '%s' has type %s, not %s", want.Name, got.Type, want.Type)
			}
		case got.Readonly:
			return fmt.Sprintf("property '%s' is readonly", want.Name)
		case !equivalentIn(got.Type, want.Type, seen):
			return fmt.Sprintf("property '%s' has type %s, not %s", want.Name, got.Type, want.Type)
		}
	}
	return ""
}

// member is one property or method of a structural type, or of a class as
// seen from outside it (its public members).
type member struct {
	Name     string
	Type     Type // `T | null` for an optional property
	Optional bool
	Readonly bool
	Method   bool
}

// objInfo describes an object type. A structural type lists its members; a
// class points at its declaration info and lists its public members once the
// class is complete.
type objInfo struct {
	name    string // "" for an anonymous object type
	members []member
	class   *classInfo
}

func (o *objInfo) member(name string) (member, bool) {
	for _, m := range o.members {
		if m.Name == name {
			return m, true
		}
	}
	return member{}, false
}

func (o *objInfo) String() string {
	if o.name != "" {
		return o.name
	}
	if len(o.members) == 0 {
		return "{}"
	}
	parts := make([]string, len(o.members))
	for i, m := range o.members {
		switch {
		case m.Method:
			ps := make([]string, len(m.Type.Params()))
			for k, p := range m.Type.Params() {
				ps[k] = p.String()
			}
			parts[i] = fmt.Sprintf("%s(%s): %s", m.Name, strings.Join(ps, ", "), m.Type.Result())
		case m.Optional:
			parts[i] = m.Name + "?: " + m.Type.NonNull().String()
		default:
			parts[i] = m.Name + ": " + m.Type.String()
		}
		if m.Readonly {
			parts[i] = "readonly " + parts[i]
		}
	}
	return "{ " + strings.Join(parts, "; ") + " }"
}

// newObjectType allocates a named object type: an interface (structural) or
// a class (nominal). Its members are filled in once every name resolves.
func newObjectType(kind Type, info *objInfo) Type {
	interned.Lock()
	defer interned.Unlock()
	return newObjectLocked(kind, info)
}

func newObjectLocked(kind Type, info *objInfo) Type {
	t := Type(len(interned.objs))<<elemShift | kind
	interned.objs = append(interned.objs, info)
	return t
}

// ObjectOf is the anonymous structural type with these members, interned so
// that `{ x: number }` written twice is one type.
func ObjectOf(members []member) Type {
	var key strings.Builder
	for _, m := range members {
		fmt.Fprintf(&key, "%s:%d:%v:%v:%v;", m.Name, m.Type, m.Optional, m.Readonly, m.Method)
	}
	interned.Lock()
	defer interned.Unlock()
	if t, ok := interned.objIndex[key.String()]; ok {
		return t
	}
	t := newObjectLocked(typeObject, &objInfo{members: members})
	interned.objIndex[key.String()] = t
	return t
}

// obj is the description of an object or class type.
func (t Type) obj() *objInfo {
	interned.Lock()
	defer interned.Unlock()
	return interned.objs[t>>elemShift]
}

// IsNumeric reports whether arithmetic applies to the type.
func (t Type) IsNumeric() bool {
	return t == TypeNumber || t == TypeI32 || t == TypeI64 || t == TypeBigInt
}

// IsInteger reports whether the type is one of the explicit integer types,
// which trap on division by zero and wrap on overflow.
func (t Type) IsInteger() bool {
	return t == TypeI32 || t == TypeI64
}

// builtinTypes maps the built-in type names to their Type.
var builtinTypes = map[string]Type{
	"number": TypeNumber, "i32": TypeI32, "i64": TypeI64, "bigint": TypeBigInt,
	"boolean": TypeBool, "string": TypeString,
	"null": TypeNull, "void": TypeVoid, "never": TypeNever,
}

// TypeNode is a type annotation as written. Exactly one shape is used: a
// Name (a built-in or an alias), an Elem (`T[]` or `Array<T>`), Members
// (`A | B`, two or more), a Literal (a *StringLit, *NumberLit or *BoolLit),
// or a function type (IsFunc, with Params and Result). The checker resolves it, because an alias may be declared after
// its first use.
type TypeNode struct {
	Pos     Pos
	Name    string
	Elem    *TypeNode
	Members []*TypeNode
	IsFunc  bool
	// Rest marks a function type whose last parameter is `...rest`.
	Rest   bool
	Params []*TypeNode
	Result *TypeNode
	// IsObject marks an object type literal `{ x: number; m(): void }`,
	// whose members are Props.
	IsObject bool
	Props    []*PropSig
	// IsTuple marks `[A, B]`, whose element types are Tuple.
	IsTuple bool
	Tuple   []*TypeNode
	Literal Expr
	// Args are the type arguments of a generic reference: `Box<number>`.
	Args []*TypeNode
	// Known is an already resolved type, used by compiler-generated code.
	Known Type
	// Readonly marks `readonly T[]`, whose Elem is the element type.
	Readonly bool
	// Keyof is the operand of `keyof T`; IndexObj and IndexKey are the two
	// sides of an indexed access type `T[K]` (stage 34a).
	Keyof    *TypeNode
	IndexObj *TypeNode
	IndexKey *TypeNode
}

// TypeParam is one parameter of a generic declaration: `T extends Bound =
// Default`. Extends and Default are nil when absent.
type TypeParam struct {
	Pos     Pos
	Name    string
	Extends *TypeNode
	Default *TypeNode
}

// PropSig is one member of an object type literal or an interface: a
// property `[readonly] name[?]: T`, or a method `name(params): T`, whose Type
// is then a function type.
type PropSig struct {
	Pos      Pos
	Name     string
	Type     *TypeNode
	Optional bool
	Readonly bool
	Method   bool
	// Accessor: written as `get x(): T` and/or `set x(v: T)`; HasGet and
	// HasSet say which. The formatter keeps the spelling.
	Accessor       bool
	HasGet, HasSet bool
}

func (n *TypeNode) String() string {
	switch {
	case n.Literal != nil:
		lt, _ := literalNode(n.Literal)
		return lt.String()
	case n.Keyof != nil:
		return "keyof " + n.Keyof.String()
	case n.IndexObj != nil:
		return n.IndexObj.String() + "[" + n.IndexKey.String() + "]"
	case n.IsTuple:
		parts := make([]string, len(n.Tuple))
		for i, e := range n.Tuple {
			parts[i] = e.String()
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case n.IsObject:
		parts := make([]string, len(n.Props))
		for i, p := range n.Props {
			parts[i] = p.Name + ": " + p.Type.String()
		}
		return "{ " + strings.Join(parts, "; ") + " }"
	case n.IsFunc:
		parts := make([]string, len(n.Params))
		for i, p := range n.Params {
			parts[i] = p.String()
		}
		if n.Rest {
			parts[len(parts)-1] = "..." + parts[len(parts)-1]
		}
		return "((" + strings.Join(parts, ", ") + ") => " + n.Result.String() + ")"
	case n.Elem != nil:
		prefix := ""
		if n.Readonly {
			prefix = "readonly "
		}
		if n.Elem.Members != nil {
			return prefix + "(" + n.Elem.String() + ")[]"
		}
		return prefix + n.Elem.String() + "[]"
	case n.Members != nil:
		parts := make([]string, len(n.Members))
		for i, m := range n.Members {
			parts[i] = m.String()
		}
		return strings.Join(parts, " | ")
	case len(n.Args) > 0:
		parts := make([]string, len(n.Args))
		for i, a := range n.Args {
			parts[i] = a.String()
		}
		return n.Name + "<" + strings.Join(parts, ", ") + ">"
	default:
		return n.Name
	}
}

// isVoid reports a bare `void`, the only place void may appear.
func (n *TypeNode) isVoid() bool { return n.Name == "void" }

// Pos is a source position attached to every node, used by diagnostics and by
// the bytecode line table.
type Pos struct {
	Line int
	Col  int
	// File is the interned id of the source file (files.go); 0 is unknown.
	File int
}

func posOf(t Token) Pos { return Pos{Line: t.Line, Col: t.Col, File: t.File} }

// Node is any AST node.
type Node interface {
	Position() Pos
}

// Expr is an expression node.
type Expr interface {
	Node
	exprNode()
}

// Stmt is a statement node.
type Stmt interface {
	Node
	stmtNode()
}

// --- Expressions ---

// NumberLit is a numeric literal. There is one literal node because `number`
// is float64: `1` and `1.0` are the same value, and `0xFF` is 255.
type NumberLit struct {
	Pos   Pos
	Value float64
}

// BoolLit is `true` or `false`.
type BoolLit struct {
	Pos   Pos
	Value bool
}

// StringLit is a string literal with escapes already resolved.
type StringLit struct {
	Pos   Pos
	Value string
}

// BigIntLit is an `n`-suffixed literal; Value holds its decimal digits.
type BigIntLit struct {
	Pos   Pos
	Value string
}

// TemplateLit is a template string. Quasis are the cooked text chunks and
// always number one more than Exprs: `a${x}b` is ["a", "b"] around [x].
type TemplateLit struct {
	Pos    Pos
	Quasis []string
	Exprs  []Expr
}

// NullLit is `null`, the only empty value in the language.
type NullLit struct {
	Pos Pos
}

// Ident is a reference to a variable, parameter or function.
type Ident struct {
	Pos  Pos
	Name string
}

// Unary is a prefix operator: `!` or `-`.
type Unary struct {
	Pos     Pos
	Op      TokenKind
	Operand Expr
}

// Binary is an infix operator. Logical `&&` and `||` are Binary too; codegen
// short-circuits them with jumps.
type Binary struct {
	Pos         Pos
	Op          TokenKind
	Left, Right Expr
}

// Assign is `target = value` or a compound `target op= value`. Target is an
// *Ident or an *Index. For a compound form Op is the binary operator and
// Combined is `target op value`, sharing the Target and Value nodes: the
// checker types it like any Binary, and codegen evaluates an element
// target's array and index once (see gen.assign).
type Assign struct {
	Pos      Pos
	Op       TokenKind // 0 for plain '='
	Target   Expr
	Value    Expr
	Combined *Binary
}

// Update is `++x`, `x--` and the like. Target is an *Ident or an *Index.
type Update struct {
	Pos    Pos
	Op     TokenKind // PuncPlusPlus or PuncMinusMinus
	Prefix bool
	Target Expr
}

// Call is a call. Callee is an *Ident (a function, a function-typed
// variable or a global builtin such as parseInt), a *Member (a method, or a
// namespace function such as console.log) or any expression of function
// type. Optional marks `f?.(x)`: the callee is tested for null.
type Call struct {
	Pos      Pos
	Callee   Expr
	Args     []Expr
	Optional bool
	// TypeArgs are the explicit type arguments of `f<number>(x)`.
	TypeArgs []*TypeNode
	// Names are the names of the arguments written `name: value`, parallel
	// to Args ("" for a positional one); the checker reorders Args by them
	// and clears Names. NamePos are their positions.
	Names   []string
	NamePos []Pos
}

// Member is `object.name`: a property such as `.length`, a namespace member
// such as `Math.PI`, or the callee of a method call. Optional marks `a?.b`.
type Member struct {
	Pos      Pos // the '.' or '?.'
	Object   Expr
	Name     string
	NamePos  Pos
	Optional bool
}

// Index is `object[index]` on an array or a string. Optional marks `a?.[i]`.
type Index struct {
	Pos      Pos // the '[' or '?.'
	Object   Expr
	Index    Expr
	Optional bool
}

// OptChain wraps a postfix chain holding at least one `?.`. A null at any
// optional link skips the rest of the chain and makes the whole chain null,
// as in TypeScript: `a?.b.c` reads `.c` only when a is not null.
type OptChain struct {
	Pos   Pos
	Inner Expr
}

// FuncLit is an arrow function or a function expression. SelfName marks a
// named function expression, whose name is bound inside its own body.
type FuncLit struct {
	Pos      Pos
	Fn       *FuncDecl
	SelfName bool
}

// ArrayLit is `[a, b, c]`.
type ArrayLit struct {
	Pos   Pos
	Elems []Expr
}

// ObjectLit is `{ a: 1, b }`; a shorthand entry's Value is an *Ident.
type ObjectLit struct {
	Pos   Pos
	Props []ObjProp
}

// ObjProp is one entry of an object literal. A spread entry (`...o`) has no
// Name: Value is the spread operand and NamePos the position of the '...'.
type ObjProp struct {
	Name    string
	NamePos Pos
	Value   Expr
	Spread  bool
	// Except lists the fields a spread leaves out: `{ a, ...rest } = o`
	// lowers to a spread of o without a.
	Except []string
}

// AwaitExpr is `await e`: valid in an async function and at the top level of
// the module.
type AwaitExpr struct {
	Pos     Pos
	Operand Expr
}

func (e *AwaitExpr) Position() Pos { return e.Pos }
func (*AwaitExpr) exprNode()       {}

// Checked is an expression the checker already typed, wrapped so a rewritten
// statement can use it without checking it twice.
type Checked struct {
	Inner Expr
	Type  Type
}

func (e *Checked) Position() Pos { return e.Inner.Position() }
func (*Checked) exprNode()       {}

// YieldExpr is `yield e` or `yield* it` inside a generator. Its value is what
// the consumer passed to next(), or null.
type YieldExpr struct {
	Pos      Pos
	Value    Expr
	Delegate bool
}

func (e *YieldExpr) Position() Pos { return e.Pos }
func (*YieldExpr) exprNode()       {}

// ThisExpr is `this`: inside a method, a typed and immutable receiver.
type ThisExpr struct{ Pos Pos }

// SuperExpr is `super`, the callee of `super(...)` or the object of
// `super.m(...)`.
type SuperExpr struct{ Pos Pos }

// NewExpr is `new C(args)`.
type NewExpr struct {
	Pos      Pos
	Class    string
	ClassPos Pos
	Args     []Expr
	// TypeArgs are the explicit type arguments of `new Box<number>(x)`.
	TypeArgs []*TypeNode
	Names    []string
	NamePos  []Pos
}

// AsExpr is `e as T`, which narrows a class value to a subclass (a checked
// downcast) or widens it to a supertype.
type AsExpr struct {
	Pos  Pos
	Expr Expr
	Type *TypeNode
	// Const is `e as const`: Type is nil and the value is frozen in its type.
	Const bool
}

// Cond is `cond ? then : else`.
type Cond struct {
	Pos              Pos // the '?'
	Cond, Then, Else Expr
}

func (e *NumberLit) Position() Pos   { return e.Pos }
func (e *NullLit) Position() Pos     { return e.Pos }
func (e *BigIntLit) Position() Pos   { return e.Pos }
func (e *TemplateLit) Position() Pos { return e.Pos }
func (e *BoolLit) Position() Pos     { return e.Pos }
func (e *StringLit) Position() Pos   { return e.Pos }
func (e *Ident) Position() Pos       { return e.Pos }
func (e *Unary) Position() Pos       { return e.Pos }
func (e *Binary) Position() Pos      { return e.Pos }
func (e *Assign) Position() Pos      { return e.Pos }
func (e *Call) Position() Pos        { return e.Pos }
func (e *Update) Position() Pos      { return e.Pos }
func (e *Member) Position() Pos      { return e.Pos }
func (e *Index) Position() Pos       { return e.Pos }
func (e *ArrayLit) Position() Pos    { return e.Pos }
func (e *Cond) Position() Pos        { return e.Pos }
func (e *OptChain) Position() Pos    { return e.Pos }
func (e *FuncLit) Position() Pos     { return e.Pos }
func (e *ObjectLit) Position() Pos   { return e.Pos }
func (e *ThisExpr) Position() Pos    { return e.Pos }
func (e *SuperExpr) Position() Pos   { return e.Pos }
func (e *NewExpr) Position() Pos     { return e.Pos }
func (e *AsExpr) Position() Pos      { return e.Pos }

func (*NumberLit) exprNode()   {}
func (*NullLit) exprNode()     {}
func (*BigIntLit) exprNode()   {}
func (*TemplateLit) exprNode() {}
func (*BoolLit) exprNode()     {}
func (*StringLit) exprNode()   {}
func (*Ident) exprNode()       {}
func (*Unary) exprNode()       {}
func (*Binary) exprNode()      {}
func (*Assign) exprNode()      {}
func (*Call) exprNode()        {}
func (*Update) exprNode()      {}
func (*Member) exprNode()      {}
func (*Index) exprNode()       {}
func (*ArrayLit) exprNode()    {}
func (*Cond) exprNode()        {}
func (*OptChain) exprNode()    {}
func (*FuncLit) exprNode()     {}
func (*ObjectLit) exprNode()   {}
func (*ThisExpr) exprNode()    {}
func (*SuperExpr) exprNode()   {}
func (*NewExpr) exprNode()     {}
func (*AsExpr) exprNode()      {}

// --- Statements ---

// VarDecl is a `let` or `const` declaration. Declared is nil when the
// annotation is omitted, so the checker infers it from Value.
type VarDecl struct {
	Pos      Pos
	Name     string
	NamePos  Pos
	Declared *TypeNode
	Value    Expr
	IsConst  bool
	// Shape is the pattern read from this hidden variable: an array literal
	// as its value is typed as a tuple, since the pattern reads it by
	// position (spec/types.md, "Destructuring").
	Shape *BindPat
	// Using marks a `using` / `await using` declaration (stage 43); the
	// parser already built the try/catch/finally around the rest of the block.
	Using *UsingInfo
	// Extern marks `declare const x: T;` of a .d.tsv: the compiled library
	// holds the variable (Linked names the declaration file, stage 55a).
	Extern bool
	Linked string
}

// UsingInfo is what the checker needs to validate a `using` declaration and
// to pick the dispose method: Call is the `x.dispose()` the parser wrote in
// the generated finally, and Stmt the statement that holds it (awaited for
// `await using`).
type UsingInfo struct {
	Await    bool
	AwaitPos Pos
	Stmt     *ExprStmt
	Call     *Call
	Method   *Member
	// Finally is the generated finally block, whose only statement is the
	// `if (x !== null)` guard; a type that is never null drops the guard.
	Finally *Block
}

// Block is `{ ... }` and introduces a lexical scope.
type Block struct {
	Pos   Pos
	Stmts []Stmt
	// End is the closing brace of a parsed block, zero for a synthesized one.
	End Pos
	// Dead marks a branch an instance's types make unreachable: it is empty
	// and counts as leaving, so what follows is checked as if it had returned.
	Dead bool
}

// If is `if (Cond) Then [else Else]`. Else is nil when absent.
type If struct {
	Pos  Pos
	Cond Expr
	Then Stmt
	Else Stmt
}

// While is `while (Cond) Body`.
type While struct {
	Pos  Pos
	Cond Expr
	Body Stmt
}

// For is the classic three-clause `for`. Any clause may be nil. Init, when
// present, is a VarDecl or ExprStmt; its scope wraps Cond, Post and Body.
type For struct {
	Pos  Pos
	Init Stmt
	Cond Expr
	Post Expr
	Body Stmt
}

// ForOf is `for (const x of xs) Body` over an array.
type ForOf struct {
	Pos     Pos
	Name    string
	NamePos Pos
	IsConst bool
	// Await marks `for await`, which walks an async iterable.
	Await bool
	// NoClose skips the try/finally that closes the iterator: a spread loop
	// runs inside an expression, where a try cannot be emitted, and its body
	// (a push) cannot throw.
	NoClose bool
	Iter    Expr
	Body    Stmt
	// Lowered is the loop over an iterator the checker rewrote this one to.
	Lowered *Block
}

// Return is `return [Value];`. Value is nil for a void return.
type Return struct {
	Pos   Pos
	Value Expr
}

// Break is `break;`.
type Break struct{ Pos Pos }

// Continue is `continue;`.
type Continue struct{ Pos Pos }

// ExprStmt is an expression used as a statement; its value is discarded.
type ExprStmt struct {
	Pos  Pos
	Expr Expr
	// Lowered is the loop a `yield*` statement was rewritten to.
	Lowered *ForOf
}

// FuncStmt is a function declaration nested in a block. It is hoisted to
// the start of that block, so siblings can call each other.
type FuncStmt struct{ Fn *FuncDecl }

func (s *FuncStmt) Position() Pos { return s.Fn.Pos }
func (*FuncStmt) stmtNode()       {}

// ClassStmt marks where a top-level class declaration stands among the
// module's statements: its static fields are initialized there.
type ClassStmt struct {
	Decl *ClassDecl
	// Runs are the class's decorators in the order they run (stage 18),
	// filled by the checker.
	Runs []*DecoratorRun
	// Register are the calls that make an injectable class resolvable
	// (stage 19), checked and run where the class is declared.
	Register []Expr
}

// DecoratorRun is one decorator application: the decorator's expression, the
// target it is placed on and the function of the `decorators` module that
// builds the context and calls it. Site names it in the error of a decorator
// that throws.
type DecoratorRun struct {
	Dec    *Decorator
	Target vm.SiteTarget
	// Name is what the context's name is: the class, the member or the
	// parameter. Member is the method of a parameter ("constructor" for the
	// constructor), Index its position.
	Name, Member string
	Index        int
	Static       bool
	Func         int
	Site         string
}

// ClassRef is a class named where a ClassHandle is expected, as in
// `metadataOf(UserController)`: the checker rewrites the argument into it.
type ClassRef struct {
	Pos    Pos
	Name   string
	Class  *classInfo
	Handle int  // function table index of the module's handle lookup
	Type   Type // ClassHandle
}

// TypeIdx is the type table index of a class or interface, as a number. The
// compiler writes it where the container needs to name a type (stage 19).
type TypeIdx struct {
	Pos Pos
	T   Type
}

func (r *TypeIdx) Position() Pos { return r.Pos }
func (*TypeIdx) exprNode()       {}

func (r *ClassRef) Position() Pos { return r.Pos }
func (*ClassRef) exprNode()       {}

func (s *ClassStmt) Position() Pos { return s.Decl.Pos }
func (*ClassStmt) stmtNode()       {}

// InitField is a statement the compiler adds to a constructor: it stores a
// parameter property or a field initializer into `this`. An Isolated value
// (a field initializer) sees `this` and the module scope, but not the
// constructor's parameters, as in TypeScript.
type InitField struct {
	Pos      Pos
	Assign   *Assign
	Isolated bool
}

func (s *InitField) Position() Pos { return s.Pos }
func (*InitField) stmtNode()       {}

// Switch is `switch (Disc) { case ...: ... default: ... }`. A default, when
// present, is the last clause.
type Switch struct {
	Pos   Pos
	Disc  Expr
	Cases []*Case
}

// Case is one clause of a switch; Test is nil for `default`. Its body is a
// scope of its own.
type Case struct {
	Pos  Pos
	Test Expr
	Body []Stmt
}

// Throw is `throw Value;`. Value must be an Error (spec/types.md §10).
type Throw struct {
	Pos   Pos
	Value Expr
}

// Try is `try Block [catch [(Name[: Type])] Catch] [finally Finally]`. Catch
// is nil without a catch clause, Name is "" for `catch { }`, and Finally is
// nil without a finally clause; at least one of the two is present.
type Try struct {
	Pos      Pos
	Block    *Block
	Name     string
	NamePos  Pos
	Declared *TypeNode
	Catch    *Block
	// More holds the catch clauses after the first one, in source order.
	More    []*CatchClause
	Finally *Block
}

// CatchClause is a catch clause after the first of a try statement.
type CatchClause struct {
	Pos      Pos
	Name     string
	NamePos  Pos
	Declared *TypeNode
	Body     *Block
}

func (c *CatchClause) Position() Pos { return c.Pos }

// DoWhile is `do Body while (Cond);`.
type DoWhile struct {
	Pos  Pos
	Body Stmt
	Cond Expr
}

func (s *Throw) Position() Pos   { return s.Pos }
func (s *Try) Position() Pos     { return s.Pos }
func (s *DoWhile) Position() Pos { return s.Pos }
func (*Throw) stmtNode()         {}
func (*Try) stmtNode()           {}
func (*DoWhile) stmtNode()       {}

func (s *Switch) Position() Pos { return s.Pos }
func (*Switch) stmtNode()       {}
func (c *Case) Position() Pos   { return c.Pos }

func (s *VarDecl) Position() Pos  { return s.Pos }
func (s *Block) Position() Pos    { return s.Pos }
func (s *If) Position() Pos       { return s.Pos }
func (s *While) Position() Pos    { return s.Pos }
func (s *For) Position() Pos      { return s.Pos }
func (s *ForOf) Position() Pos    { return s.Pos }
func (s *Return) Position() Pos   { return s.Pos }
func (s *Break) Position() Pos    { return s.Pos }
func (s *Continue) Position() Pos { return s.Pos }
func (s *ExprStmt) Position() Pos { return s.Pos }

func (*VarDecl) stmtNode()  {}
func (*Block) stmtNode()    {}
func (*If) stmtNode()       {}
func (*While) stmtNode()    {}
func (*For) stmtNode()      {}
func (*ForOf) stmtNode()    {}
func (*Return) stmtNode()   {}
func (*Break) stmtNode()    {}
func (*Continue) stmtNode() {}
func (*ExprStmt) stmtNode() {}

// --- Declarations ---

// Param is a function parameter. Type is nil for an arrow parameter left to
// contextual typing. A constructor parameter with a modifier
// (`private x: number`) is also a field: Property is set, with its Access
// ("" for public) and Readonly.
type Param struct {
	Pos      Pos
	Name     string
	Type     *TypeNode
	Property bool
	Access   string
	Readonly bool
	// Optional is `name?: T`, allowed in constructors only: its type is
	// `T | null` and an omitted argument is null.
	Optional bool
	// Default is the literal of `name: T = literal`: a call that omits the
	// argument gets it. A parameter with a default is Optional too, but its
	// type stays T.
	Default Expr
	// Rest is `...name: T[]` or `...name: [A, B]`, the last parameter of a
	// declared function or method: the call site packs the trailing
	// arguments into one array (or tuple) value.
	Rest bool
	// Bind holds the declarations of a destructured parameter `({ x }: P)`:
	// Name is then a hidden variable holding the argument, and the body
	// starts with these statements.
	Bind []Stmt
	// Text is the pattern as written, for signatures in tooling.
	Text string
	// Decorators are the `@d` written before a parameter of a method or
	// constructor, in source order.
	Decorators []*Decorator
}

func (p *Param) Position() Pos { return p.Pos }

// FuncDecl is one function: a declaration (top-level or nested), an arrow,
// a function expression, the synthesized module, or a compiler-generated
// helper (Synthetic). An arrow has either Body or ExprBody, and Result is nil
// when its return type is inferred.
type FuncDecl struct {
	Pos      Pos
	Name     string
	Params   []Param
	Result   *TypeNode
	Body     *Block
	ExprBody Expr
	NamePos  Pos
	Arrow    bool
	Async    bool
	// Gen marks `function*` and `*method`: the body may `yield`.
	Gen bool
	// GenBody marks the zero-parameter closure a generator function wraps
	// its body in (the checker builds it); GenAsync that it may await. GenT
	// and GenN are the yielded type and the type next(v) sends in.
	GenBody, GenAsync bool
	GenT, GenN        Type
	Synthetic         bool
	VoidReturn        bool // an instantiated std method: `return` of a void value is allowed (R = void)
	// Native is the key of a host function declared with `native "key"
	// function f(...)`, which has no body (standard library only).
	Native string
	// Extern marks a function or method of a .d.tsv: it has no body, the
	// library's bytecode is linked in its place (stage 39b).
	Extern bool
	// Linked names the compiled library whose code replaces an Extern
	// declaration (the library's path); codegen marks the stub with it.
	Linked string
	// Lib marks a method of the standard library: a call through a function
	// value may pass more arguments than the value takes.
	Lib bool
	// Method marks a class method or constructor, whose first parameter is
	// the receiver `this`.
	Method bool
	// Access is "private" or "protected" on a constructor (`private
	// constructor()`), "" otherwise.
	Access string
	// TypeParams makes a top-level function or a method generic. Toks are
	// its tokens: each instantiation parses them again, so every instance
	// owns its AST (spec/types.md section 6).
	TypeParams []TypeParam
	Toks       []Token
}

func (d *FuncDecl) Position() Pos { return d.Pos }

// AliasDecl is `type Name = T`, allowed at the top level.
type AliasDecl struct {
	Pos        Pos
	Name       string
	NamePos    Pos
	TypeParams []TypeParam
	Type       *TypeNode
}

func (d *AliasDecl) Position() Pos { return d.Pos }

// InterfaceDecl is `interface Name extends A, B { members }`.
type InterfaceDecl struct {
	Pos        Pos
	Name       string
	NamePos    Pos
	TypeParams []TypeParam
	Extends    []*TypeNode
	Props      []*PropSig
	// Trait marks `trait Name { ... }`: an interface some of whose methods
	// have bodies. Defaults are those methods, as tokens a class implementing
	// the trait parses again to get its own copy (stage 20).
	Trait    bool
	Defaults []*TraitDefault
}

// TraitDefault is a method of a trait with a body: Toks are `name(params):
// T { body }` ending in EOF tokens, as capture leaves them.
type TraitDefault struct {
	Name string
	Toks []Token
}

// ImplDecl is `impl Trait for Class { methods }`: the methods join the class
// and the class implements the trait.
type ImplDecl struct {
	Pos     Pos
	Trait   *TypeNode
	Class   string
	Members []*ClassMember
}

// ExtDecl is `extension T { methods }`. Its methods are the top-level
// functions Funcs names, taking the receiver as their first parameter.
type ExtDecl struct {
	Pos        Pos
	TypeParams []TypeParam // `extension<T> T[] { ... }`
	Target     *TypeNode
	Funcs      []*FuncDecl
}

func (d *InterfaceDecl) Position() Pos { return d.Pos }

// EnumDecl is `[const] enum Name { A, B = 2 }`, allowed at the top level.
// A `const enum` behaves the same.
func (d *EnumDecl) Position() Pos { return d.Pos }

type EnumDecl struct {
	Pos     Pos
	Name    string
	NamePos Pos
	Const   bool
	Members []*EnumMember
}

// EnumMember is one member; Value is nil when it auto-increments.
type EnumMember struct {
	Pos   Pos
	Name  string
	Value Expr
	// Fields are the parameters of a variant of an enum with data:
	// `Circle(r: number)`. Data is true for any variant written with
	// parentheses, even with no fields.
	Fields []Param
	Data   bool
}

// ClassDecl is a top-level class. Ctor is nil when no constructor is
// written; the checker then synthesizes one.
type ClassDecl struct {
	Pos      Pos
	Name     string
	NamePos  Pos
	Abstract bool
	Final    bool
	// Record marks the class a `record` declaration stands for (stage 46).
	Record     bool
	Extends    *TypeNode
	Implements []*TypeNode
	Members    []*ClassMember
	Ctor       *FuncDecl
	// Linked names the compiled library that implements a class declared in
	// a .d.tsv (see FuncDecl.Linked).
	Linked string
	// TypeParams and Toks: see FuncDecl.
	TypeParams []TypeParam
	Toks       []Token
	// Decorators are the `@d` written before the class, in source order.
	Decorators []*Decorator
}

func (d *ClassDecl) Position() Pos { return d.Pos }

// Decorator is `@name`, `@ns.name` or `@name(args)` (stage 18). Expr is the
// expression that must evaluate to a function taking the context of its
// target; Text is the name as written, without the arguments.
type Decorator struct {
	Pos  Pos
	Text string
	Expr Expr
}

func (d *Decorator) Position() Pos { return d.Pos }

// ClassMember is a field (Fn nil) or a method (Fn set; its Body is nil when
// abstract). Access is "", "private" or "protected".
type ClassMember struct {
	Pos      Pos
	Name     string
	NamePos  Pos
	Static   bool
	Async    bool
	Gen      bool
	Abstract bool
	Override bool
	Final    bool
	Readonly bool
	Optional bool
	Access   string
	Type     *TypeNode
	Value    Expr
	Fn       *FuncDecl
	// Accessor is "get" or "set" for a getter or setter, which is a method
	// named "get$x" or "set$x" (Name) for property x (Prop).
	Accessor string
	Prop     string
	// Toks are the tokens of a generic method, parsed again per instance.
	Toks []Token
	// Decorators are the `@d` written before the member, in source order.
	Decorators []*Decorator
}

func (m *ClassMember) Position() Pos { return m.Pos }

// File is a parsed source file. Stmts are the top-level statements, in order;
// they become the synthesized entry function `<module>`.
type File struct {
	Name       string
	Funcs      []*FuncDecl
	Aliases    []*AliasDecl
	Interfaces []*InterfaceDecl
	Classes    []*ClassDecl
	Enums      []*EnumDecl
	Impls      []*ImplDecl
	Extensions []*ExtDecl
	Stmts      []Stmt
	// UsesErrors records a `try`, a `throw` or an Error class name, which
	// make the checker add the Error prelude (stdlib/error.tsv).
	UsesErrors bool
	// UsesAsync makes the checker add the async prelude (stdlib/promise.tsv).
	UsesAsync bool
	// UsesStd lists the other prelude chunks the tokens ask for (Map, JSON...).
	UsesStd map[string]bool
	// Imports are the import statements; Exports every export clause:
	// declarations, `export { }` lists and re-exports.
	Imports []*ImportDecl
	Exports []ExportSpec
	// Stars are the `export * from` re-exports.
	Stars []*ModuleRef
	// docs holds the `/** */` comments by the position of the name they
	// document (jsdoc.go); only the language server reads it.
	docs map[[2]int]string
	// docAt is where each comment of docs starts; pkgDoc is the
	// `@packageDocumentation` comment and pkgAt where it starts.
	docAt  map[[2]int][2]int
	pkgDoc string
	pkgAt  [2]int
	// items are the top-level items in source order with the tokens they
	// span; `tsv build --lib` writes the .d.tsv from them (library_decl.go).
	items []*topItem
}

// ModuleRef is a string path naming another module.
type ModuleRef struct {
	Path string
	Pos  Pos
}

func (d *ImportDecl) Position() Pos { return d.Pos }

// ImportDecl is one `import` statement.
type ImportDecl struct {
	Ref       *ModuleRef
	Pos       Pos
	Default   string
	Namespace string
	Names     []ImportSpec
	TypeOnly  bool
}

// ImportSpec is `name` or `name as alias` in an import list.
type ImportSpec struct {
	Name, Alias string
	Pos         Pos
	TypeOnly    bool
}

// ExportSpec exports Local as Export. From is set for a re-export
// (`export { x } from "./y.tsv"`), in which case Local names the binding of
// that module. Internal restricts importers to the same directory.
type ExportSpec struct {
	Local, Export string
	Pos           Pos
	Internal      bool
	From          *ModuleRef
}

func (d *ImplDecl) Position() Pos { return d.Pos }
func (d *ExtDecl) Position() Pos  { return d.Pos }

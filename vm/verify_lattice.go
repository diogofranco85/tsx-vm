package vm

import (
	"sort"
	"strconv"
	"strings"
)

// The verifier's abstract types are the program's own descriptors
// (VTNode), canonicalized and interned into one arena so that a type is a
// uint32 and equal types are equal numbers. The lattice:
//
//	void (0)            no value; only a result or an empty Promise<void>
//	any (Top)           the join of everything; `$any` natives and scratch slots
//	a union of members  least upper bound = the flattened, sorted, deduplicated union
//	member kinds        null, number, i32, i64, boolean, string, bigint, bytes,
//	                    generator, array<T>, object<type index>, function(P..)=>R,
//	                    Promise<T>, cell<T>
//
// The order is "is a member of". It is deliberately tolerant at unions: an
// operand is accepted when at least one member has the kind the opcode
// needs, because the language narrows a union with a test the bytecode does
// not repeat (`typeof x === "number"` then ADD_NUM). The interpreter's
// checked readers (asNum, asStr...) turn the members that do not fit into a
// TypeError trap, never into a wrong result or a host crash. A value that is
// not a union must match exactly.

// arena interns descriptors. Index 0 is "no value".
type arena struct {
	nodes []VTNode
	mask  []uint32 // per node: bit k set when a member has kind k
	idx   map[string]uint32
	types []TypeInfo

	// seen memoizes overlap per pair of types (an entry computed with at least
	// as much depth left answers a shallower query), and work counts the
	// comparisons made: past maxOverlapWork the answer is "yes" and spent is
	// set, so the verifier rejects the image instead of running for hours on
	// types built to blow up the recursion (a family of closures whose
	// parameters are again such families).
	seen  map[[2]uint32]overlapMemo
	work  int
	spent bool

	top, null, num, i32, i64, boolean, str, big, bytes, gen, objAny uint32
}

type overlapMemo struct {
	ok    bool
	depth int8
}

// maxOverlapWork bounds the type comparisons of one verification.
const maxOverlapWork = 20_000_000

func newArena(types []TypeInfo) *arena {
	a := &arena{nodes: []VTNode{{}}, mask: []uint32{0}, idx: map[string]uint32{}, types: types, seen: map[[2]uint32]overlapMemo{}}
	a.top = a.intern(VTNode{Kind: VTTop})
	a.null = a.intern(VTNode{Kind: VTNull})
	a.num = a.intern(VTNode{Kind: VTNumber})
	a.i32 = a.intern(VTNode{Kind: VTI32})
	a.i64 = a.intern(VTNode{Kind: VTI64})
	a.boolean = a.intern(VTNode{Kind: VTBool})
	a.str = a.intern(VTNode{Kind: VTString})
	a.big = a.intern(VTNode{Kind: VTBigint})
	a.bytes = a.intern(VTNode{Kind: VTBytes})
	a.gen = a.intern(VTNode{Kind: VTGen})
	a.objAny = a.intern(VTNode{Kind: VTObject})
	return a
}

func nodeKey(n VTNode) string {
	var b strings.Builder
	b.WriteByte(byte('a' + n.Kind))
	b.WriteString(strconv.FormatUint(uint64(n.Type), 10))
	b.WriteByte(',')
	b.WriteString(strconv.FormatUint(uint64(n.Elem), 10))
	for _, c := range n.List {
		b.WriteByte(',')
		b.WriteString(strconv.FormatUint(uint64(c), 10))
	}
	return b.String()
}

func (a *arena) intern(n VTNode) uint32 {
	key := nodeKey(n)
	if id, ok := a.idx[key]; ok {
		return id
	}
	id := uint32(len(a.nodes))
	a.nodes = append(a.nodes, n)
	var m uint32
	if n.Kind == VTUnion {
		for _, c := range n.List {
			m |= a.mask[c]
		}
	} else {
		m = 1 << n.Kind
	}
	a.mask = append(a.mask, m)
	a.idx[key] = id
	return id
}

// members lists what a type may be: a union's members, else itself.
func (a *arena) members(t uint32) []uint32 {
	if t != 0 && a.nodes[t].Kind == VTUnion {
		return a.nodes[t].List
	}
	return []uint32{t}
}

// union is the canonical union of ms (void members are ignored).
func (a *arena) union(ms []uint32) uint32 {
	var flat []uint32
	for _, m := range ms {
		if m == 0 {
			continue
		}
		if a.nodes[m].Kind == VTTop {
			return a.top
		}
		flat = append(flat, a.members(m)...)
	}
	if len(flat) == 0 {
		return 0
	}
	sort.Slice(flat, func(i, j int) bool { return flat[i] < flat[j] })
	out := flat[:1]
	for _, m := range flat[1:] {
		if m != out[len(out)-1] {
			out = append(out, m)
		}
	}
	if len(out) == 1 {
		return out[0]
	}
	return a.intern(VTNode{Kind: VTUnion, List: append([]uint32(nil), out...)})
}

func (a *arena) join(x, y uint32) uint32 {
	if x == y {
		return x
	}
	return a.union([]uint32{x, y})
}

// has reports whether a member of t has kind k, or t may be anything.
func (a *arena) has(t uint32, k VTKind) bool {
	if t == 0 {
		return false
	}
	m := a.mask[t]
	return m&(1<<k) != 0 || m&(1<<VTTop) != 0
}

// only reports a type all of whose members have kind k.
func (a *arena) only(t uint32, k VTKind) bool {
	return t != 0 && a.mask[t] == 1<<k
}

// ext keeps the members of t of kind k: the part an opcode requiring that
// kind can act on. Top gives the generic member of the kind; 0 means none.
func (a *arena) ext(t uint32, k VTKind) uint32 {
	if t == 0 {
		return 0
	}
	if a.mask[t]&(1<<VTTop) != 0 {
		switch k {
		case VTArray:
			return a.intern(VTNode{Kind: VTArray, Elem: a.top})
		case VTObject:
			return a.objAny
		case VTPromise:
			return a.intern(VTNode{Kind: VTPromise, Elem: a.top})
		case VTCell:
			return a.intern(VTNode{Kind: VTCell, Elem: a.top})
		case VTClosure:
			return 0 // its arity is unknown, so is its stack effect
		}
		return a.intern(VTNode{Kind: k})
	}
	var keep []uint32
	for _, m := range a.members(t) {
		if a.nodes[m].Kind == k {
			keep = append(keep, m)
		}
	}
	return a.union(keep)
}

// elemOf is the join of the element types of the array members of t.
func (a *arena) elemOf(t uint32, k VTKind) uint32 {
	var out []uint32
	for _, m := range a.members(a.ext(t, k)) {
		if m != 0 {
			out = append(out, a.nodes[m].Elem)
		}
	}
	if k == VTPromise {
		// An empty Promise<void> settles with null.
		for i, e := range out {
			if e == 0 {
				out[i] = a.null
			}
		}
	}
	return a.union(out)
}

// overlap reports whether some value could have both types: the relation
// every operand check uses.
func (a *arena) overlap(x, y uint32) bool { return a.overlapAt(x, y, 0) }

const maxOverlapDepth = 12

func (a *arena) overlapAt(x, y uint32, depth int) bool {
	if x == y {
		return true
	}
	if x == 0 || y == 0 {
		return false
	}
	if a.mask[x]&(1<<VTTop) != 0 || a.mask[y]&(1<<VTTop) != 0 || depth > maxOverlapDepth {
		return true
	}
	if x > y {
		x, y = y, x // overlap is symmetric
	}
	key := [2]uint32{x, y}
	if e, ok := a.seen[key]; ok && int(e.depth) <= depth {
		return e.ok
	}
	if a.work++; a.work > maxOverlapWork {
		a.spent = true
		return true
	}
	res := false
	for _, m := range a.members(x) {
		for _, n := range a.members(y) {
			if a.work++; a.work > maxOverlapWork {
				a.spent = true
				return true
			}
			if a.compat(m, n, depth) {
				res = true
				break
			}
		}
		if res {
			break
		}
	}
	if !a.spent {
		a.seen[key] = overlapMemo{ok: res, depth: int8(depth)}
	}
	return res
}

// compat is overlap for two non-union members.
func (a *arena) compat(m, n uint32, depth int) bool {
	if m == n {
		return true
	}
	mn, nn := a.nodes[m], a.nodes[n]
	if mn.Kind != nn.Kind {
		return false
	}
	switch mn.Kind {
	case VTArray, VTCell:
		return a.overlapAt(mn.Elem, nn.Elem, depth+1)
	case VTPromise:
		if mn.Elem == 0 || nn.Elem == 0 {
			// Promise<void> settles with null.
			o := mn.Elem + nn.Elem
			return o == 0 || a.has(o, VTNull)
		}
		return a.overlapAt(mn.Elem, nn.Elem, depth+1)
	case VTObject:
		return a.related(mn.Type, nn.Type)
	case VTClosure:
		if len(mn.List) != len(nn.List) || (mn.Elem == 0) != (nn.Elem == 0) {
			return false
		}
		for i := range mn.List {
			if !a.overlapAt(mn.List[i], nn.List[i], depth+1) {
				return false
			}
		}
		return mn.Elem == 0 || a.overlapAt(mn.Elem, nn.Elem, depth+1)
	}
	return true // the same scalar kind
}

// related reports two object types that one value could have: any object,
// the same type, two classes one of which extends the other, or a structural
// type (a view or shape) on either side, which a class instance may satisfy.
func (a *arena) related(x, y uint32) bool {
	if x == 0 || y == 0 || x == y {
		return true
	}
	if a.types[x].Kind != TypeClass || a.types[y].Kind != TypeClass {
		return true
	}
	return a.extends(x, y) || a.extends(y, x)
}

// extends reports that class x is y or has y among its bases.
func (a *arena) extends(x, y uint32) bool {
	for n := 0; x != 0 && n <= len(a.types); n++ {
		if x == y {
			return true
		}
		x = a.types[x].SuperIndex
	}
	return false
}

// text renders a type for a diagnostic.
func (a *arena) text(t uint32) string { return vtText(a.nodes, a.types, t, 0) }

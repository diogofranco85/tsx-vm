package compiler

import "sync"

// maxTypeSize bounds a type counted as a tree: `type P<T> = [T, T]` applied n
// times is interned as n nodes but has 2^n leaves, and printing, hashing or
// describing it (type names, descriptors in the .tsvc) is exponential.
const maxTypeSize = 100000

var sizes = struct {
	sync.Mutex
	m map[Type]int
}{m: map[Type]int{}}

// typeSize is the number of nodes of t written out as a tree, saturating.
// Named objects and classes count one (they are referred to by name).
func typeSize(t Type) int {
	t = t.NonNull()
	switch {
	case t.IsArray() || t.IsPromise():
		return memoSize(t, func() int { return 1 + typeSize(t.Elem()) })
	case t.IsTuple():
		return memoSize(t, func() int { return sumSizes(t.TupleElems()) })
	case t.IsFunc():
		return memoSize(t, func() int { return sumSizes(append(append([]Type{}, t.Params()...), t.Result())) })
	case t.IsUnion():
		return memoSize(t, func() int { return sumSizes(t.Members()) })
	}
	return 1
}

func sumSizes(ts []Type) int {
	n := 1
	for _, e := range ts {
		n += typeSize(e)
		if n > 1<<40 {
			return 1 << 40
		}
	}
	return n
}

func memoSize(t Type, f func() int) int {
	sizes.Lock()
	n, ok := sizes.m[t]
	sizes.Unlock()
	if ok {
		return n
	}
	n = f()
	sizes.Lock()
	sizes.m[t] = n
	sizes.Unlock()
	return n
}

// hasOpaque reports a type that is or holds `$any` (typeOpaque): a value a
// native handed to library code, which a program must never get hold of.
func hasOpaque(t Type) bool {
	t = t.NonNull()
	switch {
	case t == typeOpaque:
		return true
	case t.IsArray() || t.IsPromise():
		return hasOpaque(t.Elem())
	case t.IsTuple():
		return anyOpaque(t.TupleElems())
	case t.IsFunc():
		return hasOpaque(t.Result()) || anyOpaque(t.Params())
	case t.IsUnion():
		return anyOpaque(t.Members())
	}
	return false
}

func anyOpaque(ts []Type) bool {
	for _, e := range ts {
		if hasOpaque(e) {
			return true
		}
	}
	return false
}

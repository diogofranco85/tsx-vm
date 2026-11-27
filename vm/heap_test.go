package vm

import (
	"io"
	"testing"
)

// collectEveryAllocation runs p with a collection after every allocation, so
// a missed root shows up as a poisoned (emptied) value.
func collectEveryAllocation(t *testing.T, p *Program) string {
	t.Helper()
	var out, errOut = &sink{}, io.Discard
	m, err := New(p, out, errOut)
	if err != nil {
		t.Fatal(err)
	}
	m.SetGCThreshold(1)
	if err := m.Run(); err != nil {
		t.Fatal(err)
	}
	m.out.Flush()
	return out.s
}

type sink struct{ s string }

func (s *sink) Write(b []byte) (int, error) { s.s += string(b); return len(b), nil }

func TestClosureCellsSurviveCollectionOnEveryAllocation(t *testing.T) {
	if got := collectEveryAllocation(t, counterProgram(t)); got != "2 1\n" {
		t.Errorf("got %q", got)
	}
}

func TestCollectFreesUnreachableCycle(t *testing.T) {
	m, err := New(counterProgram(t), io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	a, b := &Array{}, &Array{}
	a.Elems, b.Elems = []Value{Ref(b)}, []Value{Ref(a)}
	m.heap.register(Ref(a))
	m.heap.register(Ref(b))
	keep := &Array{Elems: []Value{I32(1)}}
	m.heap.register(Ref(keep))
	m.globals = []Value{Ref(keep)}
	m.collect()
	if s := m.Stats(); s.Freed != 2 || len(m.heap.objs) != 1 {
		t.Errorf("freed %d, registry %d", s.Freed, len(m.heap.objs))
	}
	if a.Elems != nil || len(keep.Elems) != 1 {
		t.Error("the dead cycle must be poisoned and the live array intact")
	}
}

func TestPointerInUnionSlotIsMarked(t *testing.T) {
	m, err := New(counterProgram(t), io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	inner := &Array{Elems: []Value{Num(1)}}
	outer := &Array{Elems: []Value{Num(2), Ref(inner), Str("s"), Null}}
	m.heap.register(Ref(inner))
	m.heap.register(Ref(outer))
	m.globals = []Value{Ref(outer)}
	m.collect()
	if inner.Elems == nil {
		t.Error("an array held in a mixed slot was freed")
	}
}

// TestNativeArgsAreRootsDuringCollection: a native's args alias the stack,
// so the arrays it receives stay roots while it runs and after.
func TestNativeArgsAreRootsDuringCollection(t *testing.T) {
	one := func(c int) []byte {
		return asm(OpPushConst, u32b(c), OpArrayLit, byte(0), u32b(1))
	}
	code := asm(one(0), one(1), one(2), OpArrayLit, byte(0), u32b(3), OpPop,
		one(0), OpArrayLit, byte(0), u32b(1), one(1), OpArrayLit, byte(0), u32b(1),
		OpCallNative, u32b(1), byte(2), callLog(1), OpRet)
	natives := []NativeRef{{Name: "console.log", ArgCount: 1}, {Name: "Array.concat", ArgCount: 2}}
	p := load(t, []Constant{num(1), num(2), num(3)}, natives,
		&Function{Name: "<module>", MaxStack: 4, Code: code})
	if got := collectEveryAllocation(t, p); got != "[ [ 1 ], [ 2 ] ]\n" {
		t.Errorf("got %q", got)
	}
}

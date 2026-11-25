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
	a.Elems, b.Elems = []Value{b}, []Value{a}
	m.heap.register(a)
	m.heap.register(b)
	keep := &Array{Elems: []Value{int32(1)}}
	m.heap.register(keep)
	m.globals = []Value{keep}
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
	inner := &Array{Elems: []Value{float64(1)}}
	outer := &Array{Elems: []Value{float64(2), inner, "s", nil}}
	m.heap.register(inner)
	m.heap.register(outer)
	m.globals = []Value{outer}
	m.collect()
	if inner.Elems == nil {
		t.Error("an array held in a mixed slot was freed")
	}
}

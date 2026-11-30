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
// so a temporary passed straight to a native stays a root while the native
// collects. Bytes.concat calls fitsErr and then reads its list again; were
// the list popped before the call, the collection would poison it and the
// result would be empty.
//
// Accounted sizes: each U wrapping 100 bytes is 48+132, the list 32+2*16,
// the outer U 48: 472 live. 300 bytes of garbage bring it to 772 <= 850.
// concat asks for 32+200: 1004 > 850 collects, the garbage goes, and
// 472+232 = 704 fits. The threshold is out of reach, so that is the only
// collection.
func TestNativeArgsAreRootsDuringCollection(t *testing.T) {
	u8 := func() []byte { // new U(Bytes.alloc(100))
		return asm(OpNew, u32b(1), OpDup, OpPushConst, u32b(0), OpCallNative, u32b(1), byte(1),
			OpSetField, u32b(1), u16b(0))
	}
	code := asm(OpNew, u32b(1), OpDup, // the U that will wrap the result
		u8(), u8(), OpArrayLit, byte(ReprPtr), u32b(2), // the temporary list
		OpPushConst, u32b(1), OpCallNative, u32b(1), byte(1), OpPop, // garbage
		OpPushNull, OpCallNative, u32b(2), byte(2), OpSetField, u32b(1), u16b(0),
		OpCallNative, u32b(3), byte(1), callLog(1), OpRet)
	types := []TypeInfo{{Name: "<none>"}, {Kind: TypeClass, Name: "U", Fields: []Field{{Name: "b", Slot: 0, Repr: ReprPtr}}}}
	natives := []NativeRef{{Name: "console.log", ArgCount: 1}, {Name: "Bytes.alloc", ArgCount: 1},
		{Name: "Bytes.concat", ArgCount: 2}, {Name: "Bytes.len", ArgCount: 1}}
	p := loadTyped(t, []Constant{num(100), num(268)}, types, natives,
		&Function{Name: "<module>", MaxStack: 6, Code: code})
	out := &sink{}
	m, err := New(p, out, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	m.SetGCThreshold(1 << 30)
	m.SetMemoryLimit(850)
	if err := m.Run(); err != nil {
		t.Fatal(err)
	}
	m.out.Flush()
	if s := m.Stats(); out.s != "200\n" || s.Collections != 1 {
		t.Errorf("got %q after %d collection(s)", out.s, s.Collections)
	}
}

// TestCompactArrayIsALeafAndAccountedAt8Bytes: a number[] holds no
// references, costs 8 bytes a slot, and is poisoned like any array.
func TestCompactArrayIsALeafAndAccountedAt8Bytes(t *testing.T) {
	m, err := New(counterProgram(t), io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	a := newNumArray(4)
	m.heap.register(Ref(a))
	m.globals = []Value{Ref(a)}
	m.collect()
	if live := m.Stats().Live; live != arrayBase+8*4 {
		t.Errorf("live %d, want %d", live, arrayBase+8*4)
	}
	poison(Ref(a))
	if a.nums != nil || a.Elems != nil {
		t.Error("poison must clear both forms")
	}
}

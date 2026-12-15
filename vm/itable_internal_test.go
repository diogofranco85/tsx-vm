package vm

import "testing"

// A view whose method has no vtable entry in the shape (an empty vtable, a
// slot past its end) must resolve through a field or to nil, never panic.
func TestResolveItableWithMismatchedMethodSlots(t *testing.T) {
	s := &Shape{Info: &TypeInfo{
		Fields:  []Field{{Name: "m", Slot: 0}},
		Methods: []Method{{Name: "m", Slot: 0}},
	}}
	view := &TypeInfo{Methods: []Method{{Name: "m", Slot: 0}}}
	it := resolveItable(s, view, nil)
	if it == nil || it.methods[0].field != 0 {
		t.Errorf("want the field m, got %+v", it)
	}
	s.Info.Fields = nil
	if resolveItable(s, view, nil) != nil {
		t.Errorf("want no itable")
	}
}

// Finding 1c: a class method with the view method's name but another arity or
// result kind does not satisfy the view, so INVOKE_INTERFACE never reaches it.
func TestResolveItableChecksTheMethodSignature(t *testing.T) {
	vts := []VTNode{{}, {Kind: VTNumber},
		{Kind: VTClosure, Elem: 1},                    // 2: () => number
		{Kind: VTClosure},                             // 3: () => void
		{Kind: VTClosure, List: []uint32{1}, Elem: 1}} // 4: (number) => number
	impl := &Function{Name: "C.m", ParamCount: 1, Result: 1}
	s := &Shape{Info: &TypeInfo{Methods: []Method{{Name: "m", Slot: 0}}}, VTable: []*Function{impl}}
	for sig, want := range map[uint32]bool{2: true, 3: false, 4: false} {
		view := &TypeInfo{Methods: []Method{{Name: "m", Slot: 0, Sig: sig}}}
		if got := resolveItable(s, view, vts) != nil; got != want {
			t.Errorf("view signature %d: satisfied = %v, want %v", sig, got, want)
		}
	}
}

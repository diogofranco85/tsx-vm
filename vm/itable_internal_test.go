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
	it := resolveItable(s, view)
	if it == nil || it.methods[0].field != 0 {
		t.Errorf("want the field m, got %+v", it)
	}
	s.Info.Fields = nil
	if resolveItable(s, view) != nil {
		t.Errorf("want no itable")
	}
}

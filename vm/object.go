package vm

import (
	"fmt"
	"strings"
)

// Object is a class instance or an object literal. Its shape is fixed at
// NEW, so every field access is an index into Fields.
//
// ponytail: objects live on the Go heap and Go's GC owns them, like arrays
// and closures; the stage-11 collector takes them over using Field.Repr.
type Object struct {
	Shape  *Shape
	Fields []Value
}

// Shape is the runtime form of a type table entry: a class or an object
// literal's shape, which objects point at, or an interface, which is only a
// view.
type Shape struct {
	Index int
	Info  *TypeInfo
	Super *Shape
	// VTable is a class's resolved method table; nil marks an abstract slot.
	VTable []*Function
	// view is this type's dense index among the views, or -1. itabs holds,
	// per view index, how an object of this shape satisfies that view; nil
	// when it does not have the members.
	view  int
	itabs []*itable
}

// itable maps a view's members onto one concrete shape: for each property
// the field it lives in, and for each method either a function (a class
// method, called with the receiver) or the field holding a closure (an
// object literal's function property, called without it).
type itable struct {
	props   []int
	methods []itabMethod
}

type itabMethod struct {
	fn    *Function
	field int
}

// buildShapes resolves the type table once at load: vtables and, for every
// (concrete shape, view) pair, the itable that makes GET_PROP, SET_PROP and
// INVOKE_INTERFACE two slice indexes and no name lookup.
//
// ponytail: itables are computed eagerly for every pair, which costs
// shapes x views entries. Cache them per call site, filled on first use,
// when programs grow large type tables.
func (m *Machine) buildShapes() {
	p := m.prog
	m.shapes = make([]*Shape, len(p.Types))
	var views []*Shape
	for i := range p.Types {
		s := &Shape{Index: i, Info: &p.Types[i], view: -1}
		if t := s.Info; t.Kind == TypeClass {
			s.VTable = make([]*Function, t.VTableSize)
			for _, me := range t.Methods {
				if me.FuncIndex != 0 {
					s.VTable[me.Slot] = p.Functions[me.FuncIndex]
				}
			}
		}
		if s.Info.Kind != TypeClass {
			s.view = len(views)
			views = append(views, s)
		}
		m.shapes[i] = s
	}
	for i, s := range m.shapes {
		if i == 0 {
			continue
		}
		if sup := s.Info.SuperIndex; sup != 0 {
			s.Super = m.shapes[sup]
		}
		if s.Info.Kind == TypeInterface {
			continue
		}
		s.itabs = make([]*itable, len(views))
		for _, v := range views {
			s.itabs[v.view] = resolveItable(s, v.Info)
		}
	}
}

// resolveItable matches a view's members to a shape by name.
func resolveItable(s *Shape, view *TypeInfo) *itable {
	fieldOf := func(name string) int {
		for _, f := range s.Info.Fields {
			if f.Name == name {
				return int(f.Slot)
			}
		}
		return -1
	}
	it := &itable{}
	for _, f := range view.Fields {
		slot := fieldOf(f.Name)
		if slot < 0 {
			return nil
		}
		it.props = append(it.props, slot)
	}
	for _, want := range view.Methods {
		entry := itabMethod{field: -1}
		for _, me := range s.Info.Methods {
			if me.Name == want.Name {
				entry.fn = s.VTable[me.Slot]
			}
		}
		if entry.fn == nil {
			if entry.field = fieldOf(want.Name); entry.field < 0 {
				return nil
			}
		}
		it.methods = append(it.methods, entry)
	}
	return it
}

// isA reports whether s is the class at index target or a subclass of it.
func (s *Shape) isA(target int) bool {
	for cur := s; cur != nil; cur = cur.Super {
		if cur.Index == target {
			return true
		}
	}
	return false
}

// objectAt checks the receiver of a member access, trapping on null with
// the member's name.
func (m *Machine) objectAt(v Value, typ uint32, slot uint16, methods bool) (*Object, error) {
	if v == nil {
		t := m.prog.Types[typ]
		name := "?"
		if methods && int(slot) < len(t.Methods) {
			name = t.Methods[slot].Name
		} else if !methods && int(slot) < len(t.Fields) {
			name = t.Fields[slot].Name
		}
		if methods {
			return nil, m.trapKind(KindTypeError, "cannot call '%s' of null", name)
		}
		return nil, m.trapKind(KindTypeError, "cannot read '%s' of null", name)
	}
	o, ok := v.(*Object)
	if !ok {
		return nil, m.trapKind(KindTypeError, "a member access needs an object, found %s", Inspect(v))
	}
	// The loader checked the slot against the static type; hand-written
	// bytecode may still pass an object of an unrelated shape.
	if !methods && int(slot) >= len(o.Fields) {
		return nil, m.trap("field slot %d is out of range for an object of type %s", slot, o.Shape.Info.Name)
	}
	return o, nil
}

// invoke runs method fn on the receiver under argc arguments.
func (m *Machine) invoke(fn *Function, argc int) error {
	if int(fn.ParamCount) != argc+1 {
		return m.trapKind(KindTypeError, "%q takes %d argument(s), called with %d", fn.Name, fn.ParamCount, argc+1)
	}
	return m.call(fn, argc+1)
}

// itab finds how obj satisfies the view typ.
func (m *Machine) itab(obj *Object, typ uint32) (*itable, error) {
	view := m.shapes[typ]
	if it := obj.Shape.itabs[view.view]; it != nil {
		return it, nil
	}
	return nil, m.trapKind(KindTypeError, "an object of type %s does not have the members of %s", obj.Shape.Info.Name, view.Info.Name)
}

// inspectObject renders an object like Node: `Point { x: 1, y: 2 }` for a
// class instance, `{ x: 1 }` for a literal, `{}` when empty.
func inspectObject(o *Object, path []Value) string {
	for _, p := range path {
		if p == Value(o) {
			return "[Circular]"
		}
	}
	path = append(path, o)
	prefix := ""
	if o.Shape.Info.Kind == TypeClass {
		prefix = o.Shape.Info.Name + " "
	}
	if len(o.Fields) == 0 {
		return prefix + "{}"
	}
	parts := make([]string, len(o.Fields))
	for i, f := range o.Shape.Info.Fields {
		parts[i] = fmt.Sprintf("%s: %s", f.Name, inspectNested(o.Fields[f.Slot], path))
	}
	return prefix + "{ " + strings.Join(parts, ", ") + " }"
}

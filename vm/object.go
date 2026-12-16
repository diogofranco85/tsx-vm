package vm

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Object is a class instance or an object literal. Its shape is fixed at
// NEW, so every field access is an index into Fields.
type Object struct {
	gcHeader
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
// (concrete shape, view) pair used, the itable that makes GET_PROP, SET_PROP and
// INVOKE_INTERFACE two slice indexes and no name lookup.
//
// Itables are resolved lazily per (shape, view) pair (itableFor).
func (m *Machine) buildShapes() {
	m.shapes = make([]*Shape, len(m.prog.Types))
	for i := range m.prog.Types {
		m.shapes[i] = &Shape{Index: i, Info: &m.prog.Types[i], view: -1}
	}
	m.resolveShapes()
}

// resolveShapes fills the vtable, super link and itables of every shape from
// the type table. Hot reload calls it again after appending shapes: the
// shapes themselves, which objects point at, are kept.
func (m *Machine) resolveShapes() {
	p := m.prog
	m.views = m.views[:0]
	for _, s := range m.shapes {
		s.view, s.itabs = -1, nil
		if t := s.Info; t.Kind == TypeClass {
			s.VTable = make([]*Function, t.VTableSize)
			for _, me := range t.Methods {
				if me.FuncIndex != 0 {
					s.VTable[me.Slot] = p.Functions[me.FuncIndex]
				}
			}
		}
		if s.Info.Kind != TypeClass {
			s.view = len(m.views)
			m.views = append(m.views, s)
		}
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
	}
}

// noItable marks a (shape, view) pair already resolved as not satisfied.
var noItable = &itable{}

// itableFor resolves, on first use, how s satisfies the view (nil: it does not).
// Eager tables cost shapes x views entries up front, which a crafted image
// makes quadratic; this costs only the pairs the program touches.
func (m *Machine) itableFor(s *Shape, view *Shape) *itable {
	if s.itabs == nil {
		s.itabs = make([]*itable, len(m.views))
	}
	it := s.itabs[view.view]
	if it == nil {
		if it = resolveItable(s, view.Info, m.prog.VTypes); it == nil {
			it = noItable
		}
		s.itabs[view.view] = it
	}
	if it == noItable {
		return nil
	}
	return it
}

// resolveItable matches a view's members to a shape by name.
func resolveItable(s *Shape, view *TypeInfo, vts []VTNode) *itable {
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
			if me.Name == want.Name && int(me.Slot) < len(s.VTable) {
				entry.fn = s.VTable[me.Slot]
			}
		}
		if entry.fn == nil {
			if entry.field = fieldOf(want.Name); entry.field < 0 || !fieldFits(s.Info, entry.field, vts, want) {
				return nil
			}
		} else if !entry.fn.fits(vts, want) {
			// Same name, another signature: a call through the view would
			// leave a different number of values than its site counts on.
			return nil
		}
		it.methods = append(it.methods, entry)
	}
	return it
}

// fits reports whether the class method fn can stand for the view's method
// want: the same number of parameters (besides the receiver) and a result
// that is a value exactly when the view's is. A method signature is a closure
// descriptor of vts; a program with no declarations has none to compare.
func (fn *Function) fits(vts []VTNode, want Method) bool {
	if want.Sig == 0 || int(want.Sig) >= len(vts) || vts[want.Sig].Kind != VTClosure {
		return true
	}
	sig := vts[want.Sig]
	return int(fn.ParamCount) == len(sig.List)+1 && (sig.Elem != 0) == fn.leavesValue()
}

// fieldFits is fits for a function property: the field's declared type must
// be a function of the view method's arity and result kind (or a union of
// those and null), because INVOKE_INTERFACE calls the closure in it.
func fieldFits(t *TypeInfo, slot int, vts []VTNode, want Method) bool {
	if want.Sig == 0 || int(want.Sig) >= len(vts) || vts[want.Sig].Kind != VTClosure {
		return true
	}
	vt := uint32(0)
	for _, f := range t.Fields {
		if int(f.Slot) == slot {
			vt = f.VT
		}
	}
	if vt == 0 || int(vt) >= len(vts) {
		return true
	}
	sig := vts[want.Sig]
	ok := func(m uint32) bool {
		if int(m) >= len(vts) {
			return false
		}
		n := vts[m]
		return n.Kind == VTNull || n.Kind == VTClosure && len(n.List) == len(sig.List) && (n.Elem != 0) == (sig.Elem != 0)
	}
	if n := vts[vt]; n.Kind == VTUnion {
		for _, m := range n.List {
			if !ok(m) {
				return false
			}
		}
		return true
	}
	return ok(vt)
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
	if isNull(v) {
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
	o, ok := tryObj(v)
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
	if it := m.itableFor(obj.Shape, view); it != nil {
		return it, nil
	}
	return nil, m.trapKind(KindTypeError, "an object of type %s does not have the members of %s", obj.Shape.Info.Name, view.Info.Name)
}

// inspectObject renders an object like Node: `Point { x: 1, y: 2 }` for a
// class instance, `{ x: 1 }` for a literal, `{}` when empty.
func inspectObject(o *Object, path []Value) string {
	for _, p := range path {
		if sameRef(p, Ref(o)) {
			return "[Circular]"
		}
	}
	if text, ok := inspectBytes(o); ok {
		return text
	}
	if envInspector != nil {
		if text, ok := envInspector(o); ok {
			return text
		}
	}
	path = append(path, Ref(o))
	if text, ok := inspectWeb(o, path); ok {
		return text
	}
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

// inspectWeb prints a Date as Node does, and the Fetch API classes like Node: Headers as its pairs,
// Request and Response with their public fields and no internals. The classes
// are recognized by name and private layout (stdlib/modules/http.tsv), so a
// user's own `class Response` still prints its fields.
func inspectWeb(o *Object, path []Value) (string, bool) {
	names := make([]string, len(o.Shape.Info.Fields))
	for i, f := range o.Shape.Info.Fields {
		names[i] = f.Name
	}
	layout := strings.Join(names, ",")
	get := func(n string) Value { v, _, _ := o.field(n); return v }
	show := func(n string) string { return n + ": " + inspectNested(get(n), path) }
	switch {
	case o.Shape.Info.Name == "Date" && layout == "t":
		// As Node prints a Date: its ISO form, or Invalid Date.
		ms := asNum(get("t"))
		if math.IsNaN(ms) {
			return "Invalid Date", true
		}
		return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z"), true
	case o.Shape.Info.Name == "Headers" && layout == "ks,vs":
		ks, vs := asArr(get("ks")), asArr(get("vs"))
		merged := map[string]string{}
		var order []string
		for i := 0; i < ks.Len(); i++ {
			key := asStr(ks.At(i))
			if _, seen := merged[key]; seen {
				merged[key] += ", " + asStr(vs.At(i))
				continue
			}
			merged[key] = asStr(vs.At(i))
			order = append(order, key)
		}
		sort.Strings(order)
		if len(order) == 0 {
			return "Headers {}", true
		}
		parts := make([]string, len(order))
		for i, k := range order {
			parts[i] = quoteJS(k) + ": " + quoteJS(merged[k])
		}
		return "Headers { " + strings.Join(parts, ", ") + " }", true
	case o.Shape.Info.Name == "Request" && layout == "method,url,headers,body,redirect":
		return "Request { " + strings.Join([]string{show("method"), show("url"), show("headers"), bodyUsed(o), show("redirect")}, ", ") + " }", true
	case o.Shape.Info.Name == "Response" && layout == "status,statusText,ok,headers,body,url,redirected":
		return "Response { " + strings.Join([]string{show("status"), show("statusText"), show("ok"), show("url"), show("redirected"), show("headers"), bodyUsed(o)}, ", ") + " }", true
	}
	return "", false
}

// bodyUsed renders the bodyUsed flag of a Request or Response's Body.
func bodyUsed(o *Object) string {
	b, _, _ := o.field("body")
	if body, ok := tryObj(b); ok {
		if used, _, ok := body.field("bodyUsed"); ok {
			return "bodyUsed: " + Format(used)
		}
	}
	return "bodyUsed: false"
}

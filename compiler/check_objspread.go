package compiler

import (
	"slices"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Object spread `{ a: 1, ...o, b }` (spec/types.md, "Object spread"). It
// lowers to existing opcodes: the literal allocates the final shape and each
// field is read from the source and stored, left to right, so no bytecode is
// new. Only the fields of the source's static type are copied.

// spreadPlan says how an object literal with spread entries is built.
type spreadPlan struct {
	props map[int]*spreadProp // by index in ObjectLit.Props
}

// spreadProp is the plan of one entry.
type spreadProp struct {
	Nullable bool // the source may be null: it then copies nothing
	Fields   []spreadField
}

type spreadField struct {
	Name     string
	Type     Type
	Optional bool // an optional source field: null means absent, it overrides nothing
	Get      *Access
	Dead     bool
}

// spreadFields lists what a spread of an object or class type copies: the
// public fields (never methods, getters, private or static members).
func spreadFields(t Type) []spreadField {
	var out []spreadField
	if t.IsClass() {
		for _, f := range t.obj().class.fields {
			if f.access == "private" || f.access == "protected" {
				continue
			}
			ft := f.typ
			if f.optional {
				ft = ft.OrNull()
			}
			out = append(out, spreadField{Name: f.name, Type: ft, Optional: f.optional,
				Get: &Access{Kind: AccField, Type: t, Slot: f.slot}})
		}
		return out
	}
	for _, m := range t.obj().members {
		if m.Method {
			continue
		}
		_, slot, _ := viewSlot(t, m.Name)
		out = append(out, spreadField{Name: m.Name, Type: m.Type, Optional: m.Optional,
			Get: &Access{Kind: AccProp, Type: t, Slot: slot}})
	}
	return out
}

// spreadSource checks the operand of a spread and returns its object type
// without null and whether it was nullable.
func (c *checker) spreadSource(p ObjProp) (Type, bool, error) {
	t, err := c.expr(p.Value)
	if err != nil {
		return TypeInvalid, false, err
	}
	base, nullable := t.NonNull(), t.IsNullable()
	switch {
	case base.IsUnion():
		return TypeInvalid, false, c.errAt(p.Value.Position(),
			"cannot spread %s: a union of object types cannot be spread; narrow it to one type first", t)
	case base.IsClass():
		if k := base.obj().class; k.decl != nil && isStdFile(fileName(k.decl.Pos.File)) {
			return TypeInvalid, false, c.errAt(p.Value.Position(),
				"cannot spread %s: instances of library classes cannot be spread", t)
		}
	case !base.IsObject():
		return TypeInvalid, false, c.errAt(p.Value.Position(),
			"cannot spread %s: only objects and class instances can be spread into an object", t)
	}
	return base, nullable, nil
}

// objSpreadLit checks an object literal that has spread entries. Later entries
// override earlier ones; the result is a plain object type, assignable to
// `want` structurally. Explicit entries are checked against `want` (known
// properties only); what comes from a spread is not an excess property.
func (c *checker) objSpreadLit(x *ObjectLit, want Type) (Type, error) {
	plan := &spreadPlan{props: map[int]*spreadProp{}}
	var ms []member
	index := map[string]int{}
	for i, p := range x.Props {
		sp := &spreadProp{}
		plan.props[i] = sp
		if !p.Spread {
			t := c.explicitProp(p, want)
			if t.err != nil {
				return TypeInvalid, t.err
			}
			set(&ms, index, member{Name: p.Name, Type: t.typ})
			sp.Fields = []spreadField{{Name: p.Name}}
			continue
		}
		src, nullable, err := c.spreadSource(p)
		if err != nil {
			return TypeInvalid, err
		}
		sp.Nullable = nullable
		for _, f := range spreadFields(src) {
			if slices.Contains(p.Except, f.Name) {
				continue
			}
			f.Get.Type = src
			sp.Fields = append(sp.Fields, f)
			optional := f.Optional || nullable
			j, had := index[f.Name]
			switch {
			case !optional:
				set(&ms, index, member{Name: f.Name, Type: f.Type})
			case had:
				prev := ms[j]
				ms[j].Type = UnionOf([]Type{prev.Type, f.Type.NonNull()})
				if prev.Optional && f.Type.IsNullable() {
					ms[j].Type = ms[j].Type.OrNull()
				}
			default:
				set(&ms, index, member{Name: f.Name, Type: f.Type.OrNull(), Optional: true})
			}
		}
	}
	// With an expected object type the literal takes exactly its members, as
	// a plain literal does: what the spreads bring beyond them is dropped.
	var shapeFields []member
	inShape := func(string) bool { return true }
	result := ObjectOf(plainMembers(ms))
	if want.IsObject() {
		for _, wm := range want.obj().members {
			j, ok := index[wm.Name]
			switch {
			case !ok && !wm.Optional:
				return TypeInvalid, c.errAt(x.Pos, "property '%s' is missing in the object literal; type %s requires it", wm.Name, want)
			case ok && !c.assignableTo(ms[j].Type, wm.Type):
				return TypeInvalid, c.errAt(x.Pos, "property '%s' expects %s, found %s", wm.Name, wm.Type, ms[j].Type)
			}
			shapeFields = append(shapeFields, member{Name: wm.Name, Type: wm.Type})
		}
		inShape = func(n string) bool { _, ok := want.obj().member(n); return ok }
		result = want
	} else {
		shapeFields = plainMembers(ms)
	}
	// A later entry that always sets a field makes the earlier writes dead
	// (they are skipped; an explicit one is an error, as in TS).
	definite := map[string]bool{}
	for i := len(x.Props) - 1; i >= 0; i-- {
		sp := plan.props[i]
		for k := len(sp.Fields) - 1; k >= 0; k-- {
			f := &sp.Fields[k]
			overridden := definite[f.Name]
			f.Dead = overridden || !inShape(f.Name)
			if overridden && !x.Props[i].Spread {
				return TypeInvalid, c.errAt(x.Props[i].NamePos,
					"'%s' is specified more than once, so this usage will be overwritten by a later spread", f.Name)
			}
			if !overridden && !f.Optional && !sp.Nullable {
				definite[f.Name] = true
			}
		}
	}
	c.info.Shapes[x] = ObjectOf(shapeFields)
	c.info.Spreads[x] = plan
	return result, nil
}

// plainMembers is ms as plain mutable fields (a spread result is not
// readonly), keeping the optional marks.
func plainMembers(ms []member) []member {
	out := make([]member, len(ms))
	for i, m := range ms {
		out[i] = member{Name: m.Name, Type: m.Type, Optional: m.Optional}
	}
	return out
}

type propResult struct {
	typ Type
	err error
}

// explicitProp checks `name: value` inside a spread literal.
func (c *checker) explicitProp(p ObjProp, want Type) propResult {
	ctx := TypeInvalid
	if want.IsObject() {
		mem, ok := want.obj().member(p.Name)
		if !ok {
			return propResult{err: c.errAt(p.NamePos,
				"object literal may only specify known properties: '%s' does not exist in type %s", p.Name, want)}
		}
		ctx = mem.Type
	}
	var t Type
	var err error
	if ctx != TypeInvalid {
		t, err = c.expect(p.Value, ctx)
	} else {
		t, err = c.expr(p.Value)
	}
	if err != nil {
		return propResult{err: err}
	}
	switch t {
	case TypeVoid:
		return propResult{err: c.errAt(p.Value.Position(), "property %q cannot be void", p.Name)}
	case TypeNull:
		if ctx == TypeInvalid {
			return propResult{err: c.errAt(p.Value.Position(),
				"cannot infer the type of property %q from null alone; annotate the object", p.Name)}
		}
		t = ctx
	}
	return propResult{typ: t}
}

// set replaces a member of the same name in place (the first position wins,
// as in JS) or appends it.
func set(ms *[]member, index map[string]int, m member) {
	if j, ok := index[m.Name]; ok {
		(*ms)[j] = m
		return
	}
	index[m.Name] = len(*ms)
	*ms = append(*ms, m)
}

// objSpreadLit emits the literal: allocate the shape, then each entry in
// order. A spread operand is evaluated once into a scratch local.
func (g *gen) objSpreadLit(x *ObjectLit, plan *spreadPlan) error {
	shape := g.info.Shapes[x]
	g.emitU32(vm.OpNew, g.typeIndex(shape))
	g.push(1)
	for i, p := range x.Props {
		sp := plan.props[i]
		if !p.Spread {
			g.dupObj()
			if err := g.expr(p.Value); err != nil {
				return err
			}
			g.setField(shape, p.Name)
			continue
		}
		if err := g.expr(p.Value); err != nil {
			return err
		}
		src := Ref{Slot: g.temp()}
		g.store(src)
		skip := -1
		if sp.Nullable {
			g.load(src)
			skip = g.emitJump(vm.OpJumpIfNull)
			g.pop(1)
		}
		for _, f := range sp.Fields {
			if f.Dead {
				continue
			}
			if f.Optional {
				v := Ref{Slot: g.temp()}
				g.load(src)
				g.getMember(f.Get)
				g.store(v)
				g.load(v)
				none := g.emitJump(vm.OpJumpIfNull)
				g.pop(1)
				g.dupObj()
				g.load(v)
				g.setField(shape, f.Name)
				g.patch(none)
				continue
			}
			g.dupObj()
			g.load(src)
			g.getMember(f.Get)
			g.setField(shape, f.Name)
		}
		if skip >= 0 {
			g.patch(skip)
		}
	}
	return nil
}

func (g *gen) dupObj() {
	g.emit(vm.OpDup)
	g.push(1)
}

// setField stores the value on top of the stack into the field `name` of
// the object just under it, and pops both.
func (g *gen) setField(shape Type, name string) {
	_, slot, _ := viewSlot(shape, name)
	g.emitTyped(vm.OpSetField, shape, slot)
	g.pop(2)
}

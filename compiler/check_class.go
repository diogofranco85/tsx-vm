package compiler

import (
	"fmt"
	"math"
	"strings"
)

// Object types, interfaces and classes (stage 9b). See spec/types.md §8.

// classInfo is a checked class.
type classInfo struct {
	decl *ClassDecl
	// eventMaps are the event maps of the @OnEvent methods the class itself
	// declares (stage 34c); the container subscribes an instance to each.
	eventMaps []Type
	name      string
	typ       Type
	base      *classInfo
	subs      []*classInfo
	// fields holds every instance field, inherited ones first; a field's
	// index is its slot. vtable holds every method slot the same way.
	fields []*fieldInfo
	vtable []*methodInfo
	// statics are the static fields, as globals named "C.x", in declaration
	// order; smethods the static methods.
	statics  []*staticField
	smethods map[string]*FuncDecl
	ctor     *FuncDecl
	ctorSig  Signature
	// ctorOptional counts the constructor's trailing optional parameters.
	ctorOptional int
	// impls are the interfaces the class implements, resolved.
	impls []Type
	// A generic class instance carries the binding of its type parameters
	// (tenv), the instantiation that made it (inst) and its generic methods,
	// which are instantiated on use (gmethods). state tracks the layout.
	tenv     map[string]Type
	inst     *inst
	gmethods map[string]*ClassMember
	gstatics map[string]*ClassMember
	state    classState
	// saccs are the static getters and setters by hidden name ("get$x").
	saccs map[string]*ClassMember
}

type classState int

const (
	classNew classState = iota
	classBuilding
	classBuilt
)

type fieldInfo struct {
	name     string
	typ      Type
	slot     int
	access   string
	readonly bool
	optional bool
	owner    *classInfo
	pos      Pos
	// assigned: an optional field, which holds null until it is assigned.
	assigned bool
}

type methodInfo struct {
	name   string
	typ    Type // the function type, without the receiver
	slot   int
	access string
	final  bool
	owner  *classInfo
	fn     *FuncDecl // nil when abstract
	// accessor is "get" or "set" for the hidden method of a getter or
	// setter, and prop the property it serves; the method is named
	// "get$prop" or "set$prop".
	accessor string
	prop     string
	// params are the declared parameters, without the receiver; callers fill
	// the omitted optional ones from them.
	params []Param
}

type staticField struct {
	member *ClassMember
	sym    *symbol
	access string
}

func (k *classInfo) extends(b *classInfo) bool {
	for cur := k; cur != nil; cur = cur.base {
		if cur == b {
			return true
		}
	}
	return false
}

func (k *classInfo) field(name string) *fieldInfo {
	for _, f := range k.fields {
		if f.name == name {
			return f
		}
	}
	return nil
}

func (k *classInfo) method(name string) *methodInfo {
	for _, m := range k.vtable {
		if m.name == name {
			return m
		}
	}
	return nil
}

// accessors returns the getter and the setter of property name, which are
// the hidden methods get$name and set$name; either may be nil.
func (k *classInfo) accessors(name string) (get, set *methodInfo) {
	return k.method("get$" + name), k.method("set$" + name)
}

func (k *classInfo) static(name string) *staticField {
	for _, s := range k.statics {
		if s.member.Name == name {
			return s
		}
	}
	return nil
}

// overridden reports whether some subclass replaces the method in slot.
func (k *classInfo) overridden(slot int) bool {
	for _, s := range k.subs {
		if s.vtable[slot] != k.vtable[slot] || s.overridden(slot) {
			return true
		}
	}
	return false
}

// fieldAdder returns a subclass, at any depth, that declares fields of its
// own, or nil. Such fields are assigned after this class's constructor
// runs, so `this` must not escape it.
func (k *classInfo) fieldAdder() *classInfo {
	for _, s := range k.subs {
		if len(s.fields) > len(k.fields) {
			return s
		}
		if a := s.fieldAdder(); a != nil {
			return a
		}
	}
	return nil
}

// AccessKind says how a property read, a write or a method call compiles.
type AccessKind int

const (
	// AccField is GET_FIELD/SET_FIELD at a constant slot of a class.
	AccField AccessKind = iota
	// AccProp is GET_PROP/SET_PROP through a structural view.
	AccProp
	// AccVirtual is INVOKE_VIRTUAL through the receiver's vtable.
	AccVirtual
	// AccDirect is a CALL of a known method with the receiver first.
	AccDirect
	// AccInterface is INVOKE_INTERFACE through a structural view.
	AccInterface
	// AccAccessor is a property read or write that calls a getter or a
	// setter: Get and Set are calls of the hidden methods (AccDirect or
	// AccVirtual, or AccDirect of a plain function for a static accessor).
	AccAccessor
)

// Access is a resolved member access: the static type whose layout or view
// it uses, the slot (field, vtable or view member), and for AccDirect the
// function called.
type Access struct {
	Kind AccessKind
	Type Type
	Slot int
	Func int
	// Get and Set are set for AccAccessor; nil when that half is missing.
	Get, Set *Access
	// Static: the accessor is a static one and has no receiver.
	Static bool
}

// Bound is a method used as a value: Recv holds the receiver, which the
// synthesized Lit captures (spec/types.md §8).
type Bound struct {
	Lit  *FuncLit
	Recv *symbol
}

// --- declarations ---

// declareTypes creates the named types of interfaces and classes, so that
// any annotation can refer to them before their members are known.
func (c *checker) declareTypes(f *File) error {
	seen := map[string]Pos{}
	for _, a := range f.Aliases {
		seen[a.Name] = a.NamePos
	}
	claim := func(name string, at Pos) error {
		if _, isBuiltin := builtinTypes[name]; isBuiltin {
			return c.errAt(at, "cannot redeclare the built-in type %q", name)
		}
		if prev, ok := seen[name]; ok {
			return c.errAt(at, "type %q is already declared at line %d", name, prev.Line)
		}
		seen[name] = at
		return nil
	}
	for _, d := range f.Interfaces {
		if err := claim(d.Name, d.NamePos); err != nil {
			return err
		}
		if len(d.TypeParams) > 0 {
			c.gifaces[d.Name] = d
			continue
		}
		c.named[d.Name] = newObjectType(typeObject, &objInfo{name: d.Name})
		c.ifaces[d.Name] = d
	}
	for _, d := range f.Classes {
		if err := claim(d.Name, d.NamePos); err != nil {
			return err
		}
		if isGlobalName(d.Name) {
			return c.errAt(d.NamePos, "cannot redeclare the builtin %q", d.Name)
		}
		if len(d.TypeParams) > 0 {
			c.gclasses[d.Name] = d
			continue
		}
		k := &classInfo{decl: d, name: d.Name, smethods: map[string]*FuncDecl{},
			gmethods: map[string]*ClassMember{}, gstatics: map[string]*ClassMember{}}
		k.typ = newObjectType(typeClass, &objInfo{name: d.Name, class: k})
		c.named[d.Name] = k.typ
		c.classes[d.Name] = k
	}
	for _, fn := range f.Funcs {
		if _, isClass := c.classes[fn.Name]; isClass {
			return c.errAt(fn.NamePos, "%q is already declared as a class", fn.Name)
		}
	}
	return nil
}

// resolveObjectNode resolves an object type literal.
func (c *checker) resolveObjectNode(n *TypeNode) (Type, error) {
	ms, err := c.members(n.Props, nil)
	if err != nil {
		return TypeInvalid, err
	}
	return ObjectOf(ms), nil
}

// members resolves member signatures, appended to inherited ones.
func (c *checker) members(props []*PropSig, inherited []member) ([]member, error) {
	out := append([]member{}, inherited...)
	own := map[string]bool{}
	for _, p := range props {
		if own[p.Name] {
			return nil, c.errAt(p.Pos, "duplicate member %q", p.Name)
		}
		own[p.Name] = true
		t, err := c.resolve(p.Type)
		if err != nil {
			return nil, err
		}
		m := member{Name: p.Name, Type: t, Optional: p.Optional, Readonly: p.Readonly, Method: p.Method}
		if p.Optional {
			m.Type = t.OrNull()
		}
		replaced := false
		for i, prev := range out {
			if prev.Name == p.Name {
				if !equivalent(prev.Type, m.Type) || prev.Method != m.Method {
					return nil, c.errAt(p.Pos, "member %q has type %s here but %s in a base interface", p.Name, m.Type, prev.Type)
				}
				out[i], replaced = m, true
			}
		}
		if !replaced {
			out = append(out, m)
		}
	}
	return out, nil
}

// resolveInterface fills an interface's members, its bases' first.
func (c *checker) resolveInterface(d *InterfaceDecl, done map[string]bool) error {
	key := "interface " + declKey(d.Pos, d.Name)
	if done[key] {
		return nil
	}
	if c.resolving[key] {
		return c.errAt(d.NamePos, "interface %q extends itself", d.Name)
	}
	c.resolving[key] = true
	defer delete(c.resolving, key)
	inherited, err := c.baseMembers(d.Name, d.Extends)
	if err != nil {
		return err
	}
	ms, err := c.members(d.Props, inherited)
	if err != nil {
		return err
	}
	c.named[d.Name].obj().members = ms
	done[key] = true
	return nil
}

// orderClasses links each class to its base and returns them bases first.
func (c *checker) orderClasses(f *File) ([]*classInfo, error) {
	for _, d := range f.Classes {
		if d.Extends == nil || len(d.TypeParams) > 0 {
			continue
		}
		k := c.classes[d.Name]
		base, ok := c.classes[d.Extends.Name]
		if c.isGenericName(d.Extends.Name) || len(d.Extends.Args) > 0 {
			bt, err := c.resolve(d.Extends)
			if err != nil {
				return nil, err
			}
			base, ok = bt.obj().class, bt.IsClass()
		}
		if !ok {
			return nil, c.errAt(d.Extends.Pos, "a class can only extend a class; %q is not one", d.Extends.Name)
		}
		if base.decl.Final {
			if base.decl.Record {
				return nil, c.errAt(d.Extends.Pos, "cannot extend the record %q: a record is final", base.name)
			}
			return nil, c.errAt(d.Extends.Pos, "cannot extend the final class %q", base.name)
		}
		k.base = base
		base.subs = append(base.subs, k)
	}
	var out []*classInfo
	state := map[*classInfo]int{} // 1 visiting, 2 done
	var visit func(k *classInfo) error
	visit = func(k *classInfo) error {
		switch state[k] {
		case 1:
			return c.errAt(k.decl.NamePos, "class %q extends itself", k.name)
		case 2:
			return nil
		}
		state[k] = 1
		// A base from another module was ordered, built and checked with
		// that module: listing it again would repeat its metadata.
		if k.base != nil && k.base.inst == nil && k.base.decl.Pos.File == k.decl.Pos.File {
			if err := visit(k.base); err != nil {
				return err
			}
		}
		state[k] = 2
		out = append(out, k)
		return nil
	}
	for _, d := range f.Classes {
		if len(d.TypeParams) > 0 {
			continue
		}
		if err := visit(c.classes[d.Name]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// literalFieldType gives an unannotated field its type from a literal or a
// `new C(...)` initializer, the forms whose type is known without checking.
//
// ponytail: full inference of field initializers needs them checked before
// method bodies; annotate the field when the initializer is anything else.
func (c *checker) literalFieldType(m *ClassMember) (Type, error) {
	switch v := m.Value.(type) {
	case *NumberLit:
		return TypeNumber, nil
	case *StringLit:
		return TypeString, nil
	case *TemplateLit:
		return TypeString, nil
	case *BoolLit:
		return TypeBool, nil
	case *BigIntLit:
		return TypeBigInt, nil
	case *NewExpr:
		if k, ok := c.classes[v.Class]; ok {
			return k.typ, nil
		}
	}
	return TypeInvalid, c.errAt(m.NamePos,
		"field %q needs a type annotation; only a literal or a non-generic 'new C(...)' initializer gives its type", m.Name)
}

func (c *checker) memberType(m *ClassMember) (Type, error) {
	var t Type
	var err error
	if m.Type != nil {
		t, err = c.resolve(m.Type)
	} else {
		t, err = c.literalFieldType(m)
	}
	if err != nil {
		return TypeInvalid, err
	}
	if m.Optional {
		t = t.OrNull()
	}
	return t, nil
}

// buildClass lays out a class: fields, vtable, statics and constructor. Its
// base is already built.
func (c *checker) buildClass(k *classInfo) error {
	d := k.decl
	if k.base != nil {
		k.fields = append([]*fieldInfo{}, k.base.fields...)
		k.vtable = append([]*methodInfo{}, k.base.vtable...)
	}
	own := map[string]Pos{}
	claim := func(name string, at Pos, static bool) error {
		// A static member and an instance member may share a name, as in
		// JS (`Response.json(v)` and `res.json()`): they live in different
		// tables, so each kind is claimed on its own.
		key := name
		if static {
			key = "static " + name
		}
		if prev, ok := own[key]; ok {
			return c.errAt(at, "member %q is already declared at line %d", name, prev.Line)
		}
		pre := key[:len(key)-len(name)]
		others := []string{"get$" + name, "set$" + name}
		if strings.HasPrefix(name, "get$") || strings.HasPrefix(name, "set$") {
			others = []string{name[4:]}
		}
		for _, o := range others {
			if prev, ok := own[pre+o]; ok {
				return c.errAt(at, "member %q is already declared at line %d; a getter or setter cannot share a name with a field or method", name[strings.Index(name, "$")+1:], prev.Line)
			}
		}
		own[key] = at
		if !static && k.base != nil && k.base.field(name) != nil {
			return c.errAt(at, "field %q is already declared in base class %q", name, k.base.field(name).owner.name)
		}
		return nil
	}
	addField := func(f *fieldInfo) error {
		if err := claim(f.name, f.pos, false); err != nil {
			return err
		}
		if k.base != nil && k.base.method(f.name) != nil {
			return c.errAt(f.pos, "field %q conflicts with a method of base class %q", f.name, k.base.name)
		}
		if k.base != nil {
			if g, st := k.base.accessors(f.name); g != nil || st != nil {
				return c.errAt(f.pos, "field %q conflicts with a getter or setter of base class %q", f.name, k.base.name)
			}
		}
		f.slot, f.owner = len(k.fields), k
		k.fields = append(k.fields, f)
		return nil
	}
	if d.Ctor != nil {
		for _, p := range d.Ctor.Params {
			if !p.Property {
				continue
			}
			t, err := c.resolve(p.Type)
			if err != nil {
				return err
			}
			if err := addField(&fieldInfo{name: p.Name, typ: t, access: p.Access, readonly: p.Readonly,
				pos: p.Pos}); err != nil {
				return err
			}
		}
	}
	for _, m := range d.Members {
		switch {
		case m.Fn != nil:
			if err := c.addMethod(k, m, claim); err != nil {
				return err
			}
		case m.Static:
			if err := c.addStatic(k, m, claim); err != nil {
				return err
			}
		default:
			t, err := c.memberType(m)
			if err != nil {
				return err
			}
			if err := addField(&fieldInfo{name: m.Name, typ: t, access: m.Access, readonly: m.Readonly,
				optional: m.Optional, pos: m.NamePos, assigned: m.Optional}); err != nil {
				return err
			}
		}
	}
	if !d.Abstract {
		for _, mi := range k.vtable {
			if mi.fn == nil {
				if mi.accessor != "" {
					return c.errAt(d.NamePos, "class %q must implement the abstract %ster %q of %q", k.name, mi.accessor, mi.prop, mi.owner.name)
				}
				return c.errAt(d.NamePos, "class %q must implement the abstract method %q of %q", k.name, mi.name, mi.owner.name)
			}
		}
	}
	if err := c.checkAccessorPairs(k); err != nil {
		return err
	}
	k.typ.obj().members = publicMembers(k)
	return c.buildCtor(k)
}

// publicMembers is the class as a structural type sees it.
func publicMembers(k *classInfo) []member {
	var out []member
	for _, f := range k.fields {
		if f.access == "" {
			out = append(out, member{Name: f.name, Type: f.typ, Optional: f.optional, Readonly: f.readonly})
		}
	}
	for _, m := range k.vtable {
		if m.access == "" && m.accessor == "" {
			out = append(out, member{Name: m.name, Type: m.typ, Method: true})
		}
	}
	return out
}

// checkAccessorPairs requires a getter and a setter of one property to have
// the same type, counting the half a class inherits (spec/decisions.md).
func (c *checker) checkAccessorPairs(k *classInfo) error {
	for _, g := range k.vtable {
		if g.accessor != "get" {
			continue
		}
		_, s := k.accessors(g.prop)
		if s == nil || (g.owner != k && s.owner != k) {
			continue
		}
		if g.access != s.access {
			return c.errAt(accessorPos(k, g.prop), "the getter and the setter of '%s' must have the same visibility", g.prop)
		}
		if st := s.typ.Params()[0]; !equivalent(g.typ.Result(), st) {
			return c.errAt(accessorPos(k, g.prop), "the getter of '%s' returns %s but its setter takes %s; both must have the same type",
				g.prop, g.typ.Result(), st)
		}
	}
	for name, g := range k.saccs {
		if g.Accessor != "get" {
			continue
		}
		s := k.saccs["set$"+name[4:]]
		if s == nil {
			continue
		}
		gt, st := c.info.Sigs[c.info.FuncOf[g.Fn]], c.info.Sigs[c.info.FuncOf[s.Fn]]
		if g.Access != s.Access {
			return c.errAt(s.NamePos, "the getter and the setter of '%s' must have the same visibility", g.Prop)
		}
		if !equivalent(gt.Result, st.Params[0]) {
			return c.errAt(s.NamePos, "the getter of '%s' returns %s but its setter takes %s; both must have the same type",
				g.Prop, gt.Result, st.Params[0])
		}
	}
	return nil
}

// accessorPos is where a getter or setter of prop is declared in k, for
// diagnostics; the class name when both are inherited.
func accessorPos(k *classInfo, prop string) Pos {
	for _, m := range k.decl.Members {
		if m.Prop == prop && !m.Static {
			return m.NamePos
		}
	}
	return k.decl.NamePos
}

// methodSig resolves a method's signature without the receiver.
func (c *checker) methodSig(fn *FuncDecl) (Signature, error) {
	if err := c.checkParamNames(fn); err != nil {
		return Signature{}, err
	}
	return c.signature(fn)
}

// label names a method, getter or setter in a message.
func (m *ClassMember) label() string {
	if m.Accessor != "" {
		return m.Accessor + "ter"
	}
	return "method"
}

// shown is the name the user wrote.
func (m *ClassMember) shown() string {
	if m.Accessor != "" {
		return m.Prop
	}
	return m.Name
}

func (c *checker) addMethod(k *classInfo, m *ClassMember, claim func(string, Pos, bool) error) error {
	fn := m.Fn
	what, name := m.label(), m.shown()
	if m.Accessor != "" {
		if k.base != nil && k.base.field(m.Prop) != nil {
			return c.errAt(m.NamePos, "%s %q conflicts with a field of base class %q", what, name, k.base.name)
		}
		if k.base != nil && k.base.method(m.Prop) != nil {
			return c.errAt(m.NamePos, "%s %q conflicts with a method of base class %q", what, name, k.base.name)
		}
	} else if k.base != nil {
		if g, st := k.base.accessors(m.Name); g != nil || st != nil {
			return c.errAt(m.NamePos, "method %q conflicts with a getter or setter of base class %q", m.Name, k.base.name)
		}
	}
	if err := claim(m.Name, m.NamePos, m.Static); err != nil {
		return err
	}
	if m.Abstract && !k.decl.Abstract {
		return c.errAt(m.NamePos, "abstract %s %q can only be declared in an abstract class", what, name)
	}
	if m.Abstract && m.Static {
		return c.errAt(m.NamePos, "a static %s cannot be abstract", what)
	}
	if m.Name == "constructor" {
		return c.errAt(m.NamePos, "'constructor' cannot be a method name")
	}
	if len(fn.TypeParams) > 0 {
		if prev := k.method(m.Name); prev != nil {
			return c.errAt(m.NamePos, "a generic method cannot override a method of %q", prev.owner.name)
		}
		if owner, _ := k.genericMethod(m.Name, m.Static); owner != nil {
			return c.errAt(m.NamePos, "a generic method cannot override the generic method of %q", owner.name)
		}
		if m.Override {
			return c.errAt(m.NamePos, "method %q is marked 'override' but base class has no such method", m.Name)
		}
		if m.Static {
			k.gstatics[m.Name] = m
		} else {
			k.gmethods[m.Name] = m
		}
		return nil
	}
	if owner, _ := k.genericMethod(m.Name, m.Static); owner != nil {
		return c.errAt(m.NamePos, "method %q cannot override the generic method of %q", m.Name, owner.name)
	}
	sig, err := c.methodSig(fn)
	if err != nil {
		return err
	}
	fn.Name = k.name + "." + m.Name
	if m.Static {
		k.smethods[m.Name] = fn
		c.register(fn, sig)
		if m.Accessor != "" {
			if k.saccs == nil {
				k.saccs = map[string]*ClassMember{}
			}
			k.saccs[m.Name] = m
		}
		return nil
	}
	mi := &methodInfo{name: m.Name, typ: sig.Func(), access: m.Access, final: m.Final, owner: k,
		params: fn.Params, accessor: m.Accessor, prop: m.Prop}
	if !m.Abstract {
		mi.fn = fn
		fn.Params = append([]Param{{Pos: fn.Pos, Name: "this"}}, fn.Params...)
		full := Signature{Name: fn.Name, Params: append([]Type{k.typ}, sig.Params...), Result: sig.Result, Rest: sig.Rest}
		c.register(fn, full)
	}
	if len(fn.Params) > math.MaxUint8-1 {
		return c.errAt(m.NamePos, "a method takes at most %d parameters", math.MaxUint8-2)
	}
	if prev := k.method(m.Name); prev != nil {
		if mi.fn == nil {
			return c.errAt(m.NamePos, "abstract %s %q cannot override a %s of %q", what, name, what, prev.owner.name)
		}
		if prev.access == "private" {
			return c.errAt(m.NamePos, "%s %q cannot override the private %s of %q", what, name, what, prev.owner.name)
		}
		if !m.Override {
			return c.errAt(m.NamePos, "%s %q overrides a %s of %q and must be declared 'override'",
				what, name, what, prev.owner.name)
		}
		if prev.final {
			return c.errAt(m.NamePos, "%s %q is final in %q and cannot be overridden", what, name, prev.owner.name)
		}
		if why := overrideMismatch(prev.typ, mi.typ); why != "" {
			return c.errAt(m.NamePos, "%s %q does not match the type %s it has in %q: %s",
				what, name, prev.typ, prev.owner.name, why)
		}
		if accessRank(mi.access) < accessRank(prev.access) {
			return c.errAt(m.NamePos, "%s %q cannot be less visible than it is in %q", what, name, prev.owner.name)
		}
		mi.slot = prev.slot
		k.vtable[prev.slot] = mi
		return nil
	}
	if m.Override {
		return c.errAt(m.NamePos, "%s %q is marked 'override' but base class has no such %s", what, name, what)
	}
	if k.base != nil && k.base.field(m.Name) != nil {
		return c.errAt(m.NamePos, "method %q conflicts with a field of base class %q", m.Name, k.base.name)
	}
	mi.slot = len(k.vtable)
	k.vtable = append(k.vtable, mi)
	return nil
}

// accessRank orders visibilities; an override may only raise it.
func accessRank(a string) int {
	switch a {
	case "private":
		return 0
	case "protected":
		return 1
	}
	return 2
}

// overrideMismatch says why sub cannot replace base: the same arity,
// contravariant parameters and a covariant result (method overrides only;
// plain function types stay exact).
func overrideMismatch(base, sub Type) string {
	bp, sp := base.Params(), sub.Params()
	if len(bp) != len(sp) {
		return fmt.Sprintf("it takes %d parameter(s), not %d", len(sp), len(bp))
	}
	for i := range bp {
		if !assignable(bp[i], sp[i]) {
			return fmt.Sprintf("parameter %d is %s, which does not accept %s", i+1, sp[i], bp[i])
		}
	}
	if !assignable(sub.Result(), base.Result()) {
		return fmt.Sprintf("result %s is not assignable to %s", sub.Result(), base.Result())
	}
	return ""
}

// addStatic declares a static field as a global named "C.x".
func (c *checker) addStatic(k *classInfo, m *ClassMember, claim func(string, Pos, bool) error) error {
	if err := claim(m.Name, m.NamePos, true); err != nil {
		return err
	}
	if m.Value == nil && !m.Optional && k.decl.Linked == "" {
		return c.errAt(m.NamePos, "static field %q needs an initializer", m.Name)
	}
	t, err := c.memberType(m)
	if err != nil {
		return err
	}
	saved := c.scope
	c.scope = c.globals
	sym := c.declare(m, k.name+"."+m.Name, t, m.Readonly)
	c.scope = saved
	if k.decl.Linked != "" { // a compiled library's: its code initializes it
		sym.linked, sym.linkedAt = k.decl.Linked, m.NamePos
	}
	k.statics = append(k.statics, &staticField{member: m, sym: sym, access: m.Access})
	return nil
}

// buildCtor completes the constructor: it synthesizes one when none is
// written, prepends the receiver, and stores parameter properties and field
// initializers into `this` right after `super(...)` (or first, in a root
// class), in field order.
func (c *checker) buildCtor(k *classInfo) error {
	d := k.decl
	ctor := d.Ctor
	if ctor == nil {
		ctor = &FuncDecl{Pos: d.NamePos, NamePos: d.NamePos, Result: &TypeNode{Name: "void"}, Body: &Block{Pos: d.NamePos},
			Method: true}
		if k.base != nil {
			// As in TypeScript, an implicit constructor passes its
			// arguments to the base constructor.
			call := &Call{Pos: d.NamePos, Callee: &SuperExpr{Pos: d.NamePos}}
			params := k.base.ctorSig.Params[1:]
			if lastIsRest(k.base.ctor.Params[1:]) && params[len(params)-1].IsTuple() {
				// A tuple rest is passed element by element: the
				// implicit constructor takes them one by one too.
				last := params[len(params)-1]
				params = append(append([]Type{}, params[:len(params)-1]...), last.TupleElems()...)
			}
			for i, t := range params {
				name := fmt.Sprintf("<arg%d>", i)
				if rest := lastIsRest(k.base.ctor.Params[1:]) && i == len(params)-1 && t.IsArray(); rest {
					ctor.Params = append(ctor.Params, Param{Pos: d.NamePos, Name: name, Type: &TypeNode{Known: t}, Rest: true})
					call.Args = append(call.Args, &Spread{Pos: d.NamePos, Operand: &Ident{Pos: d.NamePos, Name: name}})
					continue
				}
				optional := i >= len(params)-k.base.ctorOptional
				if optional {
					t = t.NonNull()
				}
				var def Expr
				if 1+i < len(k.base.ctor.Params) {
					def = k.base.ctor.Params[1+i].Default
				}
				ctor.Params = append(ctor.Params, Param{Pos: d.NamePos, Name: name, Type: &TypeNode{Known: t},
					Optional: optional, Default: def})
				call.Args = append(call.Args, &Ident{Pos: d.NamePos, Name: name})
			}
			ctor.Body.Stmts = []Stmt{&ExprStmt{Pos: d.NamePos, Expr: call}}
		}
		d.Ctor = ctor
	}
	ctor.Name = k.name + ".constructor"
	if err := c.checkParamNames(ctor); err != nil {
		return err
	}
	sig, err := c.signature(ctor)
	if err != nil {
		return err
	}
	for _, p := range ctor.Params {
		if p.Optional {
			k.ctorOptional++
		}
	}
	ctor.Params = append([]Param{{Pos: ctor.Pos, Name: "this"}}, ctor.Params...)
	k.ctorSig = Signature{Name: ctor.Name, Params: append([]Type{k.typ}, sig.Params...), Result: TypeVoid, Rest: sig.Rest}
	k.ctor = ctor
	c.register(ctor, k.ctorSig)

	var inits []Stmt
	for _, p := range ctor.Params[1:] {
		if p.Property {
			inits = append(inits, initField(p.Pos, p.Name, &Ident{Pos: p.Pos, Name: p.Name}, false))
		}
	}
	for _, m := range d.Members {
		if m.Fn == nil && !m.Static && m.Value != nil {
			inits = append(inits, initField(m.NamePos, m.Name, m.Value, true))
		}
	}
	stmts := ctor.Body.Stmts
	if ctor.Extern {
		// A constructor of a .d.tsv: its body, super call included, is the library's bytecode.
	} else if k.base != nil {
		if len(stmts) == 0 || !isSuperCall(stmts[0]) {
			return c.errAt(ctor.NamePos, "the constructor of %q must call super(...) as its first statement", k.name)
		}
		ctor.Body.Stmts = append(append([]Stmt{stmts[0]}, inits...), stmts[1:]...)
	} else {
		ctor.Body.Stmts = append(inits, stmts...)
	}
	return nil
}

func initField(at Pos, name string, value Expr, isolated bool) *InitField {
	target := &Member{Pos: at, Object: &ThisExpr{Pos: at}, Name: name, NamePos: at}
	return &InitField{Pos: at, Assign: &Assign{Pos: at, Target: target, Value: value}, Isolated: isolated}
}

func isSuperCall(s Stmt) bool {
	es, ok := s.(*ExprStmt)
	if !ok {
		return false
	}
	call, ok := es.Expr.(*Call)
	if !ok {
		return false
	}
	_, ok = call.Callee.(*SuperExpr)
	return ok
}

// checkImplements checks every `implements` clause, once all classes are
// built.
func (c *checker) checkImplements(k *classInfo) error {
	for _, i := range k.decl.Implements {
		t, ok := c.named[i.Name]
		if _, generic := c.gifaces[i.Name]; generic || len(i.Args) > 0 {
			var err error
			if t, err = c.resolve(i); err != nil {
				return err
			}
			ok = t.IsObject() && t.obj().name != ""
		}
		if !ok || !t.IsObject() {
			return c.errAt(i.Pos, "a class can only implement an interface; %q is not one", i.Name)
		}
		if why := structuralMismatch(k.typ, t, map[typePair]bool{}); why != "" {
			return c.errAt(i.Pos, "class %q does not implement %q: %s", k.name, i.Name, why)
		}
		k.impls = append(k.impls, t)
	}
	return nil
}

// --- bodies ---

// checkClassBodies checks constructors and methods with the class as the
// access context.
func (c *checker) checkClassBodies(k *classInfo) error {
	c.class = k
	defer func() { c.class, c.ctorOf, c.inStatic = nil, nil, false }()
	c.ctorOf = k
	if err := c.definiteAssignment(k); err != nil {
		return err
	}
	if err := c.checkFunc(k.ctor); err != nil {
		return err
	}
	c.ctorOf = nil
	for _, m := range k.decl.Members {
		if m.Fn == nil || m.Fn.Body == nil || len(m.Fn.TypeParams) > 0 {
			continue
		}
		c.inStatic = m.Static
		if err := c.checkFunc(m.Fn); err != nil {
			return err
		}
	}
	return nil
}

// classStmt checks a class's static field initializers where the class
// stands in the module.
func (c *checker) classStmt(s *ClassStmt) error {
	k := c.classes[s.Decl.Name]
	if err := c.decorate(s, k); err != nil {
		return err
	}
	if err := c.diClassStmt(s, k); err != nil {
		return err
	}
	c.class = k
	defer func() { c.class = nil }()
	for _, st := range k.statics {
		if st.member.Value == nil {
			continue
		}
		got, err := c.expect(st.member.Value, st.sym.Type)
		if err != nil {
			return err
		}
		if !c.assignableTo(got, st.sym.Type) {
			return c.errAt(st.member.Value.Position(), "cannot assign a value of type %s to %q of type %s",
				got, st.sym.Name, st.sym.Type)
		}
	}
	return nil
}

// initFieldStmt checks a field initializer or parameter property store. A
// field initializer sees `this` and the module, not the constructor's
// parameters, as in TypeScript.
func (c *checker) initFieldStmt(s *InitField) error {
	if !s.Isolated {
		_, err := c.assign(s.Assign)
		return err
	}
	this, _ := c.scope.lookup("this")
	saved := c.scope
	c.scope = newScope(c.globals)
	c.scope.fn = c.fn
	c.scope.names["this"] = this
	defer func() { c.scope = saved }()
	_, err := c.assign(s.Assign)
	return err
}

// thisExpr resolves `this`, the receiver parameter of the enclosing method.
func (c *checker) thisExpr(x *ThisExpr) (Type, error) {
	sym, ok := c.scope.lookup("this")
	if !ok {
		if c.inStatic {
			return TypeInvalid, c.errAt(x.Pos, "'this' is not available in a static method")
		}
		return TypeInvalid, c.errAt(x.Pos, "'this' is only available inside a class")
	}
	c.info.Refs[x] = c.refTo(sym)
	return sym.Type, nil
}

// newExpr checks `new C(args)`.
func (c *checker) newExpr(x *NewExpr) (Type, error) {
	if x.Class == "Promise" {
		return c.newPromise(x)
	}
	var types []Type
	k, ok := c.classes[x.Class]
	if d, generic := c.gclasses[x.Class]; generic {
		var err error
		if k, types, err = c.newGeneric(x, d); err != nil {
			return TypeInvalid, err
		}
	} else if !ok {
		return TypeInvalid, c.errAt(x.ClassPos, "%q is not a class", x.Class)
	} else if len(x.TypeArgs) > 0 {
		return TypeInvalid, c.errAt(x.ClassPos, "class %q is not generic", x.Class)
	}
	if k.decl.Abstract {
		return TypeInvalid, c.errAt(x.Pos, "cannot create an instance of the abstract class %q", k.name)
	}
	if err := c.checkCtorAccess(x.Pos, k); err != nil {
		return TypeInvalid, err
	}
	params := k.ctorSig.Params[1:]
	args, err := c.ctorArgs(x.Pos, k, x.Args, x.Names, x.NamePos)
	if err != nil {
		return TypeInvalid, err
	}
	x.Args, x.Names, x.NamePos = args, nil, nil
	if err := c.checkArgs(x.Args, params, types, k.name); err != nil {
		return TypeInvalid, err
	}
	c.info.Access[x] = &Access{Kind: AccDirect, Type: k.typ, Func: c.info.FuncOf[k.ctor]}
	c.invalidateCalls()
	return k.typ, nil
}

// superCall checks `super(args)`.
func (c *checker) superCall(call *Call, sx *SuperExpr) (Type, error) {
	k := c.ctorOf
	if k == nil || k.base == nil || c.fn.decl != k.ctor {
		return TypeInvalid, c.errAt(sx.Pos, "'super(...)' is only allowed as the first statement of a derived class constructor")
	}
	if _, err := c.superExpr(sx); err != nil {
		return TypeInvalid, err
	}
	base := k.base
	if base.ctor != nil && base.ctor.Access == "private" {
		return TypeInvalid, c.errAt(call.Pos, "constructor of class '%s' is private and only accessible within the class declaration", base.name)
	}
	params := base.ctorSig.Params[1:]
	args, err := c.ctorArgs(call.Pos, base, call.Args, call.Names, call.NamePos)
	if err != nil {
		return TypeInvalid, err
	}
	call.Args, call.Names, call.NamePos = args, nil, nil
	for i, arg := range call.Args {
		if err := c.argument(arg, params[i], i, base.name); err != nil {
			return TypeInvalid, err
		}
	}
	c.info.Access[call] = &Access{Kind: AccDirect, Type: base.typ, Func: c.info.FuncOf[base.ctor]}
	c.invalidateCalls()
	return TypeVoid, nil
}

// ctorArgs checks the argument count of a constructor call and fills each
// omitted optional argument with null, so codegen always passes them all.
func (c *checker) ctorArgs(at Pos, k *classInfo, args []Expr, names []string, namePos []Pos) ([]Expr, error) {
	params := k.ctor.Params[1:]
	if lastIsRest(params) {
		return c.packRestArgs(at, args, names, namePos, len(params), "the constructor of "+strQuote(k.name))
	}
	args, err := c.reorderArgs(at, args, names, namePos, params, "the constructor of "+strQuote(k.name))
	if err != nil {
		return nil, err
	}
	n := len(k.ctorSig.Params) - 1
	if min := n - k.ctorOptional; len(args) < min || len(args) > n {
		want := fmt.Sprint(n)
		if k.ctorOptional > 0 {
			want = fmt.Sprintf("%d to %d", min, n)
		}
		return nil, c.errAt(at, "the constructor of %q expects %s argument(s), found %d", k.name, want, len(args))
	}
	for i := len(args); i < n; i++ {
		args = append(args, defaultOf(params[i], at))
	}
	return args, nil
}

// superExpr resolves `super` to the receiver, typed as the base class.
func (c *checker) superExpr(x *SuperExpr) (Type, error) {
	sym, ok := c.scope.lookup("this")
	if !ok || c.class == nil || c.class.base == nil {
		return TypeInvalid, c.errAt(x.Pos, "'super' is only available in a class that extends another")
	}
	c.info.Refs[x] = c.refTo(sym)
	return c.class.base.typ, nil
}

// classOf resolves an identifier naming a class, unless a variable shadows
// it.
func (c *checker) classOf(e Expr) (*classInfo, bool) {
	name, ok := c.nameOf(e)
	if !ok {
		return nil, false
	}
	if id, plain := e.(*Ident); plain {
		if _, isVar := c.scope.lookup(id.Name); isVar {
			return nil, false
		}
	}
	k, ok := c.classes[name]
	return k, ok
}

// checkCtorAccess enforces `private constructor` (only inside the class) and
// `protected constructor` (inside it and its subclasses) on `new`.
func (c *checker) checkCtorAccess(at Pos, k *classInfo) error {
	if k.ctor == nil {
		return nil
	}
	switch k.ctor.Access {
	case "private":
		if c.class != k && !c.sameGeneric(c.class, k) {
			return c.errAt(at, "constructor of class '%s' is private and only accessible within the class declaration", k.name)
		}
	case "protected":
		if c.class == nil || !c.class.extends(k) {
			return c.errAt(at, "constructor of class '%s' is protected and only accessible within the class declaration and its subclasses", k.name)
		}
	}
	return nil
}

// checkAccess enforces private and protected, which exist only here.
func (c *checker) checkAccess(at Pos, name, access string, owner *classInfo, recv Type) error {
	switch access {
	case "private":
		if c.class != owner && !c.sameGeneric(c.class, owner) {
			return c.errAt(at, "property '%s' is private and only accessible within class '%s'", name, owner.name)
		}
	case "protected":
		if c.class == nil || !c.class.extends(owner) {
			return c.errAt(at, "property '%s' is protected and only accessible within class '%s' and its subclasses",
				name, owner.name)
		}
		if recv != TypeInvalid && (!recv.IsClass() || !recv.obj().class.extends(c.class)) {
			return c.errAt(at, "property '%s' is protected and only accessible through an instance of class '%s'",
				name, c.class.name)
		}
	}
	return nil
}

// staticMember resolves `C.x` and `C.m` as a value.
func (c *checker) staticMember(m *Member, k *classInfo) (Type, error) {
	if t, ok, err := c.staticAccessor(m, k); ok {
		return t, err
	}
	if st := k.static(m.Name); st != nil {
		if err := c.checkAccess(m.NamePos, m.Name, st.access, k, TypeInvalid); err != nil {
			return TypeInvalid, err
		}
		c.info.Refs[m] = c.refTo(st.sym)
		return st.sym.Type, nil
	}
	if fn, ok := k.smethods[m.Name]; ok {
		idx := c.info.FuncOf[fn]
		sig := c.info.Sigs[idx]
		c.info.FuncValues[m] = idx
		return sig.Func(), nil
	}
	return TypeInvalid, c.noProperty(m, "class '"+k.name+"'")
}

// viewSlot finds a member of a structural type: its index among the
// properties, or among the methods.
func viewSlot(t Type, name string) (member, int, bool) {
	props, methods := 0, 0
	for _, m := range t.obj().members {
		if m.Name == name {
			if m.Method {
				return m, methods, true
			}
			return m, props, true
		}
		if m.Method {
			methods++
		} else {
			props++
		}
	}
	return member{}, 0, false
}

// objectMember checks a property read on an object, or a method used as a
// value, which becomes a closure bound to the receiver.
func (c *checker) objectMember(m *Member, t Type) (Type, error) {
	switch {
	case t.IsUnion():
		return c.unionMember(m, t)
	case t.IsClass():
		k := t.obj().class
		if f := k.field(m.Name); f != nil {
			if _, isSuper := m.Object.(*SuperExpr); isSuper {
				return TypeInvalid, c.errAt(m.NamePos, "only methods of the base class are accessible through 'super'; use 'this.%s'", m.Name)
			}
			if err := c.checkAccess(m.NamePos, m.Name, f.access, f.owner, t); err != nil {
				return TypeInvalid, err
			}
			c.info.Access[m] = &Access{Kind: AccField, Type: t, Slot: f.slot}
			return f.typ, nil
		}
		if get, set := k.accessors(m.Name); get != nil || set != nil {
			return c.accessorMember(m, t, k, get, set)
		}
		if mi := k.method(m.Name); mi != nil {
			if err := c.checkAccess(m.NamePos, m.Name, mi.access, mi.owner, t); err != nil {
				return TypeInvalid, err
			}
			if _, isSuper := m.Object.(*SuperExpr); isSuper {
				return TypeInvalid, c.errAt(m.NamePos, "'super.%s' must be called", m.Name)
			}
			return c.bindMethod(m, t, mi.typ)
		}
		return TypeInvalid, c.noProperty(m, "class '"+k.name+"'")
	}
	mem, slot, ok := viewSlot(t, m.Name)
	if !ok {
		return TypeInvalid, c.noProperty(m, "type "+t.String())
	}
	if mem.Method {
		return c.bindMethod(m, t, mem.Type)
	}
	c.info.Access[m] = &Access{Kind: AccProp, Type: t, Slot: slot}
	return mem.Type, nil
}

// methodAccess says how a call of the vtable method mi on a receiver of
// class type t compiles: direct when no subclass can replace it.
func (c *checker) methodAccess(k *classInfo, t Type, mi *methodInfo, isSuper bool) *Access {
	return c.dispatch(k, t, mi.slot, mi.final, isSuper)
}

// dispatch is the Access of a call of vtable slot on class k. `super.m()`
// and a final method are direct now; any other call is INVOKE_VIRTUAL until
// devirtualize, after the whole program is checked, proves no subclass
// replaces the method: a subclass declared later, in a module checked later
// or as a later generic instance can still override it.
func (c *checker) dispatch(k *classInfo, t Type, slot int, final, isSuper bool) *Access {
	fn := k.vtable[slot].fn
	if fn == nil && !isSuper {
		return &Access{Kind: AccVirtual, Type: t, Slot: slot}
	}
	acc := &Access{Kind: AccDirect, Type: t, Slot: slot, Func: c.info.FuncOf[fn]}
	if !isSuper && !final && !k.decl.Final {
		acc.Kind = AccVirtual
		c.devirt = append(c.devirt, devirtSite{acc, k, fn})
	}
	return acc
}

// devirtSite is a virtual call devirtualize may turn into a direct one.
type devirtSite struct {
	acc *Access
	k   *classInfo
	fn  *FuncDecl
}

// devirtualize makes direct every pending call whose method no subclass in
// the complete program overrides. A library's hierarchy is open (the
// consumer may subclass any non-final class), so it keeps them virtual; so
// does a consumer for a class a linked library implements, whose private
// subclasses its declarations do not show.
func (c *checker) devirtualize(open bool) {
	for _, d := range c.devirt {
		if !open && d.k.decl.Linked == "" && !d.k.overridden(d.acc.Slot) {
			d.acc.Kind, d.acc.Func = AccDirect, c.info.FuncOf[d.fn]
		}
	}
}

// accessorMember checks `o.x` where x is a getter or a setter. A plain
// assignment (c.writing) needs only the setter; every other use reads.
func (c *checker) accessorMember(m *Member, t Type, k *classInfo, get, set *methodInfo) (Type, error) {
	_, isSuper := m.Object.(*SuperExpr)
	writing := c.writing == m
	if get == nil && !writing {
		return TypeInvalid, c.errAt(m.NamePos, "cannot read '%s': it has a setter but no getter", m.Name)
	}
	var typ Type
	if get != nil {
		typ = get.typ.Result()
	} else {
		typ = set.typ.Params()[0]
	}
	recv := t
	if isSuper {
		recv = TypeInvalid
	}
	acc := &Access{Kind: AccAccessor, Type: t}
	for _, half := range []*methodInfo{get, set} {
		if half == nil || (writing && half == get) {
			continue
		}
		if err := c.checkAccess(m.NamePos, m.Name, half.access, half.owner, recv); err != nil {
			return TypeInvalid, err
		}
		if _, onThis := m.Object.(*ThisExpr); onThis && c.inCtorOf(k) && half.access != "private" && !half.final && !k.decl.Final {
			return TypeInvalid, c.errAt(m.NamePos,
				"%ster '%s' can be overridden and is used through 'this' in a constructor; make it 'final' or 'private', or the class 'final'",
				half.accessor, m.Name)
		}
		if isSuper && half.fn == nil {
			return TypeInvalid, c.errAt(m.NamePos, "abstract %ster '%s' cannot be used through 'super'", half.accessor, m.Name)
		}
		if half == get {
			acc.Get = c.methodAccess(k, t, half, isSuper)
		} else {
			acc.Set = c.methodAccess(k, t, half, isSuper)
		}
	}
	c.info.Access[m] = acc
	c.invalidateCalls()
	return typ, nil
}

// staticAccessor resolves `C.x` where x is a static getter or setter.
func (c *checker) staticAccessor(m *Member, k *classInfo) (Type, bool, error) {
	g, s := k.saccs["get$"+m.Name], k.saccs["set$"+m.Name]
	if g == nil && s == nil {
		return TypeInvalid, false, nil
	}
	writing := c.writing == m
	if g == nil && !writing {
		return TypeInvalid, true, c.errAt(m.NamePos, "cannot read '%s': it has a setter but no getter", m.Name)
	}
	acc := &Access{Kind: AccAccessor, Type: k.typ, Static: true}
	var typ Type
	for _, half := range []*ClassMember{g, s} {
		if half == nil {
			continue
		}
		sig := c.info.Sigs[c.info.FuncOf[half.Fn]]
		if half == g {
			typ = sig.Result
		} else if typ == TypeInvalid || typ == 0 {
			typ = sig.Params[0]
		}
		if half == g && writing {
			continue
		}
		if err := c.checkAccess(m.NamePos, m.Name, half.Access, k, TypeInvalid); err != nil {
			return TypeInvalid, true, err
		}
		call := &Access{Kind: AccDirect, Type: k.typ, Func: c.info.FuncOf[half.Fn]}
		if half == g {
			acc.Get = call
		} else {
			acc.Set = call
		}
	}
	c.info.Access[m] = acc
	c.invalidateCalls()
	return typ, true, nil
}

// bindMethod turns `obj.m` used as a value into `(args) => recv.m(args)`,
// where recv is a hidden local holding obj, evaluated once. The closure
// machinery of stage 9a captures it: there is no dynamic `this`.
func (c *checker) bindMethod(m *Member, recvType, fnType Type) (Type, error) {
	pop := c.pushScope()
	defer pop()
	recv := c.declare(&Ident{Pos: m.Pos, Name: "<recv>"}, "<recv>", recvType, true)
	call := &Call{Pos: m.Pos, Callee: &Member{Pos: m.Pos, Object: &Ident{Pos: m.Pos, Name: "<recv>"}, Name: m.Name,
		NamePos: m.NamePos}}
	fn := &FuncDecl{Pos: m.Pos, Name: "bound " + m.Name, NamePos: m.NamePos, Arrow: true, ExprBody: call,
		Result: &TypeNode{Known: fnType.Result()}}
	for i, p := range fnType.Params() {
		name := fmt.Sprintf("<arg%d>", i)
		fn.Params = append(fn.Params, Param{Pos: m.Pos, Name: name, Type: &TypeNode{Known: p}})
		call.Args = append(call.Args, &Ident{Pos: m.Pos, Name: name})
	}
	lit := &FuncLit{Pos: m.Pos, Fn: fn}
	if _, err := c.expect(lit, TypeInvalid); err != nil {
		return TypeInvalid, err
	}
	c.info.Bound[m] = &Bound{Lit: lit, Recv: recv}
	return funcOf(fnType.Params(), fnType.Result(), fnType.IsRestFunc()), nil
}

// objectMethodCall checks `obj.m(args)` on an object whose type t is
// already checked. A property holding a function is called as a value.
func (c *checker) objectMethodCall(call *Call, m *Member, t Type) (Type, error) {
	var fnType Type
	var acc *Access
	switch {
	case t.IsUnion():
		return TypeInvalid, c.errAt(m.NamePos,
			"cannot call '%s' on the union %s; narrow it with 'instanceof' or a discriminant first", m.Name, t)
	case t.IsClass():
		k := t.obj().class
		mi := k.method(m.Name)
		if owner, gm := k.genericMethod(m.Name, false); gm != nil {
			return c.genericMethodCall(call, m, t, owner, gm)
		}
		if mi == nil {
			return c.propertyCall(call, m, t)
		}
		_, isSuper := m.Object.(*SuperExpr)
		recv := t
		if isSuper {
			recv = TypeInvalid
		}
		if err := c.checkAccess(m.NamePos, m.Name, mi.access, mi.owner, recv); err != nil {
			return TypeInvalid, err
		}
		fnType = mi.typ
		if _, onThis := m.Object.(*ThisExpr); onThis && c.inCtorOf(k) &&
			mi.access != "private" && !mi.final && !k.decl.Final {
			return TypeInvalid, c.errAt(m.NamePos,
				"method '%s' can be overridden and is called through 'this' in a constructor; make it 'final' or 'private', or the class 'final'", m.Name)
		}
		if isSuper && mi.fn == nil {
			return TypeInvalid, c.errAt(m.NamePos, "abstract method '%s' cannot be called through 'super'", m.Name)
		}
		acc = c.dispatch(k, t, mi.slot, mi.final, isSuper)
	default:
		mem, slot, ok := viewSlot(t, m.Name)
		if !ok || !mem.Method {
			if !ok {
				return TypeInvalid, c.noProperty(m, "type "+t.String())
			}
			return c.propertyCall(call, m, t)
		}
		fnType = mem.Type
		acc = &Access{Kind: AccInterface, Type: t, Slot: slot}
	}
	if alt := c.textSibling(call, t, m.Name); alt != nil {
		fnType, acc = alt.typ, c.dispatch(c.classOf2(t), t, alt.slot, false, false)
	}
	params := fnType.Params()
	if mi := c.methodOf(t, m.Name); mi != nil {
		if err := c.packRest(call, mi.params, fmt.Sprintf("%q", m.Name)); err != nil {
			return TypeInvalid, err
		}
		if err := c.reorder(call, mi.params, m.Name); err != nil {
			return TypeInvalid, err
		}
		padOptional(call, mi.params)
		if t, done, err := c.fillThis(call, m, mi.params); done {
			return t, err
		}
	} else if fnType.IsRestFunc() {
		if err := c.packRestN(call, len(params), fmt.Sprintf("%q", m.Name)); err != nil {
			return TypeInvalid, err
		}
	}
	if len(call.Args) != len(params) {
		return TypeInvalid, c.errAt(call.Pos, "%q expects %d argument(s), found %d", m.Name, len(params), len(call.Args))
	}
	for i, arg := range call.Args {
		if err := c.argument(arg, params[i], i, m.Name); err != nil {
			return TypeInvalid, err
		}
	}
	c.info.Access[call] = acc
	c.invalidateCalls()
	return fnType.Result(), nil
}

// inCtorOf reports whether the code being checked is k's constructor or an
// arrow nested in it, where 'this' is still the half-built object.
func (c *checker) inCtorOf(k *classInfo) bool {
	if c.ctorOf != k {
		return false
	}
	for f := c.fn; f != nil; f = f.parent {
		if f.decl == k.ctor {
			return true
		}
	}
	return false
}

// propertyCall checks a call of a property that holds a function, on a
// receiver of type t that is already checked.
func (c *checker) propertyCall(call *Call, m *Member, t Type) (Type, error) {
	ft, err := c.objectMember(m, t)
	if err != nil {
		return TypeInvalid, err
	}
	c.info.Types[m] = ft
	return c.callValue(call, ft)
}

// staticCall checks `C.m(args)`.
func (c *checker) staticCall(call *Call, m *Member, k *classInfo) (Type, error) {
	if owner, gm := k.genericMethod(m.Name, true); gm != nil {
		return c.genericMethodCall(call, m, k.typ, owner, gm)
	}
	fn, ok := k.smethods[m.Name]
	if !ok {
		if k.static(m.Name) != nil {
			return c.valueCall(call)
		}
		return TypeInvalid, c.noProperty(m, "class '"+k.name+"'")
	}
	idx := c.info.FuncOf[fn]
	sig := c.info.Sigs[idx]
	if err := c.packRest(call, fn.Params, fmt.Sprintf("%q", fn.Name)); err != nil {
		return TypeInvalid, err
	}
	if err := c.reorder(call, fn.Params, fn.Name); err != nil {
		return TypeInvalid, err
	}
	padOptional(call, fn.Params)
	if len(call.Args) != len(sig.Params) {
		return TypeInvalid, c.errAt(call.Pos, "%q expects %d argument(s), found %d", fn.Name, len(sig.Params), len(call.Args))
	}
	for i, arg := range call.Args {
		if err := c.argument(arg, sig.Params[i], i, fn.Name); err != nil {
			return TypeInvalid, err
		}
	}
	c.lower(call, &Lowering{Operands: call.Args, IsCall: true, Func: idx})
	c.invalidateCalls()
	return sig.Result, nil
}

// writableMember checks that a property may be assigned, once m is checked.
func (c *checker) writableMember(m *Member) error {
	if m.Optional {
		return c.errAt(m.Pos, "cannot assign through '?.'")
	}
	if acc, ok := c.info.Access[m]; ok && acc.Kind == AccAccessor {
		if acc.Set == nil {
			return c.errAt(m.NamePos, "cannot assign to '%s': it has a getter but no setter", m.Name)
		}
		return nil
	}
	if ref, ok := c.info.Refs[m]; ok {
		if ref.sym.IsConst {
			return c.errAt(m.NamePos, "cannot assign to '%s' because it is a read-only property", m.Name)
		}
		return nil
	}
	_, isStaticMethod := c.info.FuncValues[m]
	if _, isBound := c.info.Bound[m]; isBound || isStaticMethod {
		return c.errAt(m.NamePos, "cannot assign to method '%s'", m.Name)
	}
	t := c.info.Types[m.Object].NonNull()
	readonly := false
	if t.IsClass() {
		f := t.obj().class.field(m.Name)
		_, onThis := m.Object.(*ThisExpr)
		readonly = f.readonly && !(onThis && c.ctorOf == f.owner && c.fn.decl == f.owner.ctor) && !(onThis && c.env.mod.Std)
	} else if !t.IsObject() {
		readonly = true // 'length' of an array or a string
	} else {
		mem, _, found := viewSlot(t, m.Name)
		readonly = mem.Readonly || !found
	}
	if readonly {
		return c.errAt(m.NamePos, "cannot assign to '%s' because it is a read-only property", m.Name)
	}
	return nil
}

// assignMember checks `o.x = v` and `o.x op= v`. Nothing is narrowed: the
// object may be written through another reference.
func (c *checker) assignMember(a *Assign, m *Member) (Type, error) {
	var got Type
	var err error
	if a.Combined != nil {
		got, err = c.expr(a.Combined)
	} else {
		c.writing = m
		_, err = c.expr(m)
		c.writing = nil
	}
	if err != nil {
		return TypeInvalid, err
	}
	if err := c.writableMember(m); err != nil {
		return TypeInvalid, err
	}
	want := c.info.Types[m]
	if a.Combined == nil {
		if got, err = c.expect(a.Value, want); err != nil {
			return TypeInvalid, err
		}
	}
	if !c.assignableTo(got, want) {
		return TypeInvalid, c.errAt(a.Value.Position(), "cannot assign a value of type %s to property '%s' of type %s",
			got, m.Name, want)
	}
	return got, nil
}

// --- object literals ---

// objectLit checks an object literal. With an expected structural type the
// literal must have exactly its members (a missing optional one is null);
// without one it infers an anonymous type from its entries.
func (c *checker) objectLit(x *ObjectLit, want Type) (Type, error) {
	seen := map[string]bool{}
	hasSpread := false
	for _, p := range x.Props {
		if p.Spread {
			hasSpread = true
			continue
		}
		if seen[p.Name] {
			return TypeInvalid, c.errAt(p.NamePos, "duplicate property %q in the object literal", p.Name)
		}
		seen[p.Name] = true
	}
	want = want.NonNull()
	if want.IsUnion() && !hasSpread {
		if m, ok := c.pickMember(x, want); ok {
			want = m
		}
	}
	if want.classy() {
		return TypeInvalid, c.errAt(x.Pos, "an object literal cannot have the class type %s; classes are nominal, use 'new'", want)
	}
	if hasSpread {
		return c.objSpreadLit(x, want)
	}
	if !want.IsObject() {
		var ms []member
		for _, p := range x.Props {
			t, err := c.expr(p.Value)
			if err != nil {
				return TypeInvalid, err
			}
			switch t {
			case TypeVoid:
				return TypeInvalid, c.errAt(p.Value.Position(), "property %q cannot be void", p.Name)
			case TypeNull:
				return TypeInvalid, c.errAt(p.Value.Position(),
					"cannot infer the type of property %q from null alone; annotate the object", p.Name)
			}
			ms = append(ms, member{Name: p.Name, Type: t})
		}
		t := ObjectOf(ms)
		c.info.Shapes[x] = t
		return t, nil
	}
	for _, p := range x.Props {
		mem, ok := want.obj().member(p.Name)
		if !ok {
			return TypeInvalid, c.errAt(p.NamePos,
				"object literal may only specify known properties: '%s' does not exist in type %s", p.Name, want)
		}
		got, err := c.expect(p.Value, mem.Type)
		if err != nil {
			return TypeInvalid, err
		}
		if !c.assignableTo(got, mem.Type) {
			return TypeInvalid, c.errAt(p.Value.Position(), "property '%s' expects %s, found %s", p.Name, mem.Type, got)
		}
	}
	for _, mem := range want.obj().members {
		if mem.Method && seen[mem.Name] {
			continue
		}
		if !seen[mem.Name] && !mem.Optional {
			return TypeInvalid, c.errAt(x.Pos, "property '%s' is missing in the object literal; type %s requires it",
				mem.Name, want)
		}
	}
	// The runtime shape stores every member as a field, a method member
	// included: the literal gives it as a property holding a function.
	var fields []member
	for _, mem := range want.obj().members {
		fields = append(fields, member{Name: mem.Name, Type: mem.Type})
	}
	c.info.Shapes[x] = ObjectOf(fields)
	return want, nil
}

// --- instanceof and as ---

// instanceOf checks `x instanceof C`.
func (c *checker) instanceOf(b *Binary) (Type, error) {
	t, err := c.expr(b.Left)
	if err != nil {
		return TypeInvalid, err
	}
	k, ok := c.classOf(b.Right)
	if !ok {
		return TypeInvalid, c.errAt(b.Right.Position(), "the right side of 'instanceof' must be a non-generic class name")
	}
	objectPart := false
	for _, p := range t.parts() {
		objectPart = objectPart || p.isObjectish()
	}
	if !objectPart {
		return TypeInvalid, c.errAt(b.Pos, "the left side of 'instanceof' must be an object, found %s", t)
	}
	if !assignable(k.typ, t.NonNull()) && !assignable(t.NonNull(), k.typ) {
		return TypeInvalid, c.errAt(b.Pos, "a value of type %s is never an instance of %q", t, k.name)
	}
	c.info.InstanceOf[b] = k.typ
	return TypeBool, nil
}

// narrowInstance is what `instanceof C` proves about a value of type t:
// when true, the parts that are C or extend it, or C itself for a part C
// extends; when false, every part but those that are C or extend it.
func narrowInstance(t, class Type, want bool) Type {
	var kept []Type
	for _, p := range t.parts() {
		switch {
		case assignable(p, class) && p != TypeNull:
			if want {
				kept = append(kept, p)
			}
		case !want:
			kept = append(kept, p)
		case p.IsClass() && assignable(class, p):
			kept = append(kept, class)
		}
	}
	return UnionOf(kept)
}

// asExpr checks `e as T`: an upcast is free; a downcast to a class is
// checked at runtime by CAST.
func (c *checker) asExpr(x *AsExpr) (Type, error) {
	if x.Const {
		return c.asConst(x)
	}
	from, err := c.expr(x.Expr)
	if err != nil {
		return TypeInvalid, err
	}
	to, err := c.resolve(x.Type)
	if err != nil {
		return TypeInvalid, err
	}
	switch {
	case assignable(from, to):
		return to, nil
	case from.IsNullable() && !to.IsNullable() && to.NonNull().IsClass():
		return TypeInvalid, c.errAt(x.Pos, "%s is possibly null; check it with '!== null' before 'as %s'",
			describeExpr(x.Expr), to)
	case to.NonNull().IsClass() && assignable(to, from.OrNull()):
		c.info.Casts[x] = to
		return to, nil
	}
	return TypeInvalid, c.errAt(x.Pos, "cannot convert %s to %s with 'as'; 'as' only narrows to a subclass", from, to)
}

// toStringCall builds `e.toString()` for an object e already checked, so a
// template or String() can print it.
func (c *checker) toStringCall(e Expr, t Type) (*Call, error) {
	if t.IsNullable() {
		return nil, c.errAt(e.Position(), "%s is possibly null; check it with '!== null' before converting it to a string",
			describeExpr(e))
	}
	m := &Member{Pos: e.Position(), Object: e, Name: "toString", NamePos: e.Position()}
	call := &Call{Pos: e.Position(), Callee: m}
	if !hasToString(t) {
		return nil, c.errAt(e.Position(),
			"a value of type %s cannot be converted to a string; give it a 'toString(): string' method", t)
	}
	got, err := c.objectMethodCall(call, m, t)
	if err != nil {
		return nil, err
	}
	c.info.Types[m.Object] = t
	c.info.Types[call] = got
	return call, nil
}

func hasToString(t Type) bool {
	var mt Type
	switch {
	case t.IsClass():
		mi := t.obj().class.method("toString")
		if mi == nil {
			return false
		}
		mt = mi.typ
	case t.IsObject():
		mem, _, ok := viewSlot(t, "toString")
		if !ok || !mem.Method {
			return false
		}
		mt = mem.Type
	default:
		return false
	}
	return len(mt.Params()) == 0 && mt.Result() == TypeString
}

// --- definite assignment ---

// definiteAssignment proves that every field without an initializer is
// assigned in the constructor before `this` is used or the constructor
// returns. It reads the body's top-level statements in order: only an
// assignment statement `this.x = v` there counts, and only a plain read of
// an assigned field `this.x` may appear before all are assigned. `this`
// may escape (a method call, a closure, passing it) only once every field
// is assigned, and only when no subclass adds fields, since those are
// assigned after this constructor returns.
func (c *checker) definiteAssignment(k *classInfo) error {
	if k.ctor.Extern {
		return nil // the library's constructor proved it when it was compiled
	}
	assigned := map[string]bool{}
	for _, f := range k.fields {
		if f.owner != k || f.assigned {
			assigned[f.name] = true
		}
	}
	missing := func() *fieldInfo {
		for _, f := range k.fields {
			if !assigned[f.name] {
				return f
			}
		}
		return nil
	}
	da := &daCheck{c: c, k: k, assigned: assigned, missing: missing}
	for i, s := range k.ctor.Body.Stmts {
		if i == 0 && k.base != nil {
			// super(...) itself; `this` is unusable in its arguments.
			if pos, ok := firstThis(s); ok {
				return c.errAt(pos, "'this' cannot be used before 'super(...)' returns")
			}
			continue
		}
		if err := da.stmt(s); err != nil {
			return err
		}
	}
	if f := missing(); f != nil {
		return c.errAt(f.pos, "field '%s' has no initializer and is not definitely assigned in the constructor", f.name)
	}
	return nil
}

type daCheck struct {
	c        *checker
	k        *classInfo
	assigned map[string]bool
	missing  func() *fieldInfo
}

func (d *daCheck) stmt(s Stmt) error {
	if init, ok := s.(*InitField); ok {
		s = &ExprStmt{Pos: init.Pos, Expr: init.Assign}
	}
	if es, ok := s.(*ExprStmt); ok {
		if a, ok := es.Expr.(*Assign); ok && a.Combined == nil {
			if m, ok := a.Target.(*Member); ok {
				if _, onThis := m.Object.(*ThisExpr); onThis && d.k.field(m.Name) != nil {
					if err := d.uses(a.Value); err != nil {
						return err
					}
					d.assigned[m.Name] = true
					return nil
				}
			}
		}
	}
	if f := d.missing(); f != nil {
		if pos, ok := firstReturn(s); ok {
			return d.c.errAt(pos, "the constructor returns before field '%s' is assigned", f.name)
		}
	}
	return d.uses(s)
}

// uses checks every use of `this` in n.
func (d *daCheck) uses(n Node) error {
	switch x := n.(type) {
	case *Member:
		if _, onThis := x.Object.(*ThisExpr); onThis {
			if f := d.k.field(x.Name); f != nil {
				if !d.assigned[x.Name] {
					return d.c.errAt(x.NamePos, "field '%s' is read before it is assigned", x.Name)
				}
				return nil
			}
		}
	case *Assign:
		if m, ok := x.Target.(*Member); ok && x.Combined == nil {
			if _, onThis := m.Object.(*ThisExpr); onThis && d.k.field(m.Name) != nil {
				return d.uses(x.Value)
			}
		}
	case *ThisExpr:
		return d.escape(x.Pos)
	case *FuncLit:
		if pos, ok := firstThis(x); ok {
			return d.escape(pos)
		}
		return nil
	}
	for _, ch := range children(n) {
		if err := d.uses(ch); err != nil {
			return err
		}
	}
	return nil
}

func (d *daCheck) escape(at Pos) error {
	if f := d.missing(); f != nil {
		return d.c.errAt(at, "'this' cannot be used before field '%s' is assigned", f.name)
	}
	if sub := d.k.fieldAdder(); sub != nil {
		return d.c.errAt(at, "'this' cannot escape the constructor of '%s': subclass '%s' adds fields that are assigned after it",
			d.k.name, sub.name)
	}
	return nil
}

// firstThis finds a `this` in n, closures included.
func firstThis(n Node) (Pos, bool) {
	if t, ok := n.(*ThisExpr); ok {
		return t.Pos, true
	}
	for _, ch := range children(n) {
		if p, ok := firstThis(ch); ok {
			return p, true
		}
	}
	return Pos{}, false
}

// firstReturn finds a `return` in s, outside nested functions.
func firstReturn(n Node) (Pos, bool) {
	switch x := n.(type) {
	case *Return:
		return x.Pos, true
	case *FuncLit, *FuncStmt:
		return Pos{}, false
	}
	for _, ch := range children(n) {
		if p, ok := firstReturn(ch); ok {
			return p, true
		}
	}
	return Pos{}, false
}

// padOptional appends a null for each optional parameter a call leaves out,
// so code generation always passes every argument.
func padOptional(call *Call, params []Param) {
	if len(call.Args) >= len(params)-trailingOptionalOf(params) {
		for i := len(call.Args); i < len(params); i++ {
			call.Args = append(call.Args, defaultOf(params[i], call.Pos))
		}
	}
}

// defaultOf is the argument a call gets for an omitted parameter: its
// default literal, or null for an optional one.
func defaultOf(p Param, at Pos) Expr {
	if isThisDefault(p) {
		return &Ident{Pos: at, Name: thisDefault}
	}
	if p.Default != nil {
		return p.Default
	}
	return &NullLit{Pos: at}
}

func trailingOptionalOf(params []Param) int {
	n := 0
	for i := len(params) - 1; i >= 0 && params[i].Optional; i-- {
		n++
	}
	return n
}

// methodOf finds the class method called name of a class type, or nil.
func (c *checker) methodOf(t Type, name string) *methodInfo {
	if !t.IsClass() {
		return nil
	}
	return t.obj().class.method(name)
}

func (c *checker) classOf2(t Type) *classInfo { return t.obj().class }

// textSibling is how `h.digest()` returns a Buffer and `h.digest("hex")` a
// string with one signature per name: a standard-library method `name$text`
// is called instead when the call passes an argument.
func (c *checker) textSibling(call *Call, t Type, name string) *methodInfo {
	if !t.IsClass() || len(call.Args) == 0 {
		return nil
	}
	k := t.obj().class
	if !isStdFile(fileName(k.decl.Pos.File)) {
		return nil
	}
	return k.method(name + "$text")
}

// sameGeneric reports an instance of the generic class that owner stands in
// for (the private static methods of a generic class).
func (c *checker) sameGeneric(k, owner *classInfo) bool {
	if k == nil || k.inst == nil {
		return false
	}
	r, ok := c.instOf[k.typ]
	return ok && c.shosts[owner.decl] == owner && r.generic == owner.decl.Name
}

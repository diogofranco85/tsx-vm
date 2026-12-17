package compiler

import (
	"sort"
	"strings"
)

// Traits, `impl` blocks and extension methods (stage 20).
//
// A trait is an interface whose methods may have bodies. A class that
// implements it (with `implements` or `impl Trait for Class`) gets a copy of
// each default it does not define, parsed again from the trait's tokens, so
// the copy is an ordinary method of the class and every call through the
// class is statically dispatched. A call through the trait type is an
// interface call, as for any interface.

// applyTraits adds the methods of `impl` blocks and the trait defaults to the
// classes of f. It runs before the classes are declared.
func (c *checker) applyTraits(f *File) error {
	traits := map[string]*InterfaceDecl{}
	for name, d := range c.ifaces {
		if d.Trait {
			traits[name] = d
		}
	}
	for _, d := range f.Interfaces {
		if d.Trait {
			traits[d.Name] = d
		}
	}
	classes := map[string]*ClassDecl{}
	for _, d := range f.Classes {
		classes[d.Name] = d
	}
	for _, im := range f.Impls {
		k, ok := classes[im.Class]
		if !ok {
			return c.errAt(im.Pos, "'impl' must be in the module that declares class %q", im.Class)
		}
		if _, isTrait := traits[im.Trait.Name]; !isTrait {
			return c.errAt(im.Trait.Pos, "%q is not a trait", im.Trait.Name)
		}
		k.Implements = append(k.Implements, im.Trait)
		k.Members = append(k.Members, im.Members...)
	}
	for _, k := range f.Classes {
		for _, ref := range k.Implements {
			tr, ok := traits[ref.Name]
			if !ok || len(tr.Defaults) == 0 {
				continue
			}
			if len(k.TypeParams) > 0 {
				// ponytail: a generic class gets no defaults; its members are
				// parsed again per instance. Support when a trait needs it.
				return c.errAt(ref.Pos, "a generic class cannot take the default methods of trait %q yet; define them in the class", ref.Name)
			}
			for _, def := range tr.Defaults {
				if hasMember(k, def.Name) {
					continue
				}
				m, err := parseDefault(def)
				if err != nil {
					return err
				}
				k.Members = append(k.Members, m)
			}
		}
	}
	return nil
}

func hasMember(k *ClassDecl, name string) bool {
	for _, m := range k.Members {
		if m.Name == name && !m.Static {
			return true
		}
	}
	return false
}

// parseDefault parses a trait default's tokens as a method of the class.
func parseDefault(d *TraitDefault) (*ClassMember, error) {
	first := d.Toks[0]
	p := &parser{file: fileName(first.File), toks: d.Toks, std: isStdFile(fileName(first.File))}
	tmp := &ClassDecl{}
	if err := p.classMember(tmp); err != nil {
		return nil, err
	}
	return tmp.Members[0], nil
}

// --- extension methods ---

// extKey is the name of the function that implements method name on a
// receiver of type t, looking through the base classes of a class.
func (c *checker) extFor(t Type, name string) (string, bool) {
	t = widen(t.NonNull())
	recv := t
	for {
		key := "ext$" + t.String() + "$" + name
		if _, ok := c.funcs[key]; ok {
			return key, true
		}
		if !t.IsClass() || t.obj().class.base == nil {
			break
		}
		t = t.obj().class.base.typ
	}
	return c.genericExtFor(recv, name)
}

// iteratedElem is T for a value whose `iterator()` returns an Iterator<T, ...>
// or a Generator<T, ...>.
func (c *checker) iteratedElem(t Type) (Type, bool) {
	return c.protocolElem(t, "iterator", "Iterator", "Generator")
}

// asyncIteratedElem is the same for `asyncIterator()`.
func (c *checker) asyncIteratedElem(t Type) (Type, bool) {
	return c.protocolElem(t, "asyncIterator", "AsyncIterator", "AsyncGenerator")
}

func (c *checker) protocolElem(t Type, method, iface, gen string) (Type, bool) {
	t = t.NonNull()
	if !t.hasMembers() {
		return TypeInvalid, false
	}
	ft := TypeInvalid
	if m, ok := t.obj().member(method); ok {
		ft = m.Type
	} else if t.IsClass() && t.obj().class.method(method) != nil {
		ft = t.obj().class.method(method).typ
	}
	if !ft.IsFunc() {
		return TypeInvalid, false
	}
	rec, ok := c.instOf[ft.Result()]
	if !ok || len(rec.args) == 0 || (rec.generic != iface && rec.generic != gen) {
		return TypeInvalid, false
	}
	return rec.args[0], true
}

// genericExtFor finds an `extension<T> Target` method called name whose
// target matches t, binding the extension's type parameters from it.
func (c *checker) genericExtFor(t Type, name string) (string, bool) {
	var keys []string
	for key := range c.gfuncs {
		if strings.HasPrefix(key, "ext$") && strings.HasSuffix(key, "$"+name) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		d := c.gfuncs[key].decl
		in := &inferer{c: c, params: d.TypeParams, bound: map[string]Type{}}
		node := d.Params[0].Type
		in.unify(node, t)
		if in.unresolved(node) != "" {
			continue
		}
		if want, err := in.resolve(node); err == nil && assignable(t, want) {
			return key, true
		}
	}
	return "", false
}

// hasMethod reports whether type t has a real method or property called
// name, which an extension must never shadow.
func hasMethod(t Type, name string) bool {
	t = t.NonNull()
	switch {
	case t == TypeString:
		_, ok := stringMethods[name]
		return ok || name == "toString" || name == "length"
	case t.IsArray():
		_, a := arrayMethods[name]
		_, cb := callbackMethods[name]
		return a || cb || name == "sort" || name == "length"
	case t.IsClass():
		k := t.obj().class
		_, generic := k.genericMethod(name, false)
		return k.method(name) != nil || k.field(name) != nil || generic != nil
	case t.IsObject():
		_, _, ok := viewSlot(t, name)
		return ok
	}
	return name == "toString" || name == "toFixed"
}

// extensionCall rewrites `recv.m(args)` into `ext$T$m(recv, args)` when T
// has no method m and an extension in scope provides it.
func (c *checker) extensionCall(call *Call, m *Member, t Type) (Type, bool, error) {
	if m.Optional || hasMethod(t, m.Name) {
		return TypeInvalid, false, nil
	}
	name, ok := c.extFor(t, m.Name)
	if !ok {
		return TypeInvalid, false, nil
	}
	call.Callee = &Ident{Pos: m.NamePos, Name: name}
	call.Args = append([]Expr{m.Object}, call.Args...)
	if call.Names != nil {
		call.Names = append([]string{""}, call.Names...)
		call.NamePos = append([]Pos{m.Pos}, call.NamePos...)
	}
	rt, err := c.namedCall(call, call.Callee.(*Ident))
	return rt, true, err
}

// bindExtensions makes the extensions of every module m imports visible in
// m, and refuses two that provide the same method for the same type.
func (c *checker) bindExtensions(m *Module) error {
	from := map[string]*Module{}
	for _, ri := range m.imports {
		names := make([]string, 0)
		for name := range ri.target.exports {
			if strings.HasPrefix(name, "ext$") {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			e := ri.target.exports[name]
			if prev, dup := from[name]; dup && prev != e.mod {
				return c.errAt(Pos{Line: ri.decl.Pos.Line, Col: ri.decl.Pos.Col, File: ri.decl.Pos.File},
					"extension method %q of %s is provided by both %s and %s; import only one of them",
					extMethod(name), extType(name), prev.Name, e.mod.Name)
			}
			from[name] = e.mod
			c.bindEntity(name, e.mod.env, e.name)
		}
	}
	return nil
}

func extType(name string) string {
	parts := strings.SplitN(name, "$", 3)
	return parts[1]
}

func extMethod(name string) string {
	parts := strings.SplitN(name, "$", 3)
	return parts[2]
}

// typeIndexCall checks `typeIndex<T>()`, which only the library may write: the
// type-table index of T (a class or a named interface; the events module
// identifies an event map by it), which the test module's `toThrow<E>()` hands to the
// native that asks whether an error is an E.
func (c *checker) typeIndexCall(call *Call) (Type, error) {
	t, err := c.resolve(call.TypeArgs[0])
	if err != nil {
		return TypeInvalid, err
	}
	if !t.IsClass() && !namedInterface(t) {
		return TypeInvalid, c.errAt(call.TypeArgs[0].Pos, "typeIndex needs a class or an interface, found %s", t)
	}
	c.lower(call, &Lowering{Operands: []Expr{&TypeIdx{Pos: call.Pos, T: t}}})
	return TypeNumber, nil
}

// modeCall rewrites `test.skip(...)` (and `.only`, `.todo`) into a call of the
// function `test$skip` the library exports next to `test`, when `test` is an
// imported function and not a variable.
func (c *checker) modeCall(call *Call) {
	m, ok := call.Callee.(*Member)
	if !ok || m.Optional {
		return
	}
	id, ok := m.Object.(*Ident)
	if !ok {
		return
	}
	if _, isVar := c.scope.lookup(id.Name); isVar {
		return
	}
	name := id.Name + "$" + m.Name
	_, plain := c.funcs[name]
	_, generic := c.gfuncs[name]
	if plain || generic {
		call.Callee = &Ident{Pos: m.NamePos, Name: name}
	}
}

// castCall checks `cast<T>(x)`, which only the library may write: x seen as a
// T, with no runtime work. The "test" module keeps the value of `expect` in
// one slot and reads it back as the types of its matchers.
func (c *checker) castCall(call *Call) (Type, error) {
	t, err := c.resolve(call.TypeArgs[0])
	if err != nil {
		return TypeInvalid, err
	}
	if _, err := c.expr(call.Args[0]); err != nil {
		return TypeInvalid, err
	}
	l := &Lowering{Operands: call.Args}
	if t.IsClass() {
		l.CastTo = t.NonNull()
	}
	c.lower(call, l)
	return t, nil
}

// applyArgs checks `applyArgs(f, args)`, which only the library may write: the
// call `f(args[0], ..., args[n-1])` of a function value with a tuple that holds
// exactly its parameters. Both operands are plain names, so each is evaluated
// once. The arity comes from the types, so tsv:events can call a stored
// listener with the arguments of `emit(name, ...args)` without a runtime check.
func (c *checker) applyArgs(call *Call) (Type, error) {
	f, fok := call.Args[0].(*Ident)
	a, aok := call.Args[1].(*Ident)
	if !fok || !aok {
		return TypeInvalid, c.errAt(call.Pos, "applyArgs takes two variables")
	}
	ft, err := c.expr(f)
	if err != nil {
		return TypeInvalid, err
	}
	at, err := c.expr(a)
	if err != nil {
		return TypeInvalid, err
	}
	if !ft.IsFunc() || ft.IsNullable() || !at.IsTuple() || at.IsNullable() || !assignable(at, TupleOf(ft.Params())) {
		return TypeInvalid, c.errAt(call.Pos, "applyArgs needs a function and the tuple of its parameters, found %s and %s", ft, at)
	}
	args := make([]Expr, len(ft.Params()))
	for i := range args {
		args[i] = &Index{Pos: call.Pos, Object: a, Index: &NumberLit{Pos: call.Pos, Value: float64(i)}}
	}
	inner := &Call{Pos: call.Pos, Callee: f, Args: args}
	t, err := c.callValue(inner, ft)
	if err != nil {
		return TypeInvalid, err
	}
	c.info.Desugar[call] = inner
	return t, nil
}

// collectArgs checks `collectArgs<F>(fn)`, which only the library may write:
// a function of type F (any parameters, returning void) that packs its
// arguments into a tuple and calls fn with it. It is the converse of
// applyArgs, and gives `once(emitter, name)` a listener of the right shape.
func (c *checker) collectArgs(call *Call) (Type, error) {
	ft, err := c.resolve(call.TypeArgs[0])
	if err != nil {
		return TypeInvalid, err
	}
	fn, ok := call.Args[0].(*Ident)
	if !ok || !ft.IsFunc() || ft.IsNullable() || ft.Result() != TypeVoid {
		return TypeInvalid, c.errAt(call.Pos, "collectArgs needs a variable and a function type returning void, found %s", ft)
	}
	var params []Param
	var elems []Expr
	for i, p := range ft.Params() {
		name := "%c" + string(rune('a'+i))
		params = append(params, Param{Pos: call.Pos, Name: name, Type: &TypeNode{Pos: call.Pos, Known: p}})
		elems = append(elems, &Ident{Pos: call.Pos, Name: name})
	}
	decl := &FuncDecl{Pos: call.Pos, Name: "%collect", NamePos: call.Pos, Arrow: true, Params: params,
		Result:   &TypeNode{Pos: call.Pos, Known: TypeVoid},
		ExprBody: &Call{Pos: call.Pos, Callee: fn, Args: []Expr{&ArrayLit{Pos: call.Pos, Elems: elems}}}}
	lit := &FuncLit{Pos: call.Pos, Fn: decl}
	t, err := c.expr(lit)
	if err != nil {
		return TypeInvalid, err
	}
	c.info.Desugar[call] = lit
	return t, nil
}

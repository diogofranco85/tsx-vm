package compiler

// keyof and indexed access types (stage 34a); see spec/types.md section 14.
// `keyof T` is the union of the string-literal names of T's members, and
// `T[K]` the union of the types of the members K names. Both are resolved
// where the type is written: inside a generic they are resolved per instance,
// once the type parameters are substituted, so "deferred" costs nothing.

// completeObj makes sure the members of an interface or class type are filled
// in, since an alias or a signature may name them before they are.
func (c *checker) completeObj(t Type, at Pos) error {
	switch {
	case t.IsObject():
		if name := t.obj().name; name != "" {
			if d, ok := c.ifaces[name]; ok && len(d.TypeParams) == 0 {
				return c.resolveInterface(d, c.ifaceDone)
			}
		}
	case t.IsClass():
		if k := t.obj().class; k.state != classBuilt {
			c.tooEarly = true
			return c.errAt(at, "the members of class %q are not known yet here; use keyof or an indexed access on an interface, or inside a function body", k.name)
		}
	}
	return nil
}

// objectOf gives the object or class type an operator works on.
func (c *checker) objectOf(t Type, op string, at Pos) (Type, error) {
	if t.IsNullable() || !t.hasMembers() {
		return TypeInvalid, c.errAt(at, "%s needs an interface, an object type or a class, found %s", op, t)
	}
	return t, c.completeObj(t, at)
}

// resolveKeyof resolves `keyof T`.
func (c *checker) resolveKeyof(n *TypeNode) (Type, error) {
	t, err := c.resolve(n.Keyof)
	if err != nil {
		return TypeInvalid, err
	}
	if t.IsClass() && !t.IsNullable() && t.obj().class.state != classBuilt {
		// A signature may name a class before its layout exists; the names
		// are all keyof needs, and the declaration has them.
		return c.declaredKeys(t.obj().class, n.Keyof.Pos)
	}
	if t, err = c.objectOf(t, "'keyof'", n.Keyof.Pos); err != nil {
		return TypeInvalid, err
	}
	var keys []Type
	for _, m := range t.obj().members {
		keys = append(keys, literalType(litInfo{base: TypeString, str: m.Name}))
	}
	return UnionOf(keys), nil
}

// resolveIndexed resolves `T[K]`.
func (c *checker) resolveIndexed(n *TypeNode) (Type, error) {
	obj, err := c.resolve(n.IndexObj)
	if err != nil {
		return TypeInvalid, err
	}
	key, err := c.resolve(n.IndexKey)
	if err != nil {
		return TypeInvalid, err
	}
	if obj, err = c.objectOf(obj, "an indexed access type", n.IndexObj.Pos); err != nil {
		return TypeInvalid, err
	}
	if key == TypeNever {
		return TypeNever, nil
	}
	keys := key.parts()
	var out []Type
	for _, k := range keys {
		if !k.IsLiteral() || k.litBase() != TypeString || k.lit().enum != nil {
			return TypeInvalid, c.errAt(n.IndexKey.Pos, "cannot index %s with type %s; the key must be a string literal or a union of them", obj, k)
		}
		m, ok := obj.obj().member(k.lit().str)
		if !ok {
			at := n.IndexKey.Pos
			for _, mn := range n.IndexKey.Members {
				if mn.Literal != nil {
					if lt, _ := literalNode(mn.Literal); lt == k {
						at = mn.Pos
					}
				}
			}
			return TypeInvalid, c.errAt(at, "%s is not a property of %s", k, obj)
		}
		out = append(out, m.Type)
	}
	return UnionOf(out), nil
}

// resolveParameters resolves `Parameters<F>`: the tuple of a function type's
// parameters.
func (c *checker) resolveParameters(tn *TypeNode) (Type, error) {
	f, err := c.resolve(tn.Args[0])
	if err != nil {
		return TypeInvalid, err
	}
	if !f.IsFunc() || f.IsNullable() {
		return TypeInvalid, c.errAt(tn.Args[0].Pos, "'Parameters' needs a function type, found %s", f)
	}
	if !f.IsRestFunc() {
		return TupleOf(f.Params()), nil
	}
	ps := f.Params()
	last := ps[len(ps)-1]
	if !last.IsTuple() {
		return TypeInvalid, c.errAt(tn.Args[0].Pos, "'Parameters' of %s is not a tuple: its rest parameter takes any number of arguments", f)
	}
	return TupleOf(append(append([]Type{}, ps[:len(ps)-1]...), last.TupleElems()...)), nil
}

// Rest parameters (stage 34a): `function f(a: A, ...rest: R)` with R an array
// or a tuple. The call site packs the trailing arguments into one array
// literal, so the callee takes an ordinary parameter and the bytecode has no
// new instruction. A spread argument `f(...xs)` is just an element of that
// literal, which the array-spread lowering already handles; a tuple rest
// refuses it there.

// restInfo is what a packed call remembers for its error messages.
type restInfo struct {
	callee string // `function "f"`
	fixed  int    // the arguments before the rest
}

// packRest replaces the trailing arguments of call by one array literal when
// the last parameter is a rest parameter. It runs before anything else looks
// at the arguments.
func (c *checker) packRest(call *Call, params []Param, callee string) error {
	n := len(params)
	if n == 0 || !params[n-1].Rest {
		return nil
	}
	return c.packRestN(call, n, callee)
}

// packRestN packs the call's arguments for a callee of n parameters, the last
// of them a rest parameter: a declared function, or a value of a rest function
// type.
func (c *checker) packRestN(call *Call, n int, callee string) error {
	// A receiver that is itself a call (`of(1, 2).ext()`) is checked twice by
	// the extension rewrite; the second time its arguments are packed already.
	if len(call.Args) == n {
		if lit, ok := call.Args[n-1].(*ArrayLit); ok && c.isRest(lit) {
			return nil
		}
	}
	args, err := c.packRestArgs(call.Pos, call.Args, call.Names, call.NamePos, n, callee)
	if err != nil {
		return err
	}
	call.Args = args
	return nil
}

func (c *checker) packRestArgs(at Pos, args []Expr, names []string, namePos []Pos, n int, callee string) ([]Expr, error) {
	if names != nil {
		return nil, c.errAt(namePos[firstNamed(names)], "named arguments cannot be used with %s, which has a rest parameter", callee)
	}
	if len(args) < n-1 {
		return nil, c.errAt(at, "%s expects at least %d argument(s), found %d", callee, n-1, len(args))
	}
	rest := &ArrayLit{Pos: at, Elems: append([]Expr{}, args[n-1:]...)}
	c.restLits[rest] = restInfo{callee: callee, fixed: n - 1}
	return append(args[:n-1:n-1], rest), nil
}

// restType checks the type a rest parameter was declared with.
func (c *checker) restType(p Param, t Type) error {
	if !p.Rest {
		return nil
	}
	if t.IsNullable() || !(t.IsArray() || t.IsTuple()) {
		return c.errAt(p.Type.Pos, "the rest parameter %q must have an array or tuple type, found %s", p.Name, t)
	}
	return nil
}

// restArity words the arity error of a tuple rest.
func (c *checker) restArity(lit *ArrayLit, want Type) error {
	info := c.restLits[lit]
	return c.errAt(lit.Pos, "%s expects %d argument(s), found %d", info.callee, info.fixed+len(want.TupleElems()), info.fixed+len(lit.Elems))
}

// restElem words a type error on an element of a packed rest.
func (c *checker) restElem(lit *ArrayLit, i int, want, got Type, el Expr) error {
	info := c.restLits[lit]
	return c.errAt(el.Position(), "argument %d of %s expects %s, found %s", info.fixed+i+1, info.callee, want, got)
}

// isRest reports an array literal a call packed for a rest parameter.
func (c *checker) isRest(lit *ArrayLit) bool {
	_, ok := c.restLits[lit]
	return ok
}

// declaredKeys is keyof of a class whose layout is not built yet, read from
// its declaration: the public fields and methods, those of its bases first.
func (c *checker) declaredKeys(k *classInfo, at Pos) (Type, error) {
	if len(k.decl.TypeParams) > 0 {
		return TypeInvalid, c.errAt(at, "keyof %s is not known yet here; use it inside a function body", k.name)
	}
	var keys []Type
	add := func(name string) { keys = append(keys, literalType(litInfo{base: TypeString, str: name})) }
	if b := k.decl.Extends; b != nil {
		base, ok := c.classes[b.Name]
		if !ok || len(b.Args) > 0 {
			return TypeInvalid, c.errAt(at, "keyof %s is not known yet here; use it inside a function body", k.name)
		}
		bt, err := c.declaredKeys(base, at)
		if err != nil {
			return TypeInvalid, err
		}
		keys = append(keys, bt.parts()...)
	}
	if k.decl.Ctor != nil {
		for _, p := range k.decl.Ctor.Params {
			if p.Property && p.Access == "" {
				add(p.Name)
			}
		}
	}
	for _, m := range k.decl.Members {
		if !m.Static && m.Access == "" && m.Accessor == "" {
			add(m.Name)
		}
	}
	return UnionOf(keys), nil
}

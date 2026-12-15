package compiler

import "strings"

// Destructuring (spec/types.md, "Destructuring"). The parser lowered each
// pattern to hidden constants and one declaration per name; the part each
// declaration reads is a PatGet, and the lowering below, which depends on
// the type of the source, is an ordinary expression in Info.Desugar. Nothing
// here is new to codegen.

func (c *checker) patGet(x *PatGet) (Type, error) {
	sym, ok := c.scope.lookup(x.Src)
	if !ok {
		return TypeInvalid, c.errAt(x.Pos, "internal error: the source of a destructuring is missing")
	}
	src := c.flowType(sym)
	if src == TypeNull || src.IsNullable() {
		hint := "check it first"
		if strings.HasPrefix(x.Src, "%n") {
			hint = "give the element a default, e.g. '[[a, b] = [0, 0]]', or destructure it in a separate step"
		}
		return TypeInvalid, c.errAt(x.PatPos, "cannot destructure a value of type %s: it may be null; %s", src, hint)
	}
	var lowered Expr
	want := TypeInvalid
	var err error
	switch x.Kind {
	case patIndex, patRestElem:
		lowered, want, err = c.arrayPart(x, src)
	default:
		lowered, want, err = c.objectPart(x, src)
	}
	if err != nil {
		return TypeInvalid, err
	}
	t, err := c.expect(lowered, want)
	if err != nil {
		return TypeInvalid, err
	}
	c.info.Desugar[x] = lowered
	return t, nil
}

func (c *checker) srcIdent(x *PatGet) *Ident { return &Ident{Pos: x.Pos, Name: x.Src} }

func (c *checker) number(at Pos, n int) *NumberLit { return &NumberLit{Pos: at, Value: float64(n)} }

// arrayPart lowers `[a]` and `[...r]`. An array has no fixed length, so an
// element past its end is null (or the default); a tuple's positions are
// all known.
func (c *checker) arrayPart(x *PatGet, src Type) (Expr, Type, error) {
	at := x.Pos
	elem := &Index{Pos: at, Object: c.srcIdent(x), Index: c.number(at, x.Index)}
	switch {
	case src.IsTuple():
		elems := src.TupleElems()
		if x.Kind == patRestElem {
			if x.Index > len(elems) {
				return nil, 0, c.errAt(x.PatPos, "the tuple %s has no element at index %d", src, x.Index)
			}
			rest := &ArrayLit{Pos: at}
			for i := x.Index; i < len(elems); i++ {
				rest.Elems = append(rest.Elems, &Index{Pos: at, Object: c.srcIdent(x), Index: c.number(at, i)})
			}
			return rest, TupleOf(elems[x.Index:]), nil
		}
		if x.Index >= len(elems) {
			return nil, 0, c.errAt(at, "the tuple %s has no element at index %d", src, x.Index)
		}
		if x.Default != nil {
			return nil, 0, c.errAt(x.Default.Position(),
				"this element of the tuple %s is always present, so its default would never be used", src)
		}
		return elem, TypeInvalid, nil
	case src.IsArray():
		if x.Kind == patRestElem {
			return &Call{Pos: at, Callee: &Member{Pos: at, Object: c.srcIdent(x), Name: "slice", NamePos: at},
				Args: []Expr{c.number(at, x.Index)}}, TypeInvalid, nil
		}
		// `i < xs.length ? xs[i] : default`, so a short array gives null
		// (or the default) instead of a RangeError.
		var missing Expr = &NullLit{Pos: at}
		want := TypeInvalid
		if x.Default != nil {
			missing, want = x.Default, src.Elem()
		}
		return &Cond{Pos: at,
			Cond: &Binary{Pos: at, Op: PuncGt, Left: &Member{Pos: at, Object: c.srcIdent(x), Name: "length", NamePos: at}, Right: c.number(at, x.Index)},
			Then: elem, Else: missing}, want, nil
	}
	return nil, 0, c.errAt(x.PatPos, "cannot destructure a value of type %s as an array: only arrays and tuples can be", src)
}

// objectPart lowers `{ a }`, `{ a = 1 }` and `{ ...rest }`.
func (c *checker) objectPart(x *PatGet, src Type) (Expr, Type, error) {
	at := x.Pos
	if src.IsUnion() {
		return nil, 0, c.errAt(x.PatPos, "cannot destructure the union %s; narrow it to one type first", src)
	}
	if x.Kind == patRestKey {
		switch {
		case src.IsClass():
			if k := src.obj().class; k.decl != nil && isStdFile(fileName(k.decl.Pos.File)) {
				return nil, 0, c.errAt(x.PatPos, "cannot take the rest of %s: instances of library classes have no rest", src)
			}
		case !src.IsObject():
			return nil, 0, c.errAt(x.PatPos, "cannot take the rest of %s: only objects and class instances have one", src)
		}
		return &ObjectLit{Pos: at, Props: []ObjProp{{NamePos: at, Value: c.srcIdent(x), Spread: true, Except: x.Except}}}, TypeInvalid, nil
	}
	read := &Member{Pos: x.KeyPos, Object: c.srcIdent(x), Name: x.Key, NamePos: x.KeyPos}
	if x.Default == nil {
		return read, TypeInvalid, nil
	}
	found, optional := fieldOptional(src, x.Key)
	if !found {
		// Let the read say what is wrong (no such property, a private one).
		if _, err := c.expr(read); err != nil {
			return nil, 0, err
		}
	}
	if !optional {
		return nil, 0, c.errAt(x.Default.Position(),
			"%q is not optional in %s, so its default would never be used; declare it optional ('%s?: T') or drop the default", x.Key, src, x.Key)
	}
	return &Binary{Pos: at, Op: PuncNullish, Left: read, Right: x.Default}, TypeInvalid, nil
}

// fieldOptional reports whether t has a field called name and whether it is
// optional (it reads as null when absent).
func fieldOptional(t Type, name string) (found, optional bool) {
	switch {
	case t.IsClass():
		for _, f := range t.obj().class.fields {
			if f.name == name {
				return true, f.optional
			}
		}
	case t.IsObject():
		if m, ok := t.obj().member(name); ok && !m.Method {
			return true, m.Optional
		}
	}
	return false, false
}

// tupleSource types the array literal that is the source of an array
// pattern as a tuple, element by element (nested literals under a nested
// array pattern too): `[a, b] = [b, a]` then keeps each element's type, as
// in TypeScript.
func (c *checker) tupleSource(lit *ArrayLit, pat *BindPat) (Type, error) {
	elems := make([]Type, len(lit.Elems))
	for i, el := range lit.Elems {
		var t Type
		var err error
		if sub, ok := el.(*ArrayLit); ok && !hasSpread(sub) && len(sub.Elems) > 0 && i < len(pat.Elems) && pat.Elems[i].Sub != nil && pat.Elems[i].Sub.Array {
			t, err = c.tupleSource(sub, pat.Elems[i].Sub)
			c.info.Types[sub] = t
		} else {
			t, err = c.expr(el)
		}
		if err != nil {
			return TypeInvalid, err
		}
		if t == TypeVoid {
			return TypeInvalid, c.errAt(el.Position(), "a void value cannot be an array element")
		}
		elems[i] = inferred(t)
	}
	t := TupleOf(elems)
	c.info.Types[lit] = t
	return t, nil
}

// shapedSource reports the tuple type of the value of a destructuring's
// hidden variable when it is an array literal read by an array pattern.
func (c *checker) shapedSource(d *VarDecl) (Type, bool, error) {
	lit, ok := d.Value.(*ArrayLit)
	if !ok || d.Shape == nil || !d.Shape.Array || d.Declared != nil || len(lit.Elems) == 0 || hasSpread(lit) {
		return TypeInvalid, false, nil
	}
	t, err := c.tupleSource(lit, d.Shape)
	return t, true, err
}

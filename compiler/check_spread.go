package compiler

// Array spread `[a, ...xs, b]`. The checker lowers a literal that holds a
// spread to
//
//	do { const %arr: T[] = []; %arr.push(a); for (const %s of xs) { %arr.push(%s) } %arr.push(b); %arr }
//
// so the for...of typing and iteration path is the only one, and codegen
// needs no instruction of its own (Info.Desugar). See spec/types.md.

func hasSpread(x *ArrayLit) bool {
	for _, el := range x.Elems {
		if _, ok := el.(*Spread); ok {
			return true
		}
	}
	return false
}

// spreadable reports what for...of accepts, so the error can name the
// spread instead of the loop.
func (c *checker) spreadable(t Type) bool {
	if t.IsNullable() {
		return false
	}
	switch {
	case t.IsArray(), t.IsTuple(), t == TypeString, isBytes(t), c.iterates(t), c.isGenerator(t):
		return true
	}
	coll := c.stdCollection(t)
	return coll == "URLSearchParams" || coll == "Headers"
}

// spreadLit checks an array literal with spreads. want is the contextual
// element type, or TypeInvalid. Each element and spread operand is checked
// once, in order; the loops then run over them wrapped as Checked.
func (c *checker) spreadLit(x *ArrayLit, want Type) (Type, error) {
	type part struct {
		val    Expr // the element, or the spread operand
		t      Type
		spread bool
		elem   Type
	}
	parts := make([]part, len(x.Elems))
	var j elemJoin
	for i, el := range x.Elems {
		sp, isSpread := el.(*Spread)
		if !isSpread {
			t, err := c.expect(el, want)
			if err != nil {
				return TypeInvalid, err
			}
			parts[i] = part{val: el, t: t}
			if want == TypeInvalid {
				if err := c.joinElem(&j, t, el.Position()); err != nil {
					return TypeInvalid, err
				}
			} else if t == TypeVoid {
				return TypeInvalid, c.errAt(el.Position(), "a void value cannot be an array element")
			} else if !assignable(t, want) {
				return TypeInvalid, c.errAt(el.Position(), "array element %d expects %s, found %s", i+1, want, t)
			}
			continue
		}
		t, err := c.expr(sp.Operand)
		if err != nil {
			return TypeInvalid, err
		}
		if !c.spreadable(t) {
			return TypeInvalid, c.errAt(sp.Operand.Position(),
				"cannot spread %s: only arrays, tuples, strings and iterables can be spread", t)
		}
		// Probe the loop once to learn the element type it binds.
		probe := &Ident{Pos: sp.Pos, Name: spreadElem}
		loop := &ForOf{Pos: sp.Pos, Name: spreadElem, NamePos: sp.Pos, IsConst: true,
			Iter: &Checked{Inner: sp.Operand, Type: t},
			Body: &Block{Pos: sp.Pos, Stmts: []Stmt{&ExprStmt{Pos: sp.Pos, Expr: probe}}}}
		if err := c.forOf(loop); err != nil {
			return TypeInvalid, err
		}
		et := c.info.Types[probe]
		parts[i] = part{val: sp.Operand, t: t, spread: true, elem: et}
		if want == TypeInvalid {
			if err := c.joinElem(&j, et, sp.Operand.Position()); err != nil {
				return TypeInvalid, err
			}
		} else if !assignable(et, want) {
			return TypeInvalid, c.errAt(sp.Operand.Position(), "cannot spread %s into an array of %s: its elements are %s", t, want, et)
		}
	}
	elem := want
	if want == TypeInvalid {
		at, err := c.joinResult(&j, x.Pos)
		if err != nil {
			return TypeInvalid, err
		}
		elem = at.Elem()
	}
	pos := x.Pos
	arr := func() Expr { return &Ident{Pos: pos, Name: spreadArr} }
	push := func(v Expr) Stmt {
		return &ExprStmt{Pos: pos, Expr: &Call{Pos: pos, Callee: &Member{Pos: pos, Object: arr(), Name: "push", NamePos: pos}, Args: []Expr{v}}}
	}
	stmts := []Stmt{&VarDecl{Pos: pos, Name: spreadArr, NamePos: pos, IsConst: true,
		Declared: &TypeNode{Pos: pos, Known: ArrayOf(elem)}, Value: &ArrayLit{Pos: pos}}}
	for _, p := range parts {
		if !p.spread {
			stmts = append(stmts, push(&Checked{Inner: p.val, Type: p.t}))
			continue
		}
		stmts = append(stmts, &ForOf{Pos: pos, Name: spreadElem, NamePos: pos, IsConst: true, NoClose: true,
			Iter: &Checked{Inner: p.val, Type: p.t},
			Body: &Block{Pos: pos, Stmts: []Stmt{push(&Ident{Pos: pos, Name: spreadElem})}}})
	}
	be := &BlockExpr{Pos: pos, Block: &Block{Pos: pos, Stmts: stmts}, Value: arr()}
	t, err := c.blockExpr(be, TypeInvalid)
	if err != nil {
		return TypeInvalid, err
	}
	c.info.Desugar[x] = be
	return t, nil
}

// Hidden names of the lowering; '%' cannot start a user identifier.
const (
	spreadArr  = "%arr"
	spreadElem = "%s"
)

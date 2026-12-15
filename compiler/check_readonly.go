package compiler

// Opt-in immutability (stage 20): `readonly T[]`, `ReadonlyArray<T>`,
// `Readonly<T>` and `as const`. Nothing is frozen at runtime: a readonly
// type is a view the checker will not let write, so `let` and plain fields
// stay mutable as in TypeScript.

// resolveReadonly resolves `ReadonlyArray<T>` and `Readonly<T>`.
func (c *checker) resolveReadonly(tn *TypeNode) (Type, error) {
	t, err := c.resolve(tn.Args[0])
	if err != nil {
		return TypeInvalid, err
	}
	if tn.Name == "ReadonlyArray" {
		if t == TypeVoid {
			return TypeInvalid, c.errAt(tn.Args[0].Pos, "'void' cannot be an array element type")
		}
		return ReadonlyArrayOf(t), nil
	}
	r, ok := readonlyOf(t)
	if !ok {
		return TypeInvalid, c.errAt(tn.Pos, "'Readonly<T>' applies to object types, unions of them and arrays, found %s; "+
			"mark the fields of a class 'readonly' instead", t)
	}
	return r, nil
}

// readonlyOf makes every property of an object type readonly, and an array
// a readonly array. Only the first level: it is not deep, as in TypeScript.
func readonlyOf(t Type) (Type, bool) {
	switch {
	case t.IsNullable():
		r, ok := readonlyOf(t.NonNull())
		return r.OrNull(), ok
	case t.IsUnion():
		var out []Type
		for _, m := range t.Members() {
			r, ok := readonlyOf(m)
			if !ok {
				return TypeInvalid, false
			}
			out = append(out, r)
		}
		return UnionOf(out), true
	case t.IsArray():
		return ReadonlyArrayOf(t.Elem()), true
	case t.IsObject():
		ms := append([]member{}, t.obj().members...)
		for i := range ms {
			ms[i].Readonly = true
		}
		return ObjectOf(ms), true
	}
	return TypeInvalid, false
}

// mutators are the array methods that write to their receiver.
var mutators = map[string]bool{
	"push": true, "pop": true, "shift": true, "unshift": true, "reverse": true, "fill": true, "sort": true,
}

// asConst checks `e as const`: an array literal becomes a readonly array, an
// object literal an object whose properties are readonly and keep the
// literal types of their literal values, as in TypeScript.
func (c *checker) asConst(x *AsExpr) (Type, error) {
	switch lit := x.Expr.(type) {
	case *ObjectLit:
		for _, p := range lit.Props {
			if p.Spread {
				return TypeInvalid, c.errAt(p.NamePos, "'as const' cannot be applied to an object literal with a spread; annotate the type instead")
			}
		}
		t, err := c.expr(lit)
		if err != nil {
			return TypeInvalid, err
		}
		ms := append([]member{}, t.obj().members...)
		for i, p := range lit.Props {
			if lt, ok := literalNode(p.Value); ok {
				ms[i].Type = lt
			}
			ms[i].Readonly = true
		}
		// ponytail: only direct literal values keep a literal type; nested
		// objects and arrays are not made readonly. Deep `as const` when needed.
		return ObjectOf(ms), nil
	case *ArrayLit:
		t, err := c.expr(lit)
		if err != nil {
			return TypeInvalid, err
		}
		return ReadonlyArrayOf(t.Elem()), nil
	}
	return TypeInvalid, c.errAt(x.Pos, "'as const' applies to an array or object literal")
}

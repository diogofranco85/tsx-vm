package compiler

// typeRefCall checks `typeRefParts<T>()`, which only tsv:decorators may write:
// the flattened descriptor of T (the layout of the class table's TypeRefs:
// one name per node, four numbers per node) as two array literals, handed to
// `typeRefFrom`. T is the concrete type of the instantiation, so
// `typeRefOf<T>()` inside a generic function describes each instance.
func (c *checker) typeRefCall(call *Call) (Type, error) {
	t, err := c.resolve(call.TypeArgs[0])
	if err != nil {
		return TypeInvalid, err
	}
	pos := call.Pos
	names, shape := &ArrayLit{Pos: pos}, &ArrayLit{Pos: pos}
	var walk func(n refNode)
	walk = func(n refNode) {
		names.Elems = append(names.Elems, &StringLit{Pos: pos, Value: n.Name})
		class := Expr(&NumberLit{Pos: pos})
		if n.Class != TypeInvalid {
			class = &TypeIdx{Pos: pos, T: n.Class}
		}
		nullable := 0.0
		if n.Nullable {
			nullable = 1
		}
		shape.Elems = append(shape.Elems, &NumberLit{Pos: pos, Value: float64(n.Kind)},
			&NumberLit{Pos: pos, Value: nullable}, class, &NumberLit{Pos: pos, Value: float64(len(n.Args))})
		for _, a := range n.Args {
			walk(a)
		}
	}
	walk(describeRef(c.instOf, t))
	for _, e := range []Expr{names, shape} {
		if _, err := c.expr(e); err != nil {
			return TypeInvalid, err
		}
	}
	env := c.decoratorEnv()
	result := env.named["TypeRef"]
	c.lower(call, &Lowering{Operands: []Expr{names, shape}, IsCall: true, Func: c.info.FuncOf[env.funcs["typeRefFrom"]]})
	return result, nil
}

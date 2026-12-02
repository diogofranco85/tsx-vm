package compiler

// Operator overloading (stage 20): a class defines `operator +(other: T): R`
// and `a + b` on its instances calls it. Only arithmetic and ordering
// operators; never on primitives; `===` stays identity. The call is
// lowered to `do { const %l = a; %l.operator+(b) }`, so `a` is checked and
// evaluated once and the method is dispatched like any other.

var comparisonOps = map[TokenKind]bool{PuncLt: true, PuncLe: true, PuncGt: true, PuncGe: true}

func (c *checker) operatorCall(b *Binary, left Type) (Type, error) {
	name := "operator" + b.Op.String()
	k := left.obj().class
	mi := k.method(name)
	if mi == nil {
		return TypeInvalid, c.errAt(b.Pos, "operator '%s' cannot be applied to %s: the class defines no 'operator %s'",
			b.Op, left, b.Op)
	}
	if len(mi.typ.Params()) != 1 || mi.typ.Result() == TypeVoid || (comparisonOps[b.Op] && mi.typ.Result() != TypeBool) {
		want := "takes one parameter and returns a value"
		if comparisonOps[b.Op] {
			want = "takes one parameter and returns boolean"
		}
		return TypeInvalid, c.errAt(mi.fn.NamePos, "'operator %s' of %q must be a method that %s", b.Op, k.name, want)
	}
	pop := c.pushScope()
	defer pop()
	decl := &VarDecl{Pos: b.Pos, Name: "%l", NamePos: b.Pos, Value: b.Left, IsConst: true}
	c.declare(decl, "%l", left, true)
	call := &Call{Pos: b.Pos, Callee: &Member{Pos: b.Pos, Object: &Ident{Pos: b.Pos, Name: "%l"}, Name: name, NamePos: b.Pos},
		Args: []Expr{b.Right}}
	t, err := c.expr(call)
	if err != nil {
		return TypeInvalid, err
	}
	blk := &Block{Pos: b.Pos, Stmts: []Stmt{decl}}
	c.info.ScopeSyms[blk] = c.scope.order
	c.info.Desugar[b] = &BlockExpr{Pos: b.Pos, Block: blk, Value: call}
	return t, nil
}

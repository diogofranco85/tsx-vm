package compiler

// Checking of block expressions, the pipe and the postfix `?` (stage 20).
// The pipe and `?` are lowered to block expressions, so codegen needs no
// instruction of its own for them.

// tryName is the hidden variable that holds the operand of a `?`.
const tryName = "%try"

// expectScoped checks the expressions that take their context's type: a
// block, a pipe and a match. ok is false for any other expression.
func (c *checker) expectScoped(e Expr, want Type) (Type, bool, error) {
	var t Type
	var err error
	switch x := e.(type) {
	case *BlockExpr:
		t, err = c.blockExpr(x, want)
	case *Pipe:
		t, err = c.pipe(x, want)
	case *Match:
		t, err = c.match(x, want)
	default:
		return TypeInvalid, false, nil
	}
	return t, true, err
}

// blockExpr checks `do { stmts; value }`. A `break` or `continue` cannot
// leave it: the operand stack holds the half-built expression around it.
func (c *checker) blockExpr(x *BlockExpr, want Type) (Type, error) {
	pop := c.pushScope()
	defer pop()
	loops, switches := c.fn.loopDepth, c.fn.switchDepth
	c.fn.loopDepth, c.fn.switchDepth = 0, 0
	defer func() { c.fn.loopDepth, c.fn.switchDepth = loops, switches }()
	if err := c.checkStmts(x.Block.Stmts); err != nil {
		return TypeInvalid, err
	}
	t, err := c.expect(x.Value, want)
	if err != nil {
		return TypeInvalid, err
	}
	if t == TypeVoid && !x.Void {
		return TypeInvalid, c.errAt(x.Value.Position(), "the value of a block expression cannot be void")
	}
	c.info.ScopeSyms[x.Block] = c.scope.order
	return t, nil
}

// pipe checks `a |> f(%)`: the right side runs with `%` bound to a, and it
// must use `%`, as in the Hack-pipe proposal.
func (c *checker) pipe(x *Pipe, want Type) (Type, error) {
	if !usesTopic(x.Right) {
		return TypeInvalid, c.errAt(x.Right.Position(), "a pipe step must use '%%' for the piped value, e.g. '|> f(%%)'")
	}
	decl := &VarDecl{Pos: x.Pos, Name: topicName, NamePos: x.Pos, Value: x.Left, IsConst: true}
	be := &BlockExpr{Pos: x.Pos, Block: &Block{Pos: x.Pos, Stmts: []Stmt{decl}}, Value: x.Right}
	t, err := c.blockExpr(be, want)
	if err != nil {
		return TypeInvalid, err
	}
	c.info.Desugar[x] = be
	return t, nil
}

// usesTopic reports a `%` that belongs to this step: one inside a nested
// pipe's right side belongs to that pipe.
func usesTopic(e Node) bool {
	switch x := e.(type) {
	case *Ident:
		return x.Name == topicName
	case *Pipe:
		return usesTopic(x.Left)
	}
	for _, ch := range children(e) {
		if usesTopic(ch) {
			return true
		}
	}
	return false
}

// resultOf splits a Result-shaped union, `{ ok: true, value: T } | { ok:
// false, error: E }`, into T and E.
func resultOf(t Type) (val, errT Type, ok bool) {
	if !t.IsUnion() || t.IsNullable() || len(t.Members()) != 2 {
		return TypeInvalid, TypeInvalid, false
	}
	var hasOk, hasErr bool
	for _, m := range t.Members() {
		if !m.IsObject() {
			return TypeInvalid, TypeInvalid, false
		}
		flag, found := m.obj().member("ok")
		if !found || !flag.Type.IsLiteral() || flag.Type.litBase() != TypeBool {
			return TypeInvalid, TypeInvalid, false
		}
		if flag.Type.lit().b {
			v, has := m.obj().member("value")
			val, hasOk = v.Type, has
		} else {
			e, has := m.obj().member("error")
			errT, hasErr = e.Type, has
		}
	}
	return val, errT, hasOk && hasErr
}

// tryExpr checks `e?`: inside a function returning Result<_, E2> it yields
// the value of a Result<T, E> and returns the error at once, which must fit
// E2. It is lowered to
//
//	do { const %try = e; if (!%try.ok) { return { ok: false, error: %try.error } } %try.value }
func (c *checker) tryExpr(x *TryExpr) (Type, error) {
	pop := c.pushScope()
	defer pop()
	decl := &VarDecl{Pos: x.Pos, Name: tryName, NamePos: x.Pos, Value: x.Operand, IsConst: true}
	if err := c.varDecl(decl); err != nil {
		return TypeInvalid, err
	}
	sym, _ := c.scope.lookup(tryName)
	_, errT, ok := resultOf(sym.Type)
	if !ok {
		return TypeInvalid, c.errAt(x.Pos, "'?' needs a Result<T, E>, found %s", sym.Type)
	}
	if c.fn.decl == c.info.Module || c.fn.infer {
		return TypeInvalid, c.errAt(x.Pos, "'?' can only be used in a function that declares a Result<T, E> return type")
	}
	_, outErr, ok := resultOf(c.fn.result)
	if !ok {
		return TypeInvalid, c.errAt(x.Pos, "'?' can only be used in a function returning Result<T, E>, but %s returns %s",
			fnLabel(c.fn.decl), c.fn.result)
	}
	if !assignable(errT, outErr) {
		return TypeInvalid, c.errAt(x.Pos, "the error type %s of this '?' is not assignable to the error type %s of %s",
			errT, outErr, fnLabel(c.fn.decl))
	}
	ref := func(name string) Expr {
		return &Member{Pos: x.Pos, Object: &Ident{Pos: x.Pos, Name: tryName}, Name: name, NamePos: x.Pos}
	}
	fail := &Return{Pos: x.Pos, Value: &ObjectLit{Pos: x.Pos, Props: []ObjProp{
		{Name: "ok", NamePos: x.Pos, Value: &BoolLit{Pos: x.Pos}},
		{Name: "error", NamePos: x.Pos, Value: ref("error")},
	}}}
	guard := &If{Pos: x.Pos, Cond: &Unary{Pos: x.Pos, Op: PuncBang, Operand: ref("ok")}, Then: fail}
	if err := c.stmt(guard); err != nil {
		return TypeInvalid, err
	}
	value := ref("value")
	t, err := c.expr(value)
	if err != nil {
		return TypeInvalid, err
	}
	blk := &Block{Pos: x.Pos, Stmts: []Stmt{decl, guard}}
	c.info.ScopeSyms[blk] = c.scope.order
	c.info.Desugar[x] = &BlockExpr{Pos: x.Pos, Block: blk, Value: value}
	return t, nil
}

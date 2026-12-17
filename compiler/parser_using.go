package compiler

import "strconv"

// `using` and `await using` (stage 43, spec/types.md section 17). Like
// `defer`, the parser rewrites the declaration: the statements after it in
// the block become the body of a try whose finally disposes the resource.
//
//	const x = e
//	let $uerr1: Error | null = null
//	try { rest } catch ($ue1) { $uerr1 = $ue1; throw $ue1 }
//	finally {
//	  if (x !== null) {
//	    try { x.dispose() } catch ($ud1) {
//	      if ($uerr1 !== null) { throw new SuppressedError($ud1, $uerr1, "...") }
//	      throw $ud1
//	    }
//	  }
//	}
//
// The checker picks dispose or asyncDispose once it knows the type
// (check_using.go). The finally is the same machinery `defer` uses, so it
// runs on return, break, continue and throw.

// atUsing recognizes `using x =` and `await using x =` (or `x:` for a type
// annotation); anywhere else `using` stays an ordinary name.
func (p *parser) atUsing() bool {
	n := 0
	if p.at(KwAwait) {
		n = 1
	}
	t, name, after := p.ahead(n), p.ahead(n+1), p.ahead(n+2)
	return t.Kind == TokIdent && t.Str == "using" && name.Kind == TokIdent && name.Line == t.Line &&
		(after.Kind == PuncAssign || after.Kind == PuncColon)
}

// usingStmt parses the declaration and everything after it in the block.
func (p *parser) usingStmt(b *Block, open Token) error {
	info := &UsingInfo{}
	if p.at(KwAwait) {
		info.Await, info.AwaitPos = true, posOf(p.advance())
	}
	kw := p.advance() // 'using'
	pos := posOf(kw)
	kw.Kind = KwConst
	decl, err := p.varDeclFrom(kw)
	if err != nil {
		return err
	}
	if err := p.endStmt(); err != nil {
		return err
	}
	decl.Using = info
	rest := &Block{Pos: pos}
	if err := p.stmtsInto(rest, open); err != nil {
		return err
	}

	p.usings++
	sfx := strconv.Itoa(p.usings)
	errName, caught, failed := "$uerr"+sfx, "$ue"+sfx, "$ud"+sfx
	id := func(n string) *Ident { return &Ident{Pos: pos, Name: n} }
	notNull := func(n string) Expr {
		return &Binary{Pos: pos, Op: PuncStrictNe, Left: id(n), Right: &NullLit{Pos: pos}}
	}
	method := &Member{Pos: pos, Object: id(decl.Name), Name: "dispose", NamePos: pos}
	call := &Call{Pos: pos, Callee: method}
	stmt := &ExprStmt{Pos: pos, Expr: call}
	if info.Await {
		method.Name = "asyncDispose"
		stmt.Expr = &AwaitExpr{Pos: pos, Operand: call}
	}
	info.Stmt, info.Call, info.Method = stmt, call, method

	errDecl := &VarDecl{Pos: pos, Name: errName, NamePos: pos, Value: &NullLit{Pos: pos}, Declared: &TypeNode{
		Pos: pos, Members: []*TypeNode{{Pos: pos, Name: "Error"}, {Pos: pos, Name: "null"}}}}
	remember := &Block{Pos: pos, Stmts: []Stmt{
		&ExprStmt{Pos: pos, Expr: &Assign{Pos: pos, Target: id(errName), Value: id(caught)}},
		&Throw{Pos: pos, Value: id(caught)},
	}}
	suppress := &Block{Pos: pos, Stmts: []Stmt{
		&If{Pos: pos, Cond: notNull(errName), Then: &Block{Pos: pos, Stmts: []Stmt{
			&Throw{Pos: pos, Value: &NewExpr{Pos: pos, Class: "SuppressedError", ClassPos: pos,
				Args: []Expr{id(failed), id(errName), &StringLit{Pos: pos, Value: "An error was suppressed during disposal"}}}},
		}}},
		&Throw{Pos: pos, Value: id(failed)},
	}}
	finally := &Block{Pos: pos, Stmts: []Stmt{
		&If{Pos: pos, Cond: notNull(decl.Name), Then: &Block{Pos: pos, Stmts: []Stmt{
			&Try{Pos: pos, Block: &Block{Pos: pos, Stmts: []Stmt{stmt}}, Name: failed, NamePos: pos, Catch: suppress},
		}}},
	}}
	info.Finally = finally
	b.Stmts = append(b.Stmts, decl, errDecl,
		&Try{Pos: pos, Block: rest, Name: caught, NamePos: pos, Catch: remember, Finally: finally})
	return nil
}

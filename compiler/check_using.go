package compiler

// `using` / `await using` checks (stage 43); the rewrite is parser_using.go.

// memberFunc is the function type of member name of t, if it has one.
func memberFunc(t Type, name string) (Type, bool) {
	if !t.hasMembers() {
		return TypeInvalid, false
	}
	if m, ok := t.obj().member(name); ok && m.Type.IsFunc() {
		return m.Type, true
	}
	if t.IsClass() {
		if m := t.obj().class.method(name); m != nil && m.typ.IsFunc() {
			return m.typ, true
		}
	}
	return TypeInvalid, false
}

// usingDecl validates the declaration d of type t and picks the method the
// generated finally calls: dispose(): void, or asyncDispose(): Promise<void>
// for `await using` (which also takes a value that only has dispose, as in
// TC39).
func (c *checker) usingDecl(d *VarDecl, t Type) error {
	u := d.Using
	if u.Await && !c.fn.decl.Async && !c.fn.decl.GenAsync && c.fn.decl != c.info.Module {
		return c.errAt(u.AwaitPos, "'await using' is only allowed in an async function or at the top level of the module")
	}
	nt := t.NonNull()
	sync, hasSync := memberFunc(nt, "dispose")
	async, hasAsync := memberFunc(nt, "asyncDispose")
	okSync := hasSync && len(sync.Params()) == 0 && sync.Result() == TypeVoid
	okAsync := hasAsync && len(async.Params()) == 0 && async.Result().IsPromise() && async.Result().Elem() == TypeVoid
	at := d.Value.Position()
	kw := "using"
	if u.Await {
		kw = "await using"
	}
	if !t.IsNullable() {
		u.Finally.Stmts = u.Finally.Stmts[0].(*If).Then.(*Block).Stmts
	}
	switch {
	case u.Await && okAsync:
		return nil
	case okSync:
		u.Method.Name = "dispose"
		u.Stmt.Expr = u.Call // no await: dispose() returns void
		return nil
	case okAsync:
		return c.errAt(at, "'using' needs a value with dispose(): void, but %s only has asyncDispose(): Promise<void>; write 'await using %s = ...'", t, d.Name)
	case hasSync || hasAsync:
		return c.errAt(at, "'%s %s' needs dispose(): void or asyncDispose(): Promise<void> with no parameters, found %s", kw, d.Name, t)
	}
	return c.errAt(at, "'%s %s' needs a value with a dispose(): void method (a Disposable), found %s", kw, d.Name, t)
}

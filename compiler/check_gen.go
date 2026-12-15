package compiler

import "github.com/diogofranco85/tsx-vm/vm"

// Generators and iteration (stage 21); see spec/types.md section 17.
//
// `function* f(): Generator<T, R, N> { body }` is rewritten, before its body
// is checked, to `function f(): Generator<T, R, N> { return new
// Generator<T, R, N>((): R => { body }) }`. The inner function is marked
// GenBody: it is the frame GEN_RESUME splices onto the caller's stack, and
// only it may `yield`. Everything else (the protocol, return(), throw()) is
// the class in stdlib/modules/iter.tsv.

var genHelpers = map[string]bool{"genNext": true, "genReturn": true, "genThrow": true, "genTake": true}

// genHelper checks a call of a helper iter.tsv is written with: the three
// resume modes (GEN_RESUME, a boolean `done`) and genTake<T>, which takes the
// value the body yielded or returned.
func (c *checker) genHelper(call *Call, name string) (Type, error) {
	for _, a := range call.Args {
		if _, err := c.expr(a); err != nil {
			return TypeInvalid, err
		}
	}
	if name == "genTake" {
		if len(call.TypeArgs) != 1 || len(call.Args) != 1 {
			return TypeInvalid, c.errAt(call.Pos, "internal error: genTake<T>(g) takes one type and one argument")
		}
		t, err := c.resolve(call.TypeArgs[0])
		if err != nil {
			return TypeInvalid, err
		}
		c.lower(call, &Lowering{Operands: call.Args, Native: "Gen.take"})
		return t, nil
	}
	if len(call.Args) != 2 {
		return TypeInvalid, c.errAt(call.Pos, "internal error: %s takes two arguments", name)
	}
	mode := map[string]byte{"genNext": vm.GenNext, "genReturn": vm.GenReturn, "genThrow": vm.GenThrow}[name]
	c.lower(call, &Lowering{Operands: call.Args, Resume: true, ResumeMode: mode})
	c.invalidateCalls()
	return TypeBool, nil
}

// genParts reads Generator<T, R, N> or AsyncGenerator<T, R, N> off a
// declared return type.
func (c *checker) genParts(t Type, async bool) (tt, r, n Type, ok bool) {
	want := "Generator"
	if async {
		want = "AsyncGenerator"
	}
	rec, found := c.instOf[t]
	if !found || rec.generic != want || len(rec.args) != 3 || t.IsNullable() {
		return 0, 0, 0, false
	}
	return rec.args[0], rec.args[1], rec.args[2], true
}

// wrapGenerator rewrites a generator function's body (see the file comment).
func (c *checker) wrapGenerator(fn *FuncDecl, sig Signature) error {
	async := fn.Async
	tt, r, n, ok := c.genParts(sig.Result, async)
	if !ok {
		want, alias := "Generator<T, R, N> or IterableIterator<T>", "function*"
		if async {
			want, alias = "AsyncGenerator<T, R, N> or AsyncIterableIterator<T>", "async function*"
		}
		pos := fn.NamePos
		if fn.Result != nil {
			pos = fn.Result.Pos
		}
		return c.errAt(pos, "%s %q must declare its return type as %s, found %s", alias, fn.Name, want, sig.Result)
	}
	fn.Async = false
	pos := fn.Pos
	known := func(t Type) *TypeNode { return &TypeNode{Pos: pos, Known: t} }
	inner := &FuncDecl{Pos: fn.Pos, Name: fn.Name, NamePos: fn.NamePos, Arrow: true, Body: fn.Body,
		Result: known(r), GenBody: true, GenAsync: async, GenT: tt, GenN: n, Synthetic: fn.Synthetic}
	class := "Generator"
	if async {
		class = "AsyncGenerator"
	}
	ctor := &NewExpr{Pos: pos, Class: class, ClassPos: pos, Args: []Expr{&FuncLit{Pos: pos, Fn: inner}},
		TypeArgs: []*TypeNode{known(tt), known(r), known(n)}}
	fn.Body = &Block{Pos: fn.Body.Pos, Stmts: []Stmt{&Return{Pos: pos, Value: ctor}}}
	return nil
}

// yieldExpr checks `yield e` inside a generator body: e must fit the
// generator's T, and the expression's value is what next(v) sent, an N or
// null.
func (c *checker) yieldExpr(x *YieldExpr) (Type, error) {
	d := c.fn.decl
	if !d.GenBody {
		return TypeInvalid, c.errAt(x.Pos, "'yield' is only allowed directly in the body of a generator function ('function*')")
	}
	if x.Delegate {
		return TypeInvalid, c.errAt(x.Pos, "'yield*' is a statement: write it on its own line, e.g. 'yield* other()'")
	}
	got, err := c.expect(x.Value, d.GenT)
	if err != nil {
		return TypeInvalid, err
	}
	if !c.assignableTo(got, d.GenT) {
		return TypeInvalid, c.errAt(x.Value.Position(), "cannot yield a value of type %s from a generator of %s", got, d.GenT)
	}
	c.invalidateCalls()
	return d.GenN.OrNull(), nil
}

// yieldFrom lowers the statement `yield* it` to `for (const $y of it) { yield
// $y }`, or `for await` inside an async generator.
//
// ponytail: the values next(v) sends are not passed on to the inner iterator
// and its return value is dropped; give Generator a delegate method when a
// program needs them.
func (c *checker) yieldFrom(s *ExprStmt, y *YieldExpr) error {
	if !c.fn.decl.GenBody {
		return c.errAt(y.Pos, "'yield*' is only allowed directly in the body of a generator function ('function*')")
	}
	loop := &ForOf{Pos: y.Pos, Name: "$y", NamePos: y.Pos, IsConst: true, Await: c.fn.decl.GenAsync, Iter: y.Value,
		Body: &ExprStmt{Pos: y.Pos, Expr: &YieldExpr{Pos: y.Pos, Value: &Ident{Pos: y.Pos, Name: "$y"}}}}
	if err := c.forOf(loop); err != nil {
		return err
	}
	s.Lowered = loop
	return nil
}

// hasMember reports a class or object type with a member called name.
func hasMemberNamed(t Type, name string) bool {
	if t.IsNullable() || !t.hasMembers() {
		return false
	}
	if t.IsClass() && t.obj().class.method(name) != nil {
		return true
	}
	_, ok := t.obj().member(name)
	return ok
}

// iterates reports a value `for...of` can walk through its iterator()
// method (the TSX-VM spelling of [Symbol.iterator]).
func (c *checker) iterates(t Type) bool { return hasMemberNamed(t, "iterator") }

// forIterator lowers `for (const x of it) body` over an iterable to
//
//	{ const $it = it.iterator()
//	  try { while (true) { const $r = $it.next(null); if ($r.done) { break }
//	        const x = $r.value; body } } finally { $it.close() } }
//
// `for await` calls asyncIterator() and awaits next() and close(). The
// finally (only when the iterator has a close() method, as a Generator
// does) is what makes break, return and a throw in the body finish the
// generator's pending finally and defer blocks.
func (c *checker) forIterator(x *ForOf, t Type) error {
	method := "iterator"
	if x.Await {
		method = "asyncIterator"
	}
	if !c.isGenerator(t) && !hasMemberNamed(t, method) {
		what := "an array, a string or an iterable (a value with an 'iterator()' method)"
		if x.Await {
			what = "an async iterable (a value with an 'asyncIterator()' method)"
		}
		return c.errAt(x.Iter.Position(), "'for%s...of' needs %s, found %s", map[bool]string{true: " await", false: ""}[x.Await], what, t)
	}
	pos := x.Pos
	id := func(n string) *Ident { return &Ident{Pos: pos, Name: n} }
	call := func(obj Expr, m string, args ...Expr) Expr {
		var e Expr = &Call{Pos: pos, Callee: &Member{Pos: pos, Object: obj, Name: m, NamePos: pos}, Args: args}
		if x.Await && m != "iterator" && m != "asyncIterator" {
			e = &AwaitExpr{Pos: pos, Operand: e}
		}
		return e
	}
	var source Expr = call(&Checked{Inner: x.Iter, Type: t}, method)
	if c.isGenerator(t) {
		source = &Checked{Inner: x.Iter, Type: t} // an iterator is its own iterable; a Generator also has close()
	}
	itDecl := &VarDecl{Pos: pos, Name: "$it", NamePos: pos, IsConst: true, Value: source}
	body := &Block{Pos: pos, Stmts: []Stmt{
		&VarDecl{Pos: pos, Name: "$r", NamePos: pos, IsConst: true, Value: call(id("$it"), "next", &NullLit{Pos: pos})},
		&If{Pos: pos, Cond: &Member{Pos: pos, Object: id("$r"), Name: "done", NamePos: pos}, Then: &Break{Pos: pos}},
		&VarDecl{Pos: x.NamePos, Name: x.Name, NamePos: x.NamePos, IsConst: x.IsConst, Value: &Member{Pos: pos, Object: id("$r"), Name: "value", NamePos: pos}},
		x.Body,
	}}
	loop := &While{Pos: pos, Cond: &BoolLit{Pos: pos, Value: true}, Body: body}
	out := &Block{Pos: pos, Stmts: []Stmt{itDecl}}
	// The iterator's type is known only once `$it` is declared; check the
	// declaration first, then decide whether the loop needs a close().
	pop := c.pushScope()
	defer pop()
	if err := c.stmt(itDecl); err != nil {
		return err
	}
	var closer Stmt
	if sym, ok := c.scope.lookup("$it"); ok && hasMemberNamed(sym.Type, "close") && !x.NoClose {
		closer = &Block{Pos: pos, Stmts: []Stmt{&ExprStmt{Pos: pos, Expr: call(id("$it"), "close")}}}
	}
	if closer != nil {
		out.Stmts = append(out.Stmts, &Try{Pos: pos, Block: &Block{Pos: pos, Stmts: []Stmt{loop}}, Finally: closer.(*Block)})
	} else {
		out.Stmts = append(out.Stmts, loop)
	}
	for _, s := range out.Stmts[1:] {
		if err := c.stmt(s); err != nil {
			return err
		}
	}
	x.Lowered = out
	return nil
}

// isGenerator reports a Generator, an Iterator or their async forms: a value
// that is its own iterator, so `for...of` walks it directly.
func (c *checker) isGenerator(t Type) bool {
	rec, ok := c.instOf[t]
	return ok && (rec.generic == "Generator" || rec.generic == "AsyncGenerator" || rec.generic == "Iterator" || rec.generic == "AsyncIterator")
}

package compiler

import "strconv"

// util.promisify (stage 40). TSX-VM has no overloads and no variadic tuples, so
// the shape Node's typings match is checked here:
//
//   - `$cb` is the bound of promisify's parameter: a function whose last
//     parameter is a callback `(err: E | null, value: R) => void` (E an Error
//     type; more than one value keeps the first, as Node does).
//   - `$Promisified<F>` is `(...the other parameters) => Promise<R>`, or
//     Promise<void> when the callback takes the error only.
//   - `promisifyOf<F>(f)` (library only) builds that function; the runtime is
//     promisifyValue/promisifyVoid of stdlib/modules/util.tsv.
//   - a function `X` with a sibling `X$promisified` in its module is promisified
//     to the sibling (Node's util.promisify.custom): customPromisify.

// callbackShape returns the callback type of a function type that fits `$cb`.
func (c *checker) callbackShape(t Type) (Type, bool) {
	if !t.IsFunc() || t.IsNullable() || t.IsRestFunc() || len(t.Params()) == 0 {
		return TypeInvalid, false
	}
	ps := t.Params()
	cb := ps[len(ps)-1]
	if !cb.IsFunc() || cb.IsNullable() || cb.IsRestFunc() || cb.Result() != TypeVoid || len(cb.Params()) == 0 {
		return TypeInvalid, false
	}
	cp := cb.Params()
	if !cp[0].IsNullable() || cp[0].NonNull() == TypeNull || !assignable(cp[0].NonNull(), c.errorType()) {
		return TypeInvalid, false
	}
	if len(cp) > 1 && cp[1].IsPromise() {
		return TypeInvalid, false
	}
	return cb, true
}

// promisedResult is the value a callback resolves with.
func promisedResult(cb Type) Type {
	if cp := cb.Params(); len(cp) > 1 {
		return cp[1]
	}
	return TypeVoid
}

// resolvePromisified resolves `$Promisified<F>`.
func (c *checker) resolvePromisified(tn *TypeNode) (Type, error) {
	f, err := c.resolve(tn.Args[0])
	if err != nil {
		return TypeInvalid, err
	}
	cb, ok := c.callbackShape(f)
	if !ok {
		return TypeInvalid, c.errAt(tn.Args[0].Pos, "type %s is not a function whose last parameter is a callback (err: Error | null, value) => void", f)
	}
	ps := f.Params()
	return FuncOf(ps[:len(ps)-1], PromiseOf(promisedResult(cb))), nil
}

func known(at Pos, t Type) *TypeNode { return &TypeNode{Pos: at, Known: t} }

// promisifyCall checks `promisifyOf<F>(f)`: the arrow
//
//	(a0, a1) => promisifyValue<R>((done) => { f(a0, a1, (e, v) => { done(e, v) }) })
//
// with the callback typed exactly as f declares it.
func (c *checker) promisifyCall(call *Call) (Type, error) {
	ft, err := c.resolve(call.TypeArgs[0])
	if err != nil {
		return TypeInvalid, err
	}
	f, isName := call.Args[0].(*Ident)
	cb, ok := c.callbackShape(ft)
	if !isName || !ok {
		return TypeInvalid, c.errAt(call.Pos, "promisifyOf needs a variable and a function type with a callback last, found %s", ft)
	}
	at := call.Pos
	ps, cp := ft.Params(), cb.Params()
	r := promisedResult(cb)
	helper, done := "promisifyVoid", FuncOf([]Type{c.errorType().OrNull()}, TypeVoid)
	var targs []*TypeNode
	if len(cp) > 1 {
		helper, done = "promisifyValue", FuncOf([]Type{c.errorType().OrNull(), r}, TypeVoid)
		targs = []*TypeNode{known(at, r)}
	}
	var outer, inner []Param
	var args, fwd, cbArgs []Expr
	for i, p := range ps[:len(ps)-1] {
		name := "%a" + strconv.Itoa(i)
		outer = append(outer, Param{Pos: at, Name: name, Type: known(at, p)})
		args = append(args, &Ident{Pos: at, Name: name})
	}
	for i, p := range cp {
		if i > 1 {
			inner = append(inner, Param{Pos: at, Name: "%v" + strconv.Itoa(i), Type: known(at, p)})
			continue
		}
		name := "%e"
		if i == 1 {
			name = "%v1"
		}
		inner = append(inner, Param{Pos: at, Name: name, Type: known(at, p)})
		fwd = append(fwd, &Ident{Pos: at, Name: name})
	}
	cbLit := &FuncLit{Pos: at, Fn: &FuncDecl{Pos: at, Name: "%cb", NamePos: at, Arrow: true, Params: inner,
		Result: known(at, TypeVoid),
		Body:   &Block{Pos: at, Stmts: []Stmt{&ExprStmt{Pos: at, Expr: &Call{Pos: at, Callee: &Ident{Pos: at, Name: "%d"}, Args: fwd}}}}}}
	cbArgs = append(args, cbLit)
	start := &FuncLit{Pos: at, Fn: &FuncDecl{Pos: at, Name: "%start", NamePos: at, Arrow: true,
		Params: []Param{{Pos: at, Name: "%d", Type: known(at, done)}}, Result: known(at, TypeVoid),
		Body: &Block{Pos: at, Stmts: []Stmt{&ExprStmt{Pos: at, Expr: &Call{Pos: at, Callee: f, Args: cbArgs}}}}}}
	lit := &FuncLit{Pos: at, Fn: &FuncDecl{Pos: at, Name: "%promisified", NamePos: at, Arrow: true, Params: outer,
		Result:   known(at, PromiseOf(r)),
		ExprBody: &Call{Pos: at, Callee: &Ident{Pos: at, Name: helper}, TypeArgs: targs, Args: []Expr{start}}}}
	t, err := c.expr(lit)
	if err != nil {
		return TypeInvalid, err
	}
	c.info.Desugar[call] = lit
	return t, nil
}

// customPromisify is Node's `util.promisify.custom`: `promisify(X)` of a
// top-level function X whose module also declares `X$promisified` is that
// function. ok is false when the call is not such a call.
func (c *checker) customPromisify(call *Call, g *gfunc) (t Type, ok bool) {
	if g.decl.Name != "promisify" || fileName(g.decl.Pos.File) != "@std/util.tsv" || len(call.Args) != 1 {
		return TypeInvalid, false
	}
	id, isName := call.Args[0].(*Ident)
	if !isName {
		return TypeInvalid, false
	}
	if _, local := c.scope.lookup(id.Name); local {
		return TypeInvalid, false
	}
	fn, isFn := c.funcs[id.Name]
	if !isFn || fn.Native != "" {
		return TypeInvalid, false
	}
	env := c.envs[fn.Pos.File]
	if env == nil {
		return TypeInvalid, false
	}
	alt, has := env.funcs[fn.Name+"$promisified"]
	if !has {
		return TypeInvalid, false
	}
	x := &Ident{Pos: id.Pos, Name: alt.Name}
	idx := c.info.FuncOf[alt]
	t = c.info.Sigs[idx].Func()
	c.info.FuncValues[x] = idx
	c.info.Types[x] = t
	c.info.Desugar[call] = x
	return t, true
}

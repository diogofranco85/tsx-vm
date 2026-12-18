package compiler

import (
	"fmt"

	"github.com/diogofranco85/tsx-vm/vm"
)

// async/await, Promise and timers (stage 12); see spec/concurrency.md and
// spec/types.md section 12.
//
// Promise<T> is a built-in generic type (kind typePromise). Its methods,
// statics and the timer functions are checked here and compile to calls of
// the generic functions of stdlib/promise.tsv, instantiated per shape like
// the array callbacks. That library is also where the checker's "helper"
// functions live: settle, promiseNew and the others below are what the
// library is written with, and they exist only inside it.

// asyncNames make a program import the async prelude; preludeAsync are the
// names the prelude declares, which a program may not redeclare.
var (
	asyncNames = map[string]bool{
		"Promise": true, "AggregateError": true, "PromiseSettledResult": true,
		"PromiseFulfilledResult": true, "PromiseRejectedResult": true,
		"setTimeout": true, "setInterval": true, "clearTimeout": true, "clearInterval": true,
	}
	preludeAsync = map[string]bool{
		"Timeout": true, "AggregateError": true, "PromiseSettledResult": true,
		"PromiseFulfilledResult": true, "PromiseRejectedResult": true,
	}
	timerFuncs = map[string]bool{"setTimeout": true, "setInterval": true, "clearTimeout": true, "clearInterval": true}
)

// bodyResult is the type a function body returns: for an async function the
// T of its Promise<T>.
func bodyResult(fn *FuncDecl, declared Type) Type {
	if fn.Async && declared.IsPromise() {
		return declared.Elem()
	}
	return declared
}

// checkAsyncResult requires an async function to declare a Promise, as
// TypeScript does.
func (c *checker) checkAsyncResult(fn *FuncDecl, result Type) error {
	if fn.Async && (!result.IsPromise() || result.IsNullable()) {
		return c.errAt(fn.Result.Pos, "an async function must return a Promise: declare its return type as 'Promise<%s>', not '%s'",
			result, result)
	}
	return nil
}

// flattened is the type an async function's `return` gives its promise:
// returning a Promise<T> where T is expected fulfills with that promise's T,
// as in JavaScript. A void function cannot return a value either way.
func (c *checker) flattened(got, want Type) Type {
	if c.fn.decl.Async && got.IsPromise() && !got.IsNullable() && want != TypeVoid && !want.IsPromise() {
		return got.Elem()
	}
	return got
}

// inSynthetic reports code of the standard library, in a function or in a
// literal nested inside one.
func (c *checker) inSynthetic() bool {
	for f := c.fn; f != nil; f = f.parent {
		if f.decl.Synthetic {
			return true
		}
	}
	return false
}

// resolvePromise resolves `Promise<T>`. T may be void; it may not be a
// promise, because a promise never holds one.
func (c *checker) resolvePromise(tn *TypeNode) (Type, error) {
	if len(tn.Args) != 1 {
		return TypeInvalid, c.errAt(tn.Pos, "'Promise' expects 1 type argument, found %d; write 'Promise<T>'", len(tn.Args))
	}
	t, err := c.resolve(tn.Args[0])
	if err != nil {
		return TypeInvalid, err
	}
	if t.IsPromise() {
		return TypeInvalid, c.errAt(tn.Args[0].Pos, "a Promise cannot hold a Promise: 'Promise<%s>' is 'Promise<%s>'", t, t.Elem())
	}
	return PromiseOf(t), nil
}

// await checks `await e`. It suspends the running fiber, so anything another
// fiber may change while it waits is no longer known afterwards: refinements
// of mutable globals and of variables some closure assigns are dropped, like
// after any call to user code.
func (c *checker) await(x *AwaitExpr) (Type, error) {
	if !c.fn.decl.Async && !c.fn.decl.GenAsync && c.fn.decl != c.info.Module {
		return TypeInvalid, c.errAt(x.Pos, "'await' is only allowed in an async function or at the top level of the module")
	}
	t, err := c.value(x.Operand, "'await'")
	if err != nil {
		return TypeInvalid, err
	}
	if !t.IsPromise() {
		return TypeInvalid, c.errAt(x.Operand.Position(), "'await' expects a Promise, found %s", t)
	}
	c.invalidateCalls()
	return t.Elem(), nil
}

// stdInst instantiates a function of stdlib/promise.tsv. A function with no
// type parameter of its own is written with an unused `<D>`, because only a
// generic declaration keeps its tokens to be parsed per instance.
func (c *checker) stdInst(name string, targs []Type, display string, at Pos) (int, Signature, error) {
	g, err := c.stdFunc(name)
	if err != nil || g == nil {
		return 0, Signature{}, fmt.Errorf("internal error: no library function %q: %v", name, err)
	}
	return c.instFunc(g, targs, at, display)
}

// callLib records that call is a call of library instance idx.
func (c *checker) callLib(call *Call, operands []Expr, idx int) {
	c.lower(call, &Lowering{Operands: operands, IsCall: true, Func: idx})
	c.invalidateCalls()
}

// promiseMethod checks `p.then(f)`, `p.catch(f)` and `p.finally(f)`.
//
// ponytail: then takes one callback, or two (onFulfilled, onRejected); catch
// returns Promise<T | R> as in TypeScript (a void R becomes null); a callback
// that returns a Promise is awaited.
func (c *checker) promiseMethod(call *Call, m *Member, t Type) (Type, error) {
	name := m.Name
	if name != "then" && name != "catch" && name != "finally" {
		return TypeInvalid, c.noProperty(m, "type "+t.String())
	}
	if name == "then" && len(call.Args) == 2 {
		return c.promiseThenTwo(call, m, t)
	}
	if len(call.Args) != 1 {
		return TypeInvalid, c.errAt(call.Pos, "%q expects 1 argument(s), found %d", name, len(call.Args))
	}
	elem := t.Elem()
	var params []Type
	switch {
	case name == "then" && elem != TypeVoid:
		params = []Type{elem}
	case name == "catch":
		params = []Type{c.errorType()}
	}
	fnType, err := c.callback(call.Args[0], name, params, TypeInvalid)
	if err != nil {
		return TypeInvalid, err
	}
	r, lib, result := fnType.Result(), "", t
	rr := r
	if r.IsPromise() {
		rr = r.Elem()
	}
	suffix := "V"
	if r.IsPromise() {
		suffix = ""
	}
	targs := []Type{elem, fnType}
	switch name {
	case "then":
		lib, result, targs = "promiseThen"+suffix, PromiseOf(rr), []Type{elem, rr, fnType}
	case "catch":
		if elem == TypeNever {
			// Promise.reject(...) is a Promise<never>; a catch makes it a
			// promise of what the callback returns, like T | U in TypeScript.
			// A void callback instantiates the helper on void, which is
			// where the library may return a void value.
			from := elem
			if rr == TypeVoid {
				from = TypeVoid
			}
			lib, result, targs = "promiseCatch"+suffix, PromiseOf(rr), []Type{from, rr, fnType}
			break
		}
		if elem == TypeVoid && rr == TypeVoid {
			lib, targs = "promiseCatch"+suffix, []Type{elem, rr, fnType}
			break
		}
		if elem == TypeVoid {
			// Promise<void> holds null on success.
			lib, result, targs = "promiseCatchOk"+suffix, PromiseOf(UnionOf([]Type{TypeNull, rr})), []Type{elem, UnionOf([]Type{TypeNull, rr}), fnType}
			break
		}
		// Like TypeScript: Promise<T | R>. A void callback contributes null
		// (a Promise<void> holds null), so Promise<string | null>.
		u := UnionOf([]Type{elem, voidToNull(rr)})
		if rr == TypeVoid {
			lib, result, targs = "promiseCatchNull"+suffix, PromiseOf(u), []Type{elem, u, fnType}
			break
		}
		lib, result, targs = "promiseCatch"+suffix, PromiseOf(u), []Type{elem, u, fnType}
	default:
		lib = "promiseFinally" + suffix
	}
	idx, _, err := c.stdInst(lib, targs, fmt.Sprintf("<Promise.%s:%s>", name, fnType), call.Pos)
	if err != nil {
		return TypeInvalid, err
	}
	c.callLib(call, []Expr{m.Object, call.Args[0]}, idx)
	return result, nil
}

// promiseThenTwo checks `p.then(onFulfilled, onRejected)`: Promise<A | B>, A
// and B being what the callbacks return (a promise is awaited, void is null;
// both void keeps Promise<void>). An error thrown by onFulfilled is not
// handled by onRejected, as in JS.
func (c *checker) promiseThenTwo(call *Call, m *Member, t Type) (Type, error) {
	elem := t.Elem()
	var params []Type
	if elem != TypeVoid {
		params = []Type{elem}
	}
	fType, err := c.callback(call.Args[0], "then", params, TypeInvalid)
	if err != nil {
		return TypeInvalid, err
	}
	gType, err := c.callback(call.Args[1], "then", []Type{c.errorType()}, TypeInvalid)
	if err != nil {
		return TypeInvalid, err
	}
	resOf := func(f Type) (Type, bool) {
		if r := f.Result(); r.IsPromise() {
			return r.Elem(), true
		} else {
			return r, false
		}
	}
	a, aP := resOf(fType)
	b, bP := resOf(gType)
	bothVoid := a == TypeVoid && b == TypeVoid
	kind := func(r Type, isP bool) string {
		switch {
		case r == TypeVoid && !bothVoid && isP:
			return "Q"
		case r == TypeVoid && !bothVoid:
			return "N"
		case isP:
			return "P"
		}
		return "V"
	}
	u := TypeVoid
	if !bothVoid {
		u = UnionOf([]Type{voidToNull(a), voidToNull(b)})
	}
	lib := "promiseThen2" + kind(a, aP) + kind(b, bP)
	idx, _, err := c.stdInst(lib, []Type{elem, u, fType, gType}, fmt.Sprintf("<Promise.then:%s,%s>", fType, gType), call.Pos)
	if err != nil {
		return TypeInvalid, err
	}
	c.callLib(call, []Expr{m.Object, call.Args[0], call.Args[1]}, idx)
	return PromiseOf(u), nil
}

// voidToNull is the type a library instance uses where a user's T is void: a
// promise of void holds null, and void cannot be an element or a field.
func voidToNull(t Type) Type {
	if t == TypeVoid {
		return TypeNull
	}
	return t
}

// promiseStatic checks `Promise.resolve`, `reject`, `all`, `allSettled`,
// `race` and `any`.
func (c *checker) promiseStatic(call *Call, m *Member) (Type, error) {
	switch m.Name {
	case "resolve":
		return c.promiseResolveStatic(call)
	case "reject":
		if len(call.Args) != 1 {
			return TypeInvalid, c.errAt(call.Pos, "'Promise.reject' expects 1 argument(s), found %d", len(call.Args))
		}
		if err := c.argument(call.Args[0], c.errorType(), 0, "Promise.reject"); err != nil {
			return TypeInvalid, err
		}
		// Promise.reject<T>(e) is a Promise<T>; without T it is a Promise<never>.
		t := TypeNever
		switch len(call.TypeArgs) {
		case 0:
		case 1:
			var err error
			if t, err = c.resolve(call.TypeArgs[0]); err != nil {
				return TypeInvalid, err
			}
			if t == TypeVoid {
				return TypeInvalid, c.errAt(call.TypeArgs[0].Pos, "'Promise.reject' cannot have type argument void")
			}
		default:
			return TypeInvalid, c.errAt(call.Pos, "'Promise.reject' expects 1 type argument, found %d", len(call.TypeArgs))
		}
		idx, _, err := c.stdInst("promiseRejected", []Type{t}, fmt.Sprintf("<Promise.reject:%s>", t), call.Pos)
		if err != nil {
			return TypeInvalid, err
		}
		c.callLib(call, call.Args, idx)
		return PromiseOf(t), nil
	case "all", "allSettled", "race", "any":
		return c.promiseCombinator(call, m.Name)
	}
	return TypeInvalid, c.noProperty(m, "Promise")
}

func (c *checker) promiseResolveStatic(call *Call) (Type, error) {
	switch len(call.Args) {
	case 0:
		idx, _, err := c.stdInst("promiseResolvedVoid", []Type{TypeNull}, "<Promise.resolve>", call.Pos)
		if err != nil {
			return TypeInvalid, err
		}
		c.callLib(call, nil, idx)
		return PromiseOf(TypeVoid), nil
	case 1:
		got, err := c.expr(call.Args[0])
		if err != nil {
			return TypeInvalid, err
		}
		if got == TypeVoid {
			return TypeInvalid, c.errAt(call.Args[0].Position(), "argument 1 of 'Promise.resolve' is void")
		}
		if got.IsPromise() && !got.IsNullable() {
			// Promise.resolve(p) is p, as in JavaScript.
			c.lower(call, &Lowering{Operands: call.Args})
			return got, nil
		}
		t := inferred(got)
		idx, _, err := c.stdInst("promiseResolved", []Type{t}, fmt.Sprintf("<Promise.resolve:%s>", t), call.Pos)
		if err != nil {
			return TypeInvalid, err
		}
		c.callLib(call, call.Args, idx)
		return PromiseOf(t), nil
	}
	return TypeInvalid, c.errAt(call.Pos, "'Promise.resolve' expects 0 to 1 argument(s), found %d", len(call.Args))
}

// promiseInputs checks the argument of a combinator: an array or a tuple of
// promises, or an array literal of promises, which is a tuple when they
// differ. It returns the element types (the T of each Promise<T>) and
// whether the input is an array of one type.
func (c *checker) promiseInputs(name string, arg Expr) (elems []Type, isArray bool, err error) {
	bad := func(t Type) error {
		return c.errAt(arg.Position(), "'Promise.%s' expects an array or tuple of promises, found %s", name, t)
	}
	if lit, ok := arg.(*ArrayLit); ok {
		var proms []Type
		for _, el := range lit.Elems {
			t, err := c.value(el, "'Promise."+name+"'")
			if err != nil {
				return nil, false, err
			}
			if !t.IsPromise() {
				return nil, false, bad(t)
			}
			proms = append(proms, t)
			elems = append(elems, t.Elem())
		}
		same := true
		for _, p := range proms {
			same = same && p == proms[0]
		}
		switch {
		case len(proms) == 0:
			c.info.Types[arg] = ArrayOf(PromiseOf(TypeNever))
			return []Type{TypeNever}, true, nil
		case same:
			c.info.Types[arg] = ArrayOf(proms[0])
			return elems[:1], true, nil
		}
		c.info.Types[arg] = TupleOf(proms)
		return elems, false, nil
	}
	t, err := c.value(arg, "'Promise."+name+"'")
	if err != nil {
		return nil, false, err
	}
	switch {
	case t.IsArray() && t.Elem().IsPromise() && !t.Elem().IsNullable():
		return []Type{t.Elem().Elem()}, true, nil
	case t.IsTuple():
		for _, e := range t.TupleElems() {
			if !e.IsPromise() || e.IsNullable() {
				return nil, false, bad(t)
			}
			elems = append(elems, e.Elem())
		}
		return elems, false, nil
	}
	return nil, false, bad(t)
}

// settledOf is PromiseSettledResult<t>.
func (c *checker) settledOf(t Type, at Pos) (Type, error) {
	return c.instAlias(c.aliases["PromiseSettledResult"], []Type{voidToNull(t)}, at)
}

// promiseCombinator checks Promise.all, allSettled, race and any. The
// library runs them erased over one element type; the result type, a tuple
// for a tuple input as in TypeScript, is computed here.
//
// ponytail: inputs must be promises, not plain values, and a void element
// becomes null in a tuple or settled result; Promise.all of Promise<void>[]
// is a Promise<void> rather than TypeScript's Promise<void[]>.
func (c *checker) promiseCombinator(call *Call, name string) (Type, error) {
	full := "Promise." + name
	if len(call.Args) != 1 {
		return TypeInvalid, c.errAt(call.Pos, "'%s' expects 1 argument(s), found %d", full, len(call.Args))
	}
	elems, isArray, err := c.promiseInputs(name, call.Args[0])
	if err != nil {
		return TypeInvalid, err
	}
	var result Type
	switch {
	case name == "all" && isArray && elems[0] == TypeVoid:
		result = PromiseOf(TypeVoid)
	case name == "all" && isArray:
		result = PromiseOf(ArrayOf(elems[0]))
	case name == "all":
		result = PromiseOf(TupleOf(mapTypes(elems, voidToNull)))
	case name == "allSettled":
		parts := make([]Type, len(elems))
		for i, e := range elems {
			if parts[i], err = c.settledOf(e, call.Pos); err != nil {
				return TypeInvalid, err
			}
		}
		if isArray {
			result = PromiseOf(ArrayOf(parts[0]))
		} else {
			result = PromiseOf(TupleOf(parts))
		}
	case isArray:
		result = PromiseOf(elems[0])
	default:
		result = PromiseOf(UnionOf(mapTypes(elems, voidToNull)))
	}
	t := TypeNever
	if isArray {
		t = voidToNull(elems[0])
	}
	lib := "promise" + string(name[0]-'a'+'A') + name[1:]
	idx, _, err := c.stdInst(lib, []Type{t}, fmt.Sprintf("<%s:%s>", full, t), call.Pos)
	if err != nil {
		return TypeInvalid, err
	}
	c.callLib(call, call.Args, idx)
	return result, nil
}

func mapTypes(ts []Type, f func(Type) Type) []Type {
	out := make([]Type, len(ts))
	for i, t := range ts {
		out[i] = f(t)
	}
	return out
}

// newPromise checks `new Promise<T>((resolve, reject) => ...)`.
//
// ponytail: the type argument is required (TypeScript can infer it from the
// context), and resolve takes a T, not a T or a promise of it.
func (c *checker) newPromise(x *NewExpr) (Type, error) {
	if len(x.TypeArgs) != 1 {
		return TypeInvalid, c.errAt(x.ClassPos, "cannot infer the type of the Promise; write 'new Promise<T>(...)'")
	}
	t, err := c.resolve(x.TypeArgs[0])
	if err != nil {
		return TypeInvalid, err
	}
	if t.IsPromise() {
		return TypeInvalid, c.errAt(x.TypeArgs[0].Pos, "a Promise cannot hold a Promise: 'Promise<%s>' is 'Promise<%s>'", t, t.Elem())
	}
	if len(x.Args) != 1 {
		return TypeInvalid, c.errAt(x.Pos, "the constructor of 'Promise' expects 1 argument(s), found %d", len(x.Args))
	}
	resolveFn := FuncOf([]Type{t}, TypeVoid)
	lib := "promiseNewT"
	if t == TypeVoid {
		resolveFn, lib = FuncOf(nil, TypeVoid), "promiseNewVoid"
	}
	params := []Type{resolveFn, FuncOf([]Type{c.errorType()}, TypeVoid)}
	fnType, err := c.callback(x.Args[0], "Promise", params, TypeVoid)
	if err != nil {
		return TypeInvalid, err
	}
	targs := []Type{t, fnType}
	if t == TypeVoid {
		targs = []Type{fnType}
	}
	idx, _, err := c.stdInst(lib, targs, fmt.Sprintf("<new Promise<%s>>", t), x.Pos)
	if err != nil {
		return TypeInvalid, err
	}
	c.lower(x, &Lowering{Operands: x.Args, IsCall: true, Func: idx})
	c.invalidateCalls()
	return PromiseOf(t), nil
}

// timerCall checks setTimeout, setInterval, clearTimeout and clearInterval.
func (c *checker) timerCall(call *Call, name string) (Type, error) {
	timeout := c.named["Timeout"]
	if name == "clearTimeout" || name == "clearInterval" {
		if len(call.Args) != 1 {
			return TypeInvalid, c.errAt(call.Pos, "%q expects 1 argument(s), found %d", name, len(call.Args))
		}
		if err := c.argument(call.Args[0], timeout.OrNull(), 0, name); err != nil {
			return TypeInvalid, err
		}
		idx, _, err := c.stdInst("clearTimer", []Type{TypeNull}, "<"+name+">", call.Pos)
		if err != nil {
			return TypeInvalid, err
		}
		c.callLib(call, call.Args, idx)
		return TypeVoid, nil
	}
	if len(call.Args) < 1 || len(call.Args) > 2 {
		return TypeInvalid, c.errAt(call.Pos, "%q expects 1 to 2 argument(s), found %d", name, len(call.Args))
	}
	fnType, err := c.callback(call.Args[0], name, nil, TypeInvalid)
	if err != nil {
		return TypeInvalid, err
	}
	args := call.Args
	if len(args) == 2 {
		if err := c.argument(args[1], TypeNumber, 1, name); err != nil {
			return TypeInvalid, err
		}
	} else {
		args = []Expr{args[0], &NumberLit{Pos: call.Pos}}
	}
	idx, _, err := c.stdInst(name, []Type{fnType}, "<"+name+">", call.Pos)
	if err != nil {
		return TypeInvalid, err
	}
	c.callLib(call, args, idx)
	return timeout, nil
}

// asyncHelpers are the functions stdlib/promise.tsv is written with.
var asyncHelpers = map[string]bool{
	"settle": true, "promiseNew": true, "promiseResolve": true, "promiseReject": true,
	"promiseFailed": true, "promiseReason": true, "promiseValue": true, "promiseForward": true,
	"timerAdd": true, "timerClear": true,
}

// asyncHelper checks a call of one of them. They are the opcodes AWAIT,
// PROMISE_NEW, PROMISE_RESOLVE and PROMISE_REJECT, and the natives of
// stdlib/promise.d.tsv.
func (c *checker) asyncHelper(call *Call, name string) (Type, error) {
	argc := map[string]int{"settle": 1, "promiseNew": 0, "promiseFailed": 1, "promiseReason": 1, "promiseValue": 1,
		"promiseForward": 2, "promiseReject": 2, "timerAdd": 3, "timerClear": 1}
	if n, ok := argc[name]; ok && len(call.Args) != n {
		return TypeInvalid, c.errAt(call.Pos, "internal error: %q takes %d argument(s)", name, n)
	}
	types := make([]Type, len(call.Args))
	if name != "promiseResolve" {
		for i, a := range call.Args {
			t, err := c.expr(a)
			if err != nil {
				return TypeInvalid, err
			}
			types[i] = t
		}
	}
	l := &Lowering{Operands: call.Args}
	var result Type
	switch name {
	case "settle":
		l.Await, result = true, TypeVoid
	case "promiseNew":
		if len(call.TypeArgs) != 1 {
			return TypeInvalid, c.errAt(call.Pos, "internal error: promiseNew needs a type argument")
		}
		t, err := c.resolve(call.TypeArgs[0])
		if err != nil {
			return TypeInvalid, err
		}
		l.Ops, result = []vm.Opcode{vm.OpPromiseNew}, PromiseOf(t)
	case "promiseResolve":
		if len(call.Args) < 1 || len(call.Args) > 2 {
			return TypeInvalid, c.errAt(call.Pos, "internal error: promiseResolve takes 1 or 2 arguments")
		}
		pt, err := c.expr(call.Args[0])
		if err != nil {
			return TypeInvalid, err
		}
		if len(call.Args) == 1 {
			l.Operands = append(l.Operands, &NullLit{Pos: call.Pos})
		} else if err := c.argument(call.Args[1], pt.Elem(), 1, name); err != nil {
			return TypeInvalid, err
		}
		l.Ops, result = []vm.Opcode{vm.OpPromiseResolve}, TypeVoid
	case "promiseReject":
		l.Ops, result = []vm.Opcode{vm.OpPromiseReject}, TypeVoid
	case "promiseFailed":
		l.Native, result = "Promise.failed", TypeBool
	case "promiseReason":
		l.Native, result = "Promise.reason", c.errorType()
	case "promiseValue":
		result = types[0].Elem()
		if result == TypeVoid {
			l.Ops = []vm.Opcode{vm.OpPop}
		} else {
			l.Native = "Promise.value"
		}
	case "promiseForward":
		l.Native, result = "Promise.forward", TypeVoid
	case "timerAdd":
		l.Native, result = "Timer.add", TypeNumber
	case "timerClear":
		l.Native, result = "Timer.clear", TypeVoid
	}
	c.lower(call, l)
	return result, nil
}

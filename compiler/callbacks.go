package compiler

import (
	"fmt"
	"strings"
)

// Array methods that take a callback compile to a call of a helper function
// synthesized in bytecode, one per method, callback type and arity, shared by
// every call site with that shape. A native cannot run them: it would have to
// call back into the interpreter, which must stay non-recursive. A helper
// rather than an inline loop at each call site keeps call sites small, gives
// sort one merge sort per element type, and shows up as its own frame in a
// stack trace.
//
// ponytail: the helpers are TSX-VM source templates instantiated per type by
// text substitution. Once generics exist they move to stdlib/*.tsv as
// ordinary generic functions, and this file goes away.

// callbackMethods lists, per method, the parameters its callback may take
// and the helper's body. In a body, T is the element type, U the callback's
// result (map) or its element (flatMap), A the accumulator, F the callback
// type and ARGS the callback's arguments, cut to the callback's arity.
var callbackMethods = map[string]cbMethod{
	"forEach": {args: "v, i, xs", result: "void", body: `
		for (let i = 0; i < n && i < xs.length; i++) { const v = xs[i]; f(ARGS) }`},
	"map": {args: "v, i, xs", result: "U[]", body: `
		const out: U[] = []
		for (let i = 0; i < n && i < xs.length; i++) { const v = xs[i]; out.push(f(ARGS)) }
		return out`},
	"flatMap": {args: "v, i, xs", result: "U[]", body: `
		const out: U[] = []
		for (let i = 0; i < n && i < xs.length; i++) { const v = xs[i]; for (const y of f(ARGS)) { out.push(y) } }
		return out`},
	"filter": {args: "v, i, xs", result: "T[]", body: `
		const out: T[] = []
		for (let i = 0; i < n && i < xs.length; i++) { const v = xs[i]; if (f(ARGS)) { out.push(v) } }
		return out`},
	"find": {args: "v, i, xs", result: "T | null", body: `
		for (let i = 0; i < n && i < xs.length; i++) { const v = xs[i]; if (f(ARGS)) { return v } }
		return null`},
	"findIndex": {args: "v, i, xs", result: "number", body: `
		for (let i = 0; i < n && i < xs.length; i++) { const v = xs[i]; if (f(ARGS)) { return i } }
		return -1`},
	"findLast": {args: "v, i, xs", result: "T | null", body: `
		for (let i = n - 1; i >= 0; i--) { if (i < xs.length) { const v = xs[i]; if (f(ARGS)) { return v } } }
		return null`},
	"findLastIndex": {args: "v, i, xs", result: "number", body: `
		for (let i = n - 1; i >= 0; i--) { if (i < xs.length) { const v = xs[i]; if (f(ARGS)) { return i } } }
		return -1`},
	"some": {args: "v, i, xs", result: "boolean", body: `
		for (let i = 0; i < n && i < xs.length; i++) { const v = xs[i]; if (f(ARGS)) { return true } }
		return false`},
	"every": {args: "v, i, xs", result: "boolean", body: `
		for (let i = 0; i < n && i < xs.length; i++) { const v = xs[i]; if (!f(ARGS)) { return false } }
		return true`},
	"reduce": {args: "acc, v, i, xs", result: "A", seeded: true, body: `
		let acc: A = SEED
		for (let i = START; i < n && i < xs.length; i++) { const v = xs[i]; acc = f(ARGS) }
		return acc`},
	"reduceRight": {args: "acc, v, i, xs", result: "A", seeded: true, body: `
		let acc: A = SEED
		for (let i = START; i >= 0; i--) { if (i < xs.length) { const v = xs[i]; acc = f(ARGS) } }
		return acc`},
	// A bottom-up merge sort: stable and O(n log n). The left run wins
	// unless the comparator says it is strictly greater, so equal keys keep
	// their order and a NaN result counts as equal, as in JavaScript.
	"sort": {args: "a, b", result: "T[]", body: `
		if (n < 2) { return xs }
		let src: T[] = xs.slice()
		let dst: T[] = xs.slice()
		for (let width = 1; width < n; width *= 2) {
			for (let lo = 0; lo < n; lo += 2 * width) {
				const mid = Math.min(lo + width, n)
				const hi = Math.min(lo + 2 * width, n)
				let i = lo
				let j = mid
				for (let k = lo; k < hi; k++) {
					let left = i < mid
					if (left && j < hi) { const a = src[i]; const b = src[j]; left = !(f(ARGS) > 0) }
					if (left) { dst[k] = src[i]; i++ } else { dst[k] = src[j]; j++ }
				}
			}
			const t = src
			src = dst
			dst = t
		}
		for (let k = 0; k < n; k++) { xs[k] = src[k] }
		return xs`},
}

type cbMethod struct {
	args   string // the callback's parameters, in order
	result string // the helper's result type
	body   string
	seeded bool // reduce: an optional initial value follows the callback
}

// helperNatives are callable by bare name from a helper only: they pick
// reduce's seed when no initial value is given, trapping on an empty array.
var helperNatives = map[string]libFunc{
	"reduceFirst": fn("Array.reduce", typeElem, typeSelf),
	"reduceLast":  fn("Array.reduceRight", typeElem, typeSelf),
}

// callbackMethod checks `xs.m(callback, init?)` and lowers it to a CALL of
// the helper for this shape.
func (c *checker) callbackMethod(call *Call, m *Member, self Type, cb cbMethod) (Type, error) {
	name := m.Name
	maxArgs := 1
	if cb.seeded {
		maxArgs = 2
	}
	if len(call.Args) < 1 || len(call.Args) > maxArgs {
		want := "1"
		if cb.seeded {
			want = "1 to 2"
		}
		return TypeInvalid, c.errAt(call.Pos, "%q expects %s argument(s), found %d", name, want, len(call.Args))
	}
	elem := self.Elem()

	// The accumulator: the initial value's type, or the element type.
	acc := elem
	seeded := len(call.Args) == 2
	if seeded {
		t, err := c.expr(call.Args[1])
		if err != nil {
			return TypeInvalid, err
		}
		if t == TypeVoid || t == TypeNull {
			return TypeInvalid, c.errAt(call.Args[1].Position(),
				"cannot infer the accumulator type of %q from %s; annotate the initial value", name, t)
		}
		acc = t
	}

	all := map[string]Type{"v": elem, "i": TypeNumber, "xs": self, "acc": acc, "a": elem, "b": elem}
	names := strings.Split(cb.args, ", ")
	params := make([]Type, len(names))
	for i, n := range names {
		params[i] = all[n]
	}
	want := map[string]Type{"void": TypeVoid, "T[]": TypeBool, "T | null": TypeBool, "number": TypeBool,
		"boolean": TypeBool, "A": acc, "U[]": TypeInvalid}[cb.result]
	if name == "sort" {
		want = TypeNumber
	}

	fnType, err := c.callback(call.Args[0], name, params, want)
	if err != nil {
		return TypeInvalid, err
	}
	got := fnType.Result()
	result := map[string]Type{"void": TypeVoid, "T[]": self, "T | null": elem.OrNull(), "number": TypeNumber,
		"boolean": TypeBool, "A": acc, "U[]": ArrayOf(got)}[cb.result]
	switch {
	case name == "map" && got == TypeVoid:
		return TypeInvalid, c.errAt(call.Args[0].Position(), "the callback of 'map' must return a value")
	case name == "flatMap" && !got.IsArray():
		return TypeInvalid, c.errAt(call.Args[0].Position(),
			"the callback of 'flatMap' must return an array, found %s", got)
	case name == "flatMap":
		result = got
	case name == "forEach":
		// Like JavaScript, forEach ignores whatever the callback returns.
	case want != TypeInvalid && got != want:
		return TypeInvalid, c.errAt(call.Args[0].Position(),
			"the callback of %q must return %s, found %s", name, want, got)
	}

	idx, err := c.helper(name, cb, self, fnType, acc, seeded)
	if err != nil {
		return TypeInvalid, err
	}
	l := &Lowering{Operands: append([]Expr{m.Object}, call.Args...), IsCall: true, Func: idx}
	c.lower(call, l)
	c.invalidateCalls()
	return result, nil
}

// callback checks a callback argument against the parameters the method
// passes. It may take any prefix of them, as in JavaScript, and its result
// should be want (TypeInvalid: inferred). It returns the callback's type.
func (c *checker) callback(arg Expr, method string, params []Type, want Type) (Type, error) {
	if lit, ok := arg.(*FuncLit); ok {
		n := len(lit.Fn.Params)
		if n > len(params) {
			return TypeInvalid, c.errAt(arg.Position(), "the callback of %q takes at most %d parameter(s), found %d",
				method, len(params), n)
		}
		t, err := c.expect(arg, FuncOf(params[:n], want))
		if err != nil {
			return TypeInvalid, err
		}
		if !sameTypes(t.Params(), params[:n]) {
			return TypeInvalid, c.errAt(arg.Position(), "argument 1 of %q expects %s, found %s",
				method, FuncOf(params[:n], t.Result()), t)
		}
		return t, nil
	}
	t, err := c.expr(arg)
	if err != nil {
		return TypeInvalid, err
	}
	if t.IsFunc() && len(t.Params()) <= len(params) && sameTypes(t.Params(), params[:len(t.Params())]) {
		return t, nil
	}
	parts := make([]string, len(params))
	for i, p := range params {
		parts[i] = p.String()
	}
	return TypeInvalid, c.errAt(arg.Position(),
		"argument 1 of %q must be a function taking up to (%s), found %s", method, strings.Join(parts, ", "), t)
}

func sameTypes(a, b []Type) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// helper returns the function table index of the helper for this shape,
// synthesizing and checking it on first use.
func (c *checker) helper(method string, cb cbMethod, self, fnType, acc Type, seeded bool) (int, error) {
	name := fmt.Sprintf("<Array.%s:%s>", method, fnType)
	if seeded {
		name = fmt.Sprintf("<Array.%s:%s, %s>", method, fnType, acc)
	}
	if idx, ok := c.helpers[name]; ok {
		return idx, nil
	}
	args := strings.Split(cb.args, ", ")[:len(fnType.Params())]
	body := strings.ReplaceAll(cb.body, "ARGS", strings.Join(args, ", "))
	params := "xs: T[], f: F"
	if seeded {
		params += ", init: A"
		body = strings.NewReplacer("SEED", "init", "START", startIndex(method, true)).Replace(body)
	} else {
		seed := map[string]string{"reduce": "reduceFirst(xs)", "reduceRight": "reduceLast(xs)"}[method]
		body = strings.NewReplacer("SEED", seed, "START", startIndex(method, false)).Replace(body)
	}
	src := fmt.Sprintf("function h(%s): %s {\nconst n = xs.length\n%s\n}", params, cb.result, body)
	f, err := Parse(src, name)
	if err != nil {
		return 0, fmt.Errorf("internal error: helper %s: %w", name, err)
	}
	fn := f.Funcs[0]
	fn.Name, fn.Synthetic = name, true
	u := TypeInvalid
	if fnType.Result().IsArray() {
		u = fnType.Result().Elem()
	}
	if method == "map" {
		u = fnType.Result()
	}
	bind := map[string]Type{"T": self.Elem(), "U": u, "A": acc, "F": fnType}
	walkTypes(fn, func(n *TypeNode) {
		if t, ok := bind[n.Name]; ok {
			n.Known = t
		}
	})
	sig, err := c.signature(fn)
	if err != nil {
		return 0, err
	}
	idx := c.register(fn, sig)
	c.helpers[name] = idx

	outerFn, outerScope := c.fn, c.scope
	defer func() { c.fn, c.scope = outerFn, outerScope }()
	// A fresh scope with no parent: nothing the user declares is visible,
	// so a user variable called Math cannot change the helper.
	c.fn = &fnState{decl: fn, result: sig.Result, upIndex: map[*symbol]int{}, hint: TypeInvalid}
	c.scope = newScope(nil)
	c.scope.fn = c.fn
	if err := c.body(fn, sig); err != nil {
		return 0, fmt.Errorf("internal error: helper %s: %w", name, err)
	}
	return idx, nil
}

// startIndex is where reduce's loop starts: after the seed element unless
// an initial value was given.
func startIndex(method string, seeded bool) string {
	switch {
	case method == "reduce" && seeded:
		return "0"
	case method == "reduce":
		return "1"
	case seeded:
		return "n - 1"
	}
	return "n - 2"
}

// walkTypes calls f on every type annotation in fn, nested ones included.
func walkTypes(fn *FuncDecl, f func(*TypeNode)) {
	var visit func(n *TypeNode)
	visit = func(n *TypeNode) {
		if n == nil {
			return
		}
		f(n)
		visit(n.Elem)
		visit(n.Result)
		for _, m := range n.Members {
			visit(m)
		}
		for _, p := range n.Params {
			visit(p)
		}
	}
	for _, p := range fn.Params {
		visit(p.Type)
	}
	visit(fn.Result)
	var stmts func(n Node)
	stmts = func(n Node) {
		if d, ok := n.(*VarDecl); ok {
			visit(d.Declared)
		}
		for _, ch := range children(n) {
			stmts(ch)
		}
	}
	stmts(fn.Body)
}

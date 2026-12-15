package compiler

import (
	"fmt"
	"strings"
)

// Array methods that take a callback compile to a call of a generic function
// of stdlib/array.tsv, written in TSX-VM and instantiated per element type
// and callback type, shared by every call site with that shape. A native
// cannot run them: it would have to call back into the interpreter, which
// must stay non-recursive. The instance shows up as its own frame in a
// stack trace, named `<Array.method:callback type>`.

// callbackMethods lists, per method, the parameters its callback may take
// and the type the callback returns.
var callbackMethods = map[string]cbMethod{
	"forEach":       {args: "v, i, xs", result: "void"},
	"map":           {args: "v, i, xs", result: "U[]"},
	"flatMap":       {args: "v, i, xs", result: "U[]"},
	"filter":        {args: "v, i, xs", result: "T[]"},
	"find":          {args: "v, i, xs", result: "T | null"},
	"findIndex":     {args: "v, i, xs", result: "number"},
	"findLast":      {args: "v, i, xs", result: "T | null"},
	"findLastIndex": {args: "v, i, xs", result: "number"},
	"some":          {args: "v, i, xs", result: "boolean"},
	"every":         {args: "v, i, xs", result: "boolean"},
	"reduce":        {args: "acc, v, i, xs", result: "A", seeded: true},
	"reduceRight":   {args: "acc, v, i, xs", result: "A", seeded: true},
	"sort":          {args: "a, b", result: "T[]"},
}

type cbMethod struct {
	args   string // the callback's parameters, in order
	result string // the callback's result type, in the shorthand above
	seeded bool   // reduce: an optional initial value follows the callback
}

// helperNatives are callable by bare name from the standard library only:
// they pick reduce's seed when no initial value is given, trapping on an
// empty array.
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

	idx, err := c.helper(name, cb, self, fnType, acc, seeded, call.Pos)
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
	if t.IsFunc() && !t.IsRestFunc() && len(t.Params()) <= len(params) && sameTypes(t.Params(), params[:len(t.Params())]) {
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

// helper returns the function table index of the instance of the library
// function for this shape, instantiating it on first use.
func (c *checker) helper(method string, cb cbMethod, self, fnType, acc Type, seeded bool, at Pos) (int, error) {
	lib := method
	var targs []Type
	elem := self.Elem()
	switch {
	case method == "map" || method == "flatMap":
		u := fnType.Result()
		if method == "flatMap" {
			u = u.Elem()
		}
		targs = []Type{elem, u, fnType}
	case cb.seeded && seeded:
		targs = []Type{elem, acc, fnType}
	case cb.seeded:
		lib += "NoSeed"
		targs = []Type{elem, fnType}
	default:
		targs = []Type{elem, fnType}
	}
	g, err := c.stdFunc(lib)
	if err != nil || g == nil {
		return 0, fmt.Errorf("internal error: no library function %q: %v", lib, err)
	}
	name := fmt.Sprintf("<Array.%s:%s>", method, fnType)
	if seeded {
		name = fmt.Sprintf("<Array.%s:%s, %s>", method, fnType, acc)
	}
	idx, _, err := c.instFunc(g, targs, at, name)
	return idx, err
}

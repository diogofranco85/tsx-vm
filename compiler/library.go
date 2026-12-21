package compiler

import (
	"fmt"
	"math"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Placeholder types in library signatures, substituted per receiver: T is
// the receiver's element type, T[] the receiver itself, printable any
// non-void value. They never reach a checked expression, and their kind
// bytes are no real type's kind.
const (
	typeElem Type = 0xf0 + iota
	typeSelf
	typePrintable
	// typeOpaque is `$any`, the parameter type of a standard-library native
	// that takes a value of any type (the hash primitive behind Map).
	typeOpaque
)

// A program never sees `$any`: it only shows up when user code reaches a
// library-internal entry point, so its name says that.
func init() { typeNames[typeOpaque] = "a library-internal value" }

// libFunc is a standard-library function or method as the checker sees it.
// It compiles to CALL_NATIVE native, or to ops when native is empty. For a
// method the receiver is the first operand and is not listed in params.
type libFunc struct {
	native   string
	ops      []vm.Opcode
	params   []Type
	optional int  // trailing params that may be omitted
	variadic bool // any number of params[0]-typed arguments
	minArgs  int  // for variadic functions
	result   Type
}

// Lowering is how a library call, property or constant compiles: evaluate
// Operands in order, then emit CALL_NATIVE Native with len(Operands)
// arguments, CALL Func when IsCall, or Ops. IsConst pushes the number Const
// instead.
type Lowering struct {
	Operands []Expr
	Native   string
	Ops      []vm.Opcode
	IsConst  bool
	Const    float64
	IsCall   bool
	Func     int
	// Await emits AWAIT in settle mode after the operands (the library's
	// `settle`). Async marks a native that returns a Promise.
	Await bool
	Async bool
	// Resume emits GEN_RESUME with mode ResumeMode after the operands.
	Resume     bool
	ResumeMode byte
	// Lit is an enum member, a constant of this literal type. Schema is the
	// type JSON.parse<T> validates against: codegen appends its descriptor.
	Lit    Type
	Schema Type
	// Rows makes Schema a database row descriptor (rowSchema<T>()).
	Rows bool
	// Write makes it the descriptor toJson writes by (private fields left out).
	Write bool
	// CastTo makes the lowered `cast<C>(x)` of a class a checked CAST, so the
	// verifier sees a typed result and a wrong class traps instead of lying.
	CastTo Type
}

func fn(native string, result Type, params ...Type) libFunc {
	return libFunc{native: native, params: params, result: result}
}

func opt(f libFunc, n int) libFunc { f.optional = n; return f }

func variadic(native string, result, param Type, minArgs int) libFunc {
	return libFunc{native: native, params: []Type{param}, variadic: true, minArgs: minArgs, result: result}
}

var (
	num, str, boolean = TypeNumber, TypeString, TypeBool
	strArray          = ArrayOf(TypeString)
)

// namespaces are the global objects whose members are functions and
// constants. A variable of the same name shadows the namespace.
var namespaces = map[string]map[string]libFunc{
	"console": {
		"log":   variadic("console.log", TypeVoid, typePrintable, 1),
		"error": variadic("console.error", TypeVoid, typePrintable, 1),
		"warn":  variadic("console.warn", TypeVoid, typePrintable, 1),
	},
	"Math": mathFuncs(),
	"String": {
		"fromCharCode":  variadic("String.fromCharCode", str, num, 0),
		"fromCodePoint": variadic("String.fromCodePoint", str, num, 0),
	},
	"Number": {
		"parseInt":      opt(fn("Number.parseInt", num, str, num), 1),
		"parseFloat":    fn("Number.parseFloat", num, str),
		"isNaN":         fn("Number.isNaN", boolean, num),
		"isFinite":      fn("Number.isFinite", boolean, num),
		"isInteger":     fn("Number.isInteger", boolean, num),
		"isSafeInteger": fn("Number.isSafeInteger", boolean, num),
	},
}

func mathFuncs() map[string]libFunc {
	out := map[string]libFunc{
		"atan2":  fn("Math.atan2", num, num, num),
		"pow":    fn("Math.pow", num, num, num),
		"random": fn("Math.random", num),
	}
	for _, name := range []string{"abs", "floor", "ceil", "round", "trunc", "sign", "sqrt", "cbrt",
		"exp", "log", "log2", "log10", "sin", "cos", "tan", "asin", "acos", "atan"} {
		out[name] = fn("Math."+name, num, num)
	}
	for _, name := range []string{"hypot", "min", "max"} {
		out[name] = variadic("Math."+name, num, num, 0)
	}
	return out
}

// namespaceConsts are the numeric constants, compiled to PUSH_CONST.
var namespaceConsts = map[string]map[string]float64{
	"Math": {
		"PI": math.Pi, "E": math.E, "LN2": math.Ln2, "LN10": math.Ln10,
		"LOG2E": math.Log2E, "LOG10E": math.Log10E, "SQRT2": math.Sqrt2, "SQRT1_2": math.Sqrt2 / 2,
	},
	"Number": {
		"MAX_SAFE_INTEGER": 1<<53 - 1, "MIN_SAFE_INTEGER": -(1<<53 - 1),
		"MAX_VALUE": math.MaxFloat64, "MIN_VALUE": 5e-324, "EPSILON": 0x1p-52,
		"POSITIVE_INFINITY": math.Inf(1), "NEGATIVE_INFINITY": math.Inf(-1), "NaN": math.NaN(),
	},
}

// globalFuncs are the library functions called by bare name.
var globalFuncs = map[string]libFunc{
	"parseInt":   namespaces["Number"]["parseInt"],
	"parseFloat": namespaces["Number"]["parseFloat"],
	"isNaN":      namespaces["Number"]["isNaN"],
	"isFinite":   namespaces["Number"]["isFinite"],

	"encodeURIComponent": fn("URI.encodeComponent", str, str),
	"encodeURI":          fn("URI.encode", str, str),
	"decodeURIComponent": fn("URI.decodeComponent", str, str),
	"decodeURI":          fn("URI.decode", str, str),
}

// conversions are the global conversion functions; see checker.conversion.
var conversions = map[string]bool{"Number": true, "String": true, "BigInt": true, "i32": true, "i64": true}

// globalConsts are NaN and Infinity.
var globalConsts = map[string]float64{"NaN": math.NaN(), "Infinity": math.Inf(1)}

// isGlobalName reports a library name a user function may not take.
func isGlobalName(name string) bool {
	_, f := globalFuncs[name]
	_, ns := namespaces[name]
	_, k := globalConsts[name]
	return f || ns || k || conversions[name] || timerFuncs[name]
}

var stringMethods = map[string]libFunc{
	"at":          fn("String.at", str.OrNull(), num),
	"charAt":      fn("String.charAt", str, num),
	"charCodeAt":  fn("String.charCodeAt", num, num),
	"codePointAt": fn("String.codePointAt", num.OrNull(), num),
	"indexOf":     opt(fn("String.indexOf", num, str, num), 1),
	"lastIndexOf": opt(fn("String.lastIndexOf", num, str, num), 1),
	"includes":    opt(fn("String.includes", boolean, str, num), 1),
	"startsWith":  opt(fn("String.startsWith", boolean, str, num), 1),
	"endsWith":    opt(fn("String.endsWith", boolean, str, num), 1),
	"slice":       opt(fn("String.slice", str, num, num), 1),
	"substring":   opt(fn("String.substring", str, num, num), 1),
	"toUpperCase": fn("String.toUpperCase", str),
	"toLowerCase": fn("String.toLowerCase", str),
	"normalize":   opt(fn("String.normalize", str, str), 1),
	"trim":        fn("String.trim", str),
	"trimStart":   fn("String.trimStart", str),
	"trimEnd":     fn("String.trimEnd", str),
	"repeat":      fn("String.repeat", str, num),
	"padStart":    opt(fn("String.padStart", str, num, str), 1),
	"padEnd":      opt(fn("String.padEnd", str, num, str), 1),
	"split":       opt(fn("String.split", strArray, str), 1),
	"codePoints":  fn("String.codePoints", strArray),
	"replace":     fn("String.replace", str, str, str),
	"replaceAll":  fn("String.replaceAll", str, str, str),
}

var arrayMethods = map[string]libFunc{
	"push":        {ops: []vm.Opcode{vm.OpArrayPush}, params: []Type{typeElem}, result: num},
	"pop":         fn("Array.pop", typeElem.OrNull()),
	"shift":       fn("Array.shift", typeElem.OrNull()),
	"unshift":     fn("Array.unshift", num, typeElem),
	"at":          fn("Array.at", typeElem.OrNull(), num),
	"slice":       opt(fn("Array.slice", typeSelf, num, num), 2),
	"concat":      fn("Array.concat", typeSelf, typeSelf),
	"indexOf":     fn("Array.indexOf", num, typeElem),
	"lastIndexOf": fn("Array.lastIndexOf", num, typeElem),
	"includes":    fn("Array.includes", boolean, typeElem),
	"join":        opt(fn("Array.join", str, str), 1),
	"reverse":     fn("Array.reverse", typeSelf),
	"fill":        fn("Array.fill", typeSelf, typeElem),
	// JS Array.prototype.toString is join(",").
	"toString": fn("Array.join", str),
}

// subst replaces the placeholders in a signature type for receiver self.
func subst(t, self Type) Type {
	switch t.NonNull() {
	case typeElem:
		if t.IsNullable() {
			return self.Elem().OrNull()
		}
		return self.Elem()
	case typeSelf:
		if self.IsReadonlyArray() {
			return ArrayOf(self.Elem()) // slice and concat copy into a fresh, writable array
		}
		return self
	}
	return t
}

// lower records how e compiles.
func (c *checker) lower(e Expr, l *Lowering) { c.info.Lowered[e] = l }

// namespaceOf resolves `Math` in `Math.max(...)`, unless a variable shadows it.
func (c *checker) namespaceOf(e Expr) (string, bool) {
	id, ok := e.(*Ident)
	if !ok {
		return "", false
	}
	if _, isVar := c.scope.lookup(id.Name); isVar {
		return "", false
	}
	if _, isModNS := c.env.namespaces[id.Name]; isModNS {
		return "", false
	}
	_, isNS := namespaces[id.Name]
	return id.Name, isNS
}

// libCall checks the arguments of a library function and records its
// lowering. recv is the receiver of a method (nil otherwise) and self its
// type, used to substitute the signature's placeholders.
func (c *checker) libCall(call *Call, name string, f libFunc, recv Expr, self Type) (Type, error) {
	n := len(call.Args)
	if sp, ok := spreadArg(call); ok && (name == "String.fromCharCode" || name == "String.fromCodePoint") {
		// ponytail: only these two take `...xs`; Math.max(...xs) needs the
		// same array form of its native.
		t, err := c.expect(sp.Operand, ArrayOf(num))
		if err != nil {
			return TypeInvalid, err
		}
		if !c.assignableTo(t, ArrayOf(num)) {
			return TypeInvalid, c.errAt(sp.Pos, "argument 1 of %q expects number[], found %s", name, t)
		}
		c.lower(call, &Lowering{Native: f.native + "Array", Operands: []Expr{sp.Operand}})
		return f.result, nil
	}
	switch {
	case f.variadic && n < f.minArgs:
		return TypeInvalid, c.errAt(call.Pos, "%q expects at least one argument", name)
	case !f.variadic && (n < len(f.params)-f.optional || n > len(f.params)):
		want := fmt.Sprint(len(f.params))
		if f.optional > 0 {
			want = fmt.Sprintf("%d to %d", len(f.params)-f.optional, len(f.params))
		}
		return TypeInvalid, c.errAt(call.Pos, "%q expects %s argument(s), found %d", name, want, n)
	case n > math.MaxUint8-1:
		return TypeInvalid, c.errAt(call.Pos, "%q accepts at most %d arguments", name, math.MaxUint8-1)
	}
	l := &Lowering{Native: f.native, Ops: f.ops}
	if recv != nil {
		l.Operands = append(l.Operands, recv)
	}
	for i, arg := range call.Args {
		want := f.params[0]
		if !f.variadic {
			want = subst(f.params[i], self)
		}
		if want == typePrintable {
			got, err := c.expr(arg)
			if err != nil {
				return TypeInvalid, err
			}
			if got == TypeVoid {
				return TypeInvalid, c.errAt(arg.Position(), "argument %d of %q is void and cannot be printed", i+1, name)
			}
		} else if err := c.argument(arg, want, i, name); err != nil {
			return TypeInvalid, err
		}
		l.Operands = append(l.Operands, arg)
	}
	c.lower(call, l)
	return subst(f.result, self), nil
}

// argument checks one argument against its parameter type.
func (c *checker) argument(arg Expr, want Type, i int, name string) error {
	got, err := c.expect(arg, want)
	if err != nil {
		return err
	}
	if !c.assignableTo(got, want) {
		return c.errAt(arg.Position(), "argument %d of %q expects %s, found %s", i+1, name, want, got)
	}
	return nil
}

// memberCall checks `obj.name(args)`: a namespace function or a method.
func (c *checker) memberCall(call *Call, m *Member) (Type, error) {
	if id, ok := m.Object.(*Ident); ok && id.Name == "JSON" && !m.Optional {
		if _, isVar := c.scope.lookup("JSON"); !isVar {
			if _, has := c.aliases["JsonValue"]; has {
				return c.jsonCall(call, m)
			}
		}
	}
	if id, ok := m.Object.(*Ident); ok && id.Name == "Promise" && !m.Optional {
		if _, isVar := c.scope.lookup("Promise"); !isVar {
			return c.promiseStatic(call, m)
		}
	}
	if ns, ok := c.namespaceOf(m.Object); ok && !m.Optional {
		f, ok := namespaces[ns][m.Name]
		if !ok {
			return TypeInvalid, c.noProperty(m, ns)
		}
		return c.libCall(call, ns+"."+m.Name, f, nil, TypeInvalid)
	}
	if k, ok := c.classOf(m.Object); ok && !m.Optional {
		return c.staticCall(call, m, k)
	}
	if d, ok := c.genericClassOf(m.Object); ok && !m.Optional {
		return c.genericStaticCall(call, m, d)
	}
	if e, ok := c.enumOf(m.Object); ok && !m.Optional {
		if e.variants != nil {
			return c.variantCall(call, m, e)
		}
		return TypeInvalid, c.errAt(m.NamePos, "enum %q has no methods", e.name)
	}
	if m.Optional {
		if _, ok := c.namespaceOf(m.Object); ok {
			return TypeInvalid, c.errAt(m.Pos, "a namespace is never null; use '.' instead")
		}
	}
	t, err := c.receiver(m.Object, m.Optional, m.Pos, "calling '"+m.Name+"'")
	if err != nil {
		return TypeInvalid, err
	}
	if rt, done, err := c.extensionCall(call, m, t); done {
		return rt, err
	}
	switch {
	case t.isObjectish() || t.IsUnion():
		if m.Name == "forEach" {
			if coll := c.stdCollection(t); coll == "Map" || coll == "Set" {
				return c.collectionForEach(call, m, t, coll)
			}
		}
		return c.objectMethodCall(call, m, t)
	case t.IsArray():
		return c.arrayMethod(call, m, t)
	case t.IsPromise():
		return c.promiseMethod(call, m, t)
	case t == TypeString:
		if m.Name == "toString" {
			return c.noArgs(call, m, t, &Lowering{Operands: []Expr{m.Object}})
		}
		if f, ok := stringMethods[m.Name]; ok {
			return c.libCall(call, m.Name, f, m.Object, t)
		}
	case m.Name == "toString" && t != TypeVoid && t != TypeNull && !t.IsFunc():
		return c.noArgs(call, m, TypeString, &Lowering{Operands: []Expr{m.Object}, Ops: []vm.Opcode{vm.OpToStr}})
	case m.Name == "toFixed" && t == TypeNumber:
		return c.libCall(call, m.Name, opt(fn("Number.toFixed", str, num), 1), m.Object, t)
	}
	if m.Name == "length" {
		return TypeInvalid, c.errAt(m.NamePos, "property 'length' of %s is not a method", t)
	}
	return TypeInvalid, c.noProperty(m, "type "+t.String())
}

// noArgs records a zero-argument method that compiles to l.
func (c *checker) noArgs(call *Call, m *Member, result Type, l *Lowering) (Type, error) {
	if len(call.Args) != 0 {
		return TypeInvalid, c.errAt(call.Pos, "%q expects 0 argument(s), found %d", m.Name, len(call.Args))
	}
	c.lower(call, l)
	return result, nil
}

func (c *checker) arrayMethod(call *Call, m *Member, t Type) (Type, error) {
	if t.IsReadonlyArray() && mutators[m.Name] {
		return TypeInvalid, c.errAt(m.NamePos, "cannot call '%s' on %s: it would change a readonly array; copy it first with 'slice()'", m.Name, t)
	}
	if cb, ok := callbackMethods[m.Name]; ok && (m.Name != "sort" || len(call.Args) > 0) {
		return c.callbackMethod(call, m, t, cb)
	}
	if m.Name == "sort" {
		native := map[Type]string{TypeNumber: "Array.sortNumbers", TypeString: "Array.sortStrings"}[t.Elem()]
		if native == "" {
			return TypeInvalid, c.errAt(m.NamePos,
				"'sort' without a comparator needs number[] or string[], found %s; pass a comparator", t)
		}
		return c.libCall(call, m.Name, fn(native, typeSelf), m.Object, t)
	}
	if (m.Name == "join" || m.Name == "toString") && t.Elem().NonNull().IsFunc() {
		return TypeInvalid, c.errAt(m.NamePos, "'%s' cannot print functions; map them to strings first", m.Name)
	}
	if (m.Name == "join" || m.Name == "toString") && t.Elem().NonNull().isObjectish() {
		return TypeInvalid, c.errAt(m.NamePos, "'%s' cannot print objects; map them to strings first", m.Name)
	}
	f, ok := arrayMethods[m.Name]
	if !ok {
		if m.Name == "length" {
			return TypeInvalid, c.errAt(m.NamePos, "property 'length' of %s is not a method", t)
		}
		return TypeInvalid, c.noProperty(m, "type "+t.String())
	}
	return c.libCall(call, m.Name, f, m.Object, t)
}

func (c *checker) noProperty(m *Member, on string) error {
	return c.errAt(m.NamePos, "property '%s' does not exist on %s", m.Name, on)
}

// member checks a property read: `.length`, or a namespace constant.
func (c *checker) member(m *Member) (Type, error) {
	if name, ok := c.qualified(m); ok {
		if _, isEnum := c.enums[name]; !isEnum {
			return c.qualifiedValue(m, name)
		}
	}
	if ns, ok := c.namespaceOf(m.Object); ok && !m.Optional {
		if v, ok := namespaceConsts[ns][m.Name]; ok {
			c.lower(m, &Lowering{IsConst: true, Const: v})
			return TypeNumber, nil
		}
		if _, ok := namespaces[ns][m.Name]; ok {
			return TypeInvalid, c.errAt(m.NamePos,
				"%q is a builtin function and cannot be used as a value", ns+"."+m.Name)
		}
		return TypeInvalid, c.noProperty(m, ns)
	}
	if k, ok := c.classOf(m.Object); ok && !m.Optional {
		return c.staticMember(m, k)
	}
	if e, ok := c.enumOf(m.Object); ok && !m.Optional {
		return c.enumMember(m, e)
	}
	t, err := c.receiver(m.Object, m.Optional, m.Pos, "reading '"+m.Name+"'")
	if err != nil {
		return TypeInvalid, err
	}
	if t.isObjectish() || t.IsUnion() {
		return c.objectMember(m, t)
	}
	if m.Name == "length" && t.IsTuple() {
		// A tuple's length is fixed, so its type is that literal number.
		c.lower(m, &Lowering{Operands: []Expr{m.Object}, Ops: []vm.Opcode{vm.OpArrayLen}})
		return literalType(litInfo{base: TypeNumber, num: float64(len(t.TupleElems()))}), nil
	}
	if m.Name == "length" && (t == TypeString || t.IsArray()) {
		l := &Lowering{Operands: []Expr{m.Object}, Ops: []vm.Opcode{vm.OpArrayLen}}
		if t == TypeString {
			l = &Lowering{Operands: []Expr{m.Object}, Native: "String.length"}
		}
		c.lower(m, l)
		return TypeNumber, nil
	}
	_, isStrMethod := stringMethods[m.Name]
	_, isArrMethod := arrayMethods[m.Name]
	_, isCbMethod := callbackMethods[m.Name]
	if (t == TypeString && isStrMethod) || (t.IsArray() && (isArrMethod || isCbMethod)) || m.Name == "toString" {
		return TypeInvalid, c.errAt(m.NamePos,
			"method '%s' must be called; wrap it in an arrow function to pass it as a value", m.Name)
	}
	return TypeInvalid, c.noProperty(m, "type "+t.String())
}

// conversion checks Number(x), String(x), BigInt(x), i32(x) and i64(x); the
// opcodes follow the table in spec/types.md §2.
func (c *checker) conversion(call *Call, name string) (Type, error) {
	if len(call.Args) != 1 {
		return TypeInvalid, c.errAt(call.Pos, "%q expects 1 argument(s), found %d", name, len(call.Args))
	}
	arg := call.Args[0]
	var t Type
	var err error
	if name == "String" {
		t, err = c.expr(arg)
	} else {
		t, err = c.value(arg, "'"+name+"()'")
	}
	if err != nil {
		return TypeInvalid, err
	}
	l := &Lowering{Operands: []Expr{arg}}
	result, ok := TypeInvalid, true
	switch name {
	case "Number":
		result = TypeNumber
		switch t {
		case TypeI32:
			l.Ops = []vm.Opcode{vm.OpI32ToNum}
		case TypeI64:
			l.Ops = []vm.Opcode{vm.OpI64ToNum}
		case TypeBigInt:
			l.Native = "Number.fromBigInt"
		case TypeString:
			l.Native = "Number.fromString"
		default:
			ok = t == TypeNumber
		}
	case "String":
		result = TypeString
		switch {
		case t.NonNull().isObjectish():
			call, err := c.toStringCall(arg, t)
			if err != nil {
				return TypeInvalid, err
			}
			l.Operands = []Expr{call}
		case t == TypeVoid || t.NonNull().IsArray() || t.NonNull().IsFunc() || !t.isPrimitive():
			ok = false
		case t != TypeString:
			l.Ops = []vm.Opcode{vm.OpToStr}
		}
	case "BigInt":
		result = TypeBigInt
		switch t {
		case TypeNumber, TypeI32, TypeI64:
			l.Ops = []vm.Opcode{vm.OpToBig}
		case TypeString:
			l.Native = "BigInt.fromString"
		default:
			ok = t == TypeBigInt
		}
	case "i32":
		result = TypeI32
		switch t {
		case TypeNumber:
			l.Ops = []vm.Opcode{vm.OpNumToI32}
		case TypeI64:
			l.Ops = []vm.Opcode{vm.OpI64ToI32}
		case TypeBigInt:
			l.Ops = []vm.Opcode{vm.OpBigToI64, vm.OpI64ToI32}
		default:
			ok = t == TypeI32
		}
	case "i64":
		result = TypeI64
		switch t {
		case TypeNumber:
			l.Ops = []vm.Opcode{vm.OpNumToI64}
		case TypeI32:
			l.Ops = []vm.Opcode{vm.OpI32ToI64}
		case TypeBigInt:
			l.Ops = []vm.Opcode{vm.OpBigToI64}
		default:
			ok = t == TypeI64
		}
	}
	if !ok {
		return TypeInvalid, c.errAt(arg.Position(), "cannot convert %s to %s with %s()", t, result, name)
	}
	c.lower(call, l)
	return result, nil
}

// spreadArg is the `...xs` that is a call's only argument.
func spreadArg(call *Call) (*Spread, bool) {
	if len(call.Args) != 1 {
		return nil, false
	}
	sp, ok := call.Args[0].(*Spread)
	return sp, ok
}

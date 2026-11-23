package compiler

// builtins maps a source-level builtin call to the native it compiles to. The
// standard library keeps the JavaScript names, so ported TypeScript needs no
// edit; `console.log` is written as a dotted name until member access lands
// (stage 9), at which point `console` becomes an ordinary object.
//
// ponytail: a flat name table instead of a real `console` object. Replace it
// with an object in the global scope when GET_FIELD exists.
var builtins = map[string]string{
	"console.log":   "console.log",
	"console.error": "console.error",
	"console.warn":  "console.warn",
}

// builtinVariadic marks the builtins that take any number of arguments.
var builtinVariadic = map[string]bool{
	"console.log": true, "console.error": true, "console.warn": true,
}

// symbol is a resolved variable, parameter or local, with the slot the codegen
// will use for it.
type symbol struct {
	Name    string
	Type    Type
	Slot    int
	IsConst bool
}

// scope is one lexical level. Shadowing an outer name is allowed; redeclaring
// in the same scope is not.
type scope struct {
	names  map[string]*symbol
	parent *scope
}

func newScope(parent *scope) *scope {
	return &scope{names: map[string]*symbol{}, parent: parent}
}

func (s *scope) lookup(name string) (*symbol, bool) {
	for cur := s; cur != nil; cur = cur.parent {
		if sym, ok := cur.names[name]; ok {
			return sym, true
		}
	}
	return nil, false
}

// Signature is a checked function signature.
type Signature struct {
	Name   string
	Params []Type
	Result Type
}

// Info is the output of the checker: everything codegen needs that is not in
// the AST. Keeping it separate keeps the AST free of mutable annotations.
type Info struct {
	// Types holds the resolved type of every expression node.
	Types map[Expr]Type
	// Slots maps each declaration and identifier use to its local slot.
	Slots map[Node]int
	// LocalCount is the number of slots each function needs.
	LocalCount map[*FuncDecl]int
	// FuncIndex is the position of each function in the bytecode function
	// table; Sigs is indexed the same way.
	FuncIndex map[string]int
	Sigs      []Signature
	// Entry is the index of main in the function table.
	Entry int
}

type checker struct {
	file string
	info *Info

	funcs map[string]*FuncDecl
	order []*FuncDecl

	// per-function state
	current   *FuncDecl
	scope     *scope
	nextSlot  int
	maxSlot   int
	loopDepth int
}

// Check resolves names and types for a parsed file. It returns the first error
// found, so a program either type checks completely or not at all.
func Check(f *File) (*Info, error) {
	c := &checker{
		file: f.Name,
		info: &Info{
			Types:      map[Expr]Type{},
			Slots:      map[Node]int{},
			LocalCount: map[*FuncDecl]int{},
			FuncIndex:  map[string]int{},
		},
		funcs: map[string]*FuncDecl{},
	}

	// Pass 1: collect signatures so functions can call each other in any
	// order, including recursively.
	for _, fn := range f.Funcs {
		if _, isBuiltin := builtins[fn.Name]; isBuiltin {
			return nil, c.errAt(fn.NamePos, "cannot redeclare the builtin function %q", fn.Name)
		}
		if prev, ok := c.funcs[fn.Name]; ok {
			return nil, c.errAt(fn.NamePos, "function %q is already declared at line %d",
				fn.Name, prev.NamePos.Line)
		}
		if err := c.checkParamNames(fn); err != nil {
			return nil, err
		}
		c.funcs[fn.Name] = fn
		c.order = append(c.order, fn)

		params := make([]Type, len(fn.Params))
		for i, p := range fn.Params {
			params[i] = p.Type
		}
		c.info.FuncIndex[fn.Name] = len(c.info.Sigs)
		c.info.Sigs = append(c.info.Sigs, Signature{Name: fn.Name, Params: params, Result: fn.Result})
	}

	main, ok := c.funcs["main"]
	if !ok {
		return nil, newError(c.file, 1, 1, "missing entry point: declare 'function main(): void'")
	}
	if len(main.Params) != 0 || main.Result != TypeVoid {
		return nil, c.errAt(main.NamePos, "'main' must have signature '(): void'")
	}
	c.info.Entry = c.info.FuncIndex["main"]

	// Pass 2: check each body.
	for _, fn := range c.order {
		if err := c.checkFunc(fn); err != nil {
			return nil, err
		}
	}
	return c.info, nil
}

func (c *checker) errAt(p Pos, format string, args ...any) *Error {
	return newError(c.file, p.Line, p.Col, format, args...)
}

func (c *checker) checkParamNames(fn *FuncDecl) error {
	seen := map[string]bool{}
	for _, p := range fn.Params {
		if seen[p.Name] {
			return c.errAt(p.Pos, "duplicate parameter %q", p.Name)
		}
		seen[p.Name] = true
	}
	return nil
}

func (c *checker) checkFunc(fn *FuncDecl) error {
	c.current = fn
	c.scope = newScope(nil)
	c.nextSlot = 0
	c.maxSlot = 0
	c.loopDepth = 0

	for i := range fn.Params {
		p := &fn.Params[i]
		c.declare(p, p.Name, p.Type, false)
	}

	if err := c.checkBlockBody(fn.Body); err != nil {
		return err
	}

	// A non-void function must return on every path. The VM has no implicit
	// return value, so this is a soundness requirement, not a style rule.
	if fn.Result != TypeVoid && !alwaysReturns(fn.Body) {
		return c.errAt(fn.NamePos, "function %q must return a value of type %s on every path",
			fn.Name, fn.Result)
	}

	c.info.LocalCount[fn] = c.maxSlot
	return nil
}

// declare binds a name in the current scope and assigns it a slot.
func (c *checker) declare(node Node, name string, t Type, isConst bool) *symbol {
	sym := &symbol{Name: name, Type: t, Slot: c.nextSlot, IsConst: isConst}
	c.scope.names[name] = sym
	c.info.Slots[node] = sym.Slot

	c.nextSlot++
	if c.nextSlot > c.maxSlot {
		c.maxSlot = c.nextSlot
	}
	return sym
}

// pushScope enters a nested scope. Slots are not reused when the scope ends:
// a few wasted slots are cheaper than a liveness analysis in the MVP.
//
// ponytail: slot reuse skipped, add when a function needs more than a few
// dozen locals and frame size starts to matter.
func (c *checker) pushScope() func() {
	c.scope = newScope(c.scope)
	return func() { c.scope = c.scope.parent }
}

func (c *checker) checkBlockBody(b *Block) error {
	for _, s := range b.Stmts {
		if err := c.stmt(s); err != nil {
			return err
		}
	}
	return nil
}

func (c *checker) stmt(s Stmt) error {
	switch x := s.(type) {
	case *VarDecl:
		return c.varDecl(x)

	case *Block:
		pop := c.pushScope()
		defer pop()
		return c.checkBlockBody(x)

	case *If:
		if err := c.condition(x.Cond, "if"); err != nil {
			return err
		}
		if err := c.nestedStmt(x.Then); err != nil {
			return err
		}
		if x.Else != nil {
			return c.nestedStmt(x.Else)
		}
		return nil

	case *While:
		if err := c.condition(x.Cond, "while"); err != nil {
			return err
		}
		c.loopDepth++
		defer func() { c.loopDepth-- }()
		return c.nestedStmt(x.Body)

	case *For:
		// The init declaration is scoped to the loop, like TypeScript's `let`.
		pop := c.pushScope()
		defer pop()
		if x.Init != nil {
			if err := c.stmt(x.Init); err != nil {
				return err
			}
		}
		if x.Cond != nil {
			if err := c.condition(x.Cond, "for"); err != nil {
				return err
			}
		}
		if x.Post != nil {
			if _, err := c.expr(x.Post); err != nil {
				return err
			}
		}
		c.loopDepth++
		defer func() { c.loopDepth-- }()
		return c.nestedStmt(x.Body)

	case *Return:
		return c.returnStmt(x)

	case *Break:
		if c.loopDepth == 0 {
			return c.errAt(x.Pos, "'break' outside of a loop")
		}
		return nil

	case *Continue:
		if c.loopDepth == 0 {
			return c.errAt(x.Pos, "'continue' outside of a loop")
		}
		return nil

	case *ExprStmt:
		_, err := c.expr(x.Expr)
		return err

	default:
		return c.errAt(s.Position(), "internal error: unchecked statement %T", s)
	}
}

// nestedStmt checks a statement used as a loop or branch body. A bare
// declaration there would be unreachable by any later code, so it is rejected.
func (c *checker) nestedStmt(s Stmt) error {
	if d, ok := s.(*VarDecl); ok {
		return c.errAt(d.Pos, "a declaration cannot be the body of 'if', 'while' or 'for'; use a block")
	}
	pop := c.pushScope()
	defer pop()
	return c.stmt(s)
}

func (c *checker) varDecl(d *VarDecl) error {
	if _, exists := c.scope.names[d.Name]; exists {
		return c.errAt(d.NamePos, "%q is already declared in this scope", d.Name)
	}
	if _, isFunc := c.funcs[d.Name]; isFunc {
		return c.errAt(d.NamePos, "%q is already declared as a function", d.Name)
	}

	valueType, err := c.expr(d.Value)
	if err != nil {
		return err
	}
	if valueType == TypeVoid {
		return c.errAt(d.Value.Position(), "cannot initialize %q with a void value", d.Name)
	}

	declared := d.Declared
	if declared == TypeInvalid {
		declared = valueType // local inference: `let x = 5` is int
	} else if declared != valueType {
		return c.errAt(d.Value.Position(),
			"cannot assign a value of type %s to %q of type %s", valueType, d.Name, declared)
	}

	c.declare(d, d.Name, declared, d.IsConst)
	return nil
}

func (c *checker) returnStmt(r *Return) error {
	want := c.current.Result
	if r.Value == nil {
		if want != TypeVoid {
			return c.errAt(r.Pos, "function %q must return a value of type %s",
				c.current.Name, want)
		}
		return nil
	}
	got, err := c.expr(r.Value)
	if err != nil {
		return err
	}
	if want == TypeVoid {
		return c.errAt(r.Value.Position(), "function %q returns void and cannot return a value",
			c.current.Name)
	}
	if got != want {
		return c.errAt(r.Value.Position(),
			"cannot return a value of type %s from function %q of type %s", got, c.current.Name, want)
	}
	return nil
}

func (c *checker) condition(e Expr, kw string) error {
	t, err := c.expr(e)
	if err != nil {
		return err
	}
	if t != TypeBool {
		// There is no truthiness, so this is an error rather than a coercion.
		return c.errAt(e.Position(), "'%s' condition must be boolean, found %s", kw, t)
	}
	return nil
}

// --- expressions ---

func (c *checker) expr(e Expr) (Type, error) {
	t, err := c.exprType(e)
	if err != nil {
		return TypeInvalid, err
	}
	c.info.Types[e] = t
	return t, nil
}

func (c *checker) exprType(e Expr) (Type, error) {
	switch x := e.(type) {
	case *NumberLit:
		// Every numeric literal is `number`. i32 and i64 are reached through
		// an annotation or a conversion, never through a literal's spelling,
		// so 7 / 2 cannot silently become integer division.
		return TypeNumber, nil
	case *BoolLit:
		return TypeBool, nil
	case *StringLit:
		return TypeString, nil
	case *NullLit:
		return TypeNull, nil
	case *BigIntLit:
		return TypeInvalid, c.errAt(x.Pos, "bigint is not available yet (stage 8)")
	case *TemplateLit:
		return c.template(x)

	case *Ident:
		sym, ok := c.scope.lookup(x.Name)
		if !ok {
			if _, isFunc := c.funcs[x.Name]; isFunc {
				return TypeInvalid, c.errAt(x.Pos,
					"%q is a function and cannot be used as a value", x.Name)
			}
			if _, isBuiltin := builtins[x.Name]; isBuiltin {
				return TypeInvalid, c.errAt(x.Pos,
					"%q is a builtin function and cannot be used as a value", x.Name)
			}
			return TypeInvalid, c.errAt(x.Pos, "undefined variable %q", x.Name)
		}
		c.info.Slots[x] = sym.Slot
		return sym.Type, nil

	case *Unary:
		return c.unary(x)
	case *Binary:
		return c.binary(x)
	case *Assign:
		return c.assign(x)
	case *Call:
		return c.call(x)

	default:
		return TypeInvalid, c.errAt(e.Position(), "internal error: unchecked expression %T", e)
	}
}

func (c *checker) unary(u *Unary) (Type, error) {
	t, err := c.expr(u.Operand)
	if err != nil {
		return TypeInvalid, err
	}
	switch u.Op {
	case PuncBang:
		if t != TypeBool {
			return TypeInvalid, c.errAt(u.Pos, "operator '!' requires boolean, found %s", t)
		}
		return TypeBool, nil
	case PuncMinus, PuncPlus:
		if !t.IsNumeric() {
			return TypeInvalid, c.errAt(u.Pos,
				"operator '%s' requires a numeric type, found %s", u.Op, t)
		}
		return t, nil
	default:
		return TypeInvalid, c.errAt(u.Pos, "internal error: unknown unary operator %s", u.Op)
	}
}

func (c *checker) binary(b *Binary) (Type, error) {
	left, err := c.expr(b.Left)
	if err != nil {
		return TypeInvalid, err
	}
	right, err := c.expr(b.Right)
	if err != nil {
		return TypeInvalid, err
	}

	op := b.Op.String()

	// No implicit conversion anywhere, so operands must match exactly. The
	// message names both sides because that is the actual mistake.
	if left != right {
		return TypeInvalid, c.errAt(b.Pos,
			"operator '%s' cannot be applied to %s and %s", op, left, right)
	}
	t := left

	switch b.Op {
	case PuncNullish:
		// Without nullable unions (stage 4) every operand is either always
		// null or never null, so `??` could only be dead code.
		return TypeInvalid, c.errAt(b.Pos, "operator '??' needs nullable types, which are not available yet")

	case PuncStarStar:
		// Only float64 has a power opcode; integer `**` would need overflow
		// rules of its own.
		if t != TypeNumber {
			return TypeInvalid, c.errAt(b.Pos, "operator '**' requires number, found %s", t)
		}
		return t, nil

	case PuncAnd, PuncOr:
		if t != TypeBool {
			return TypeInvalid, c.errAt(b.Pos, "operator '%s' requires boolean, found %s", op, t)
		}
		return TypeBool, nil

	case PuncStrictEq, PuncStrictNe:
		if t == TypeVoid {
			return TypeInvalid, c.errAt(b.Pos, "operator '%s' cannot compare void values", op)
		}
		return TypeBool, nil

	case PuncLt, PuncLe, PuncGt, PuncGe:
		if !t.IsNumeric() && t != TypeString {
			return TypeInvalid, c.errAt(b.Pos,
				"operator '%s' requires a numeric type or string, found %s", op, t)
		}
		return TypeBool, nil

	case PuncPlus:
		if !t.IsNumeric() && t != TypeString {
			return TypeInvalid, c.errAt(b.Pos,
				"operator '+' requires a numeric type or string, found %s", t)
		}
		return t, nil

	case PuncMinus, PuncStar, PuncSlash:
		if !t.IsNumeric() {
			return TypeInvalid, c.errAt(b.Pos,
				"operator '%s' requires a numeric type, found %s", op, t)
		}
		return t, nil

	case PuncPercent:
		// Unlike version 1, `%` works on number too: it is JavaScript's
		// remainder, which is defined for floats (math.Mod).
		if !t.IsNumeric() {
			return TypeInvalid, c.errAt(b.Pos,
				"operator '%%' requires a numeric type, found %s", t)
		}
		return t, nil

	default:
		return TypeInvalid, c.errAt(b.Pos, "internal error: unknown binary operator %s", op)
	}
}

// template checks each substitution. Primitives convert to their printed form
// with TO_STR, the one implicit conversion in the language (spec/types.md §2).
func (c *checker) template(x *TemplateLit) (Type, error) {
	for _, e := range x.Exprs {
		t, err := c.expr(e)
		if err != nil {
			return TypeInvalid, err
		}
		if t == TypeVoid {
			return TypeInvalid, c.errAt(e.Position(), "a void value cannot be used in a template")
		}
	}
	return TypeString, nil
}

func (c *checker) assign(a *Assign) (Type, error) {
	sym, ok := c.scope.lookup(a.Target.Name)
	if !ok {
		if _, isFunc := c.funcs[a.Target.Name]; isFunc {
			return TypeInvalid, c.errAt(a.Target.Pos, "cannot assign to function %q", a.Target.Name)
		}
		return TypeInvalid, c.errAt(a.Target.Pos, "undefined variable %q", a.Target.Name)
	}
	if sym.IsConst {
		return TypeInvalid, c.errAt(a.Target.Pos, "cannot assign to constant %q", a.Target.Name)
	}

	got, err := c.expr(a.Value)
	if err != nil {
		return TypeInvalid, err
	}
	if got != sym.Type {
		return TypeInvalid, c.errAt(a.Value.Position(),
			"cannot assign a value of type %s to %q of type %s", got, sym.Name, sym.Type)
	}

	c.info.Slots[a.Target] = sym.Slot
	c.info.Types[a.Target] = sym.Type
	return sym.Type, nil
}

func (c *checker) call(call *Call) (Type, error) {
	name := call.Callee.Name

	if _, isBuiltin := builtins[name]; isBuiltin {
		return c.builtinCall(call)
	}

	fn, ok := c.funcs[name]
	if !ok {
		if sym, isVar := c.scope.lookup(name); isVar {
			return TypeInvalid, c.errAt(call.Callee.Pos,
				"%q is a variable of type %s, not a function", name, sym.Type)
		}
		return TypeInvalid, c.errAt(call.Callee.Pos, "undefined function %q", name)
	}

	if len(call.Args) != len(fn.Params) {
		return TypeInvalid, c.errAt(call.Pos,
			"function %q expects %d argument(s), found %d", name, len(fn.Params), len(call.Args))
	}
	for i, arg := range call.Args {
		got, err := c.expr(arg)
		if err != nil {
			return TypeInvalid, err
		}
		if got != fn.Params[i].Type {
			return TypeInvalid, c.errAt(arg.Position(),
				"argument %d of %q expects %s, found %s", i+1, name, fn.Params[i].Type, got)
		}
	}
	return fn.Result, nil
}

// builtinCall checks a call to a standard-library builtin. The console
// functions are variadic and accept any printable value; a void argument is
// rejected because there is nothing to print.
func (c *checker) builtinCall(call *Call) (Type, error) {
	name := call.Callee.Name
	if builtinVariadic[name] && len(call.Args) == 0 {
		return TypeInvalid, c.errAt(call.Pos, "%q expects at least one argument", name)
	}
	for i, arg := range call.Args {
		got, err := c.expr(arg)
		if err != nil {
			return TypeInvalid, err
		}
		if got == TypeVoid {
			return TypeInvalid, c.errAt(arg.Position(),
				"argument %d of %q is void and cannot be printed", i+1, name)
		}
	}
	return TypeVoid, nil
}

// alwaysReturns reports whether every path through a statement returns. It is
// deliberately syntactic: `while (true)` without a return is still an error,
// because proving otherwise needs constant propagation.
func alwaysReturns(s Stmt) bool {
	switch x := s.(type) {
	case *Return:
		return true
	case *Block:
		for _, inner := range x.Stmts {
			if alwaysReturns(inner) {
				return true
			}
		}
		return false
	case *If:
		return x.Else != nil && alwaysReturns(x.Then) && alwaysReturns(x.Else)
	default:
		return false
	}
}

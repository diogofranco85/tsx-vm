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

// ModuleName is the synthesized function holding the top-level statements.
// It is the program's entry point.
const ModuleName = "<module>"

// symbol is a resolved variable or parameter, with the storage the codegen
// will use for it.
type symbol struct {
	Name    string
	Type    Type
	Slot    int
	Global  bool
	IsConst bool
}

// scope is one lexical level. Shadowing an outer name is allowed; redeclaring
// in the same scope is not.
//
// narrowed holds flow-sensitive refinements: inside `if (x !== null)` the
// symbol x has type `T` rather than `T | null`. A refinement belongs to the
// scope that introduced it and disappears with that scope.
type scope struct {
	names    map[string]*symbol
	narrowed map[*symbol]Type
	parent   *scope
}

func newScope(parent *scope) *scope {
	return &scope{names: map[string]*symbol{}, narrowed: map[*symbol]Type{}, parent: parent}
}

func (s *scope) lookup(name string) (*symbol, bool) {
	for cur := s; cur != nil; cur = cur.parent {
		if sym, ok := cur.names[name]; ok {
			return sym, true
		}
	}
	return nil, false
}

// typeOf is the symbol's type at this point in the flow, after narrowing.
func (s *scope) typeOf(sym *symbol) Type {
	for cur := s; cur != nil; cur = cur.parent {
		if t, ok := cur.narrowed[sym]; ok {
			return t
		}
	}
	return sym.Type
}

// Ref is a resolved variable reference: a local slot or a global index.
type Ref struct {
	Slot   int
	Global bool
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
	// Refs maps each declaration and identifier use to its storage.
	Refs map[Node]Ref
	// LocalCount is the number of slots each function needs.
	LocalCount map[*FuncDecl]int
	// FuncIndex is the position of each function in the bytecode function
	// table; Sigs is indexed the same way.
	FuncIndex map[string]int
	Sigs      []Signature
	// Globals names the module-level variables, by global index.
	Globals []string
	// Module is the synthesized entry function. It is always index 0.
	Module *FuncDecl
}

type checker struct {
	file string
	info *Info

	funcs   map[string]*FuncDecl
	aliases map[string]*AliasDecl
	// resolving guards alias resolution against cycles.
	resolving map[string]bool
	// globals is the module scope; every function body sees it.
	globals *scope

	// per-function state
	current   *FuncDecl
	result    Type
	scope     *scope
	nextSlot  int
	maxSlot   int
	loopDepth int
}

// Check resolves names and types for a parsed file. It returns the first error
// found, so a program either type checks completely or not at all.
func Check(f *File) (*Info, error) {
	module := &FuncDecl{Pos: Pos{Line: 1, Col: 1}, Name: ModuleName, Body: &Block{Stmts: f.Stmts}}
	c := &checker{
		file: f.Name,
		info: &Info{
			Types:      map[Expr]Type{},
			Refs:       map[Node]Ref{},
			LocalCount: map[*FuncDecl]int{},
			FuncIndex:  map[string]int{},
			Module:     module,
		},
		funcs:     map[string]*FuncDecl{},
		aliases:   map[string]*AliasDecl{},
		resolving: map[string]bool{},
		globals:   newScope(nil),
	}

	for _, a := range f.Aliases {
		if _, isBuiltin := builtinTypes[a.Name]; isBuiltin {
			return nil, c.errAt(a.NamePos, "cannot redeclare the built-in type %q", a.Name)
		}
		if prev, ok := c.aliases[a.Name]; ok {
			return nil, c.errAt(a.NamePos, "type %q is already declared at line %d", a.Name, prev.NamePos.Line)
		}
		c.aliases[a.Name] = a
	}
	for _, a := range f.Aliases {
		if _, err := c.resolveAlias(a); err != nil {
			return nil, err
		}
	}

	// The module function comes first, so the entry index is always 0.
	c.info.FuncIndex[ModuleName] = 0
	c.info.Sigs = append(c.info.Sigs, Signature{Name: ModuleName, Result: TypeVoid})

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
		sig, err := c.signature(fn)
		if err != nil {
			return nil, err
		}
		c.funcs[fn.Name] = fn
		c.info.FuncIndex[fn.Name] = len(c.info.Sigs)
		c.info.Sigs = append(c.info.Sigs, sig)
	}

	// Pass 2: the module body first, so its declarations exist as globals
	// before any function body refers to them.
	if err := c.checkFunc(module); err != nil {
		return nil, err
	}
	// What the module code proved about a global does not hold inside a
	// function, which may run at any point of the module's execution.
	c.globals.narrowed = map[*symbol]Type{}
	for _, fn := range f.Funcs {
		if err := c.checkFunc(fn); err != nil {
			return nil, err
		}
	}
	return c.info, nil
}

func (c *checker) errAt(p Pos, format string, args ...any) *Error {
	return newError(c.file, p.Line, p.Col, format, args...)
}

// --- types ---

// resolve turns a written type into a Type. The only union is `T | null`, in
// either order and through aliases; `null | null` is just `null`.
func (c *checker) resolve(n *TypeNode) (Type, error) {
	base, hasNull := TypeInvalid, false
	for _, tn := range n.Names {
		t, err := c.resolveName(tn)
		if err != nil {
			return TypeInvalid, err
		}
		if t == TypeVoid && len(n.Names) > 1 {
			return TypeInvalid, c.errAt(tn.Pos, "'void' cannot be part of a union")
		}
		if t == TypeNull || t.IsNullable() {
			hasNull = true
			t = t.NonNull()
			if t == TypeNull {
				continue
			}
		}
		if base != TypeInvalid && base != t {
			return TypeInvalid, c.errAt(n.Pos,
				"union type '%s' is not supported; only 'T | null' is available yet", n)
		}
		base = t
	}
	switch {
	case base == TypeInvalid:
		return TypeNull, nil
	case hasNull:
		return base.OrNull(), nil
	default:
		return base, nil
	}
}

func (c *checker) resolveName(tn TypeName) (Type, error) {
	if t, ok := builtinTypes[tn.Name]; ok {
		return t, nil
	}
	a, ok := c.aliases[tn.Name]
	if !ok {
		if _, banned := rejected[tn.Name]; banned {
			return TypeInvalid, c.errAt(tn.Pos, "%s", rejected[tn.Name])
		}
		return TypeInvalid, c.errAt(tn.Pos, "unknown type %q", tn.Name)
	}
	return c.resolveAlias(a)
}

func (c *checker) resolveAlias(a *AliasDecl) (Type, error) {
	if c.resolving[a.Name] {
		return TypeInvalid, c.errAt(a.NamePos, "type %q refers to itself", a.Name)
	}
	c.resolving[a.Name] = true
	defer delete(c.resolving, a.Name)
	return c.resolve(a.Type)
}

func (c *checker) signature(fn *FuncDecl) (Signature, error) {
	sig := Signature{Name: fn.Name, Params: make([]Type, len(fn.Params))}
	for i, p := range fn.Params {
		t, err := c.resolve(p.Type)
		if err != nil {
			return sig, err
		}
		if t == TypeVoid {
			return sig, c.errAt(p.Pos, "parameter %q cannot have type 'void'", p.Name)
		}
		sig.Params[i] = t
	}
	result, err := c.resolve(fn.Result)
	if err != nil {
		return sig, err
	}
	sig.Result = result
	return sig, nil
}

// --- functions and scopes ---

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
	sig := c.info.Sigs[c.info.FuncIndex[fn.Name]]
	c.current = fn
	c.result = sig.Result
	c.nextSlot = 0
	c.maxSlot = 0
	c.loopDepth = 0

	if fn == c.info.Module {
		// The module's own top-level declarations live in the globals scope
		// itself, so functions see them.
		c.scope = c.globals
	} else {
		c.scope = newScope(c.globals)
		for i := range fn.Params {
			p := &fn.Params[i]
			c.declare(p, p.Name, sig.Params[i], false)
		}
	}

	if err := c.checkBlockBody(fn.Body); err != nil {
		return err
	}

	// A non-void function must return on every path. The VM has no implicit
	// return value, so this is a soundness requirement, not a style rule.
	if sig.Result != TypeVoid && !alwaysReturns(fn.Body) {
		return c.errAt(fn.NamePos, "function %q must return a value of type %s on every path",
			fn.Name, sig.Result)
	}

	c.info.LocalCount[fn] = c.maxSlot
	return nil
}

// declare binds a name in the current scope. Top-level declarations of the
// module become globals; everything else gets a local slot.
func (c *checker) declare(node Node, name string, t Type, isConst bool) *symbol {
	sym := &symbol{Name: name, Type: t, IsConst: isConst}
	if c.scope == c.globals {
		sym.Global = true
		sym.Slot = len(c.info.Globals)
		c.info.Globals = append(c.info.Globals, name)
	} else {
		sym.Slot = c.nextSlot
		c.nextSlot++
		if c.nextSlot > c.maxSlot {
			c.maxSlot = c.nextSlot
		}
	}
	c.scope.names[name] = sym
	c.info.Refs[node] = Ref{Slot: sym.Slot, Global: sym.Global}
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

// narrow records refinements in the current scope.
func (c *checker) narrow(refs map[*symbol]Type) {
	for sym, t := range refs {
		c.scope.narrowed[sym] = t
	}
}

// invalidate drops every refinement of sym, in every enclosing scope, so it
// stays dropped after the current branch ends. Refinements are a soundness
// claim: a wrong one lets a null reach a typed opcode.
func (c *checker) invalidate(sym *symbol) {
	for cur := c.scope; cur != nil; cur = cur.parent {
		if _, ok := cur.narrowed[sym]; ok {
			cur.narrowed[sym] = sym.Type
		}
	}
}

// invalidateEffects drops the refinements an AST region may break: every
// variable it assigns and, if it calls a user function, every mutable global.
func (c *checker) invalidateEffects(nodes ...Node) {
	names, calls := effectsOf(nodes...)
	for name := range names {
		if sym, ok := c.scope.lookup(name); ok {
			c.invalidate(sym)
		}
	}
	if calls {
		c.invalidateGlobals()
	}
}

func (c *checker) invalidateGlobals() {
	for _, sym := range c.globals.names {
		if !sym.IsConst {
			c.invalidate(sym)
		}
	}
}

// survivors removes from refs what an AST region may break.
func (c *checker) survivors(refs map[*symbol]Type, nodes ...Node) map[*symbol]Type {
	names, calls := effectsOf(nodes...)
	out := map[*symbol]Type{}
	for sym, t := range refs {
		if names[sym.Name] || (calls && sym.Global && !sym.IsConst) {
			continue
		}
		out[sym] = t
	}
	return out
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
		return c.ifStmt(x)

	case *While:
		// The next iteration sees what the body assigned, so the loop starts
		// without the refinements its own body may break.
		c.invalidateEffects(x.Cond, x.Body)
		if err := c.condition(x.Cond, "while"); err != nil {
			return err
		}
		c.loopDepth++
		defer func() { c.loopDepth-- }()
		return c.branch(x.Body, c.facts(x.Cond, true))

	case *For:
		// The init declaration is scoped to the loop, like TypeScript's `let`.
		pop := c.pushScope()
		defer pop()
		if x.Init != nil {
			if err := c.stmt(x.Init); err != nil {
				return err
			}
		}
		c.invalidateEffects(x.Cond, x.Body, x.Post)
		var whenTrue map[*symbol]Type
		if x.Cond != nil {
			if err := c.condition(x.Cond, "for"); err != nil {
				return err
			}
			whenTrue = c.facts(x.Cond, true)
		}
		c.loopDepth++
		defer func() { c.loopDepth-- }()
		if err := c.branch(x.Body, whenTrue); err != nil {
			return err
		}
		if x.Post != nil {
			if _, err := c.expr(x.Post); err != nil {
				return err
			}
		}
		return nil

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

// ifStmt narrows each branch by what its condition proves. When one branch
// always leaves (`if (x === null) return`), what the other branch proves
// holds for the rest of the enclosing block.
func (c *checker) ifStmt(x *If) error {
	if err := c.condition(x.Cond, "if"); err != nil {
		return err
	}
	whenTrue, whenFalse := c.facts(x.Cond, true), c.facts(x.Cond, false)
	if err := c.branch(x.Then, whenTrue); err != nil {
		return err
	}
	if x.Else != nil {
		if err := c.branch(x.Else, whenFalse); err != nil {
			return err
		}
	}
	switch {
	case exits(x.Then) && (x.Else == nil || !exits(x.Else)):
		c.narrow(c.survivors(whenFalse, x.Else))
	case x.Else != nil && exits(x.Else) && !exits(x.Then):
		c.narrow(c.survivors(whenTrue, x.Then))
	}
	return nil
}

// branch checks a statement used as a loop or branch body, with the given
// refinements in force. A bare declaration there would be unreachable by any
// later code, so it is rejected.
func (c *checker) branch(s Stmt, refs map[*symbol]Type) error {
	if d, ok := s.(*VarDecl); ok {
		return c.errAt(d.Pos, "a declaration cannot be the body of 'if', 'while' or 'for'; use a block")
	}
	pop := c.pushScope()
	defer pop()
	c.narrow(refs)
	return c.stmt(s)
}

// facts returns what a condition proves about nullable variables when it
// evaluates to `want`. It understands `x === null`, `x !== null` (either
// side), `!`, and `&&`/`||` over those, which covers the TypeScript idioms.
func (c *checker) facts(e Expr, want bool) map[*symbol]Type {
	out := map[*symbol]Type{}
	switch x := e.(type) {
	case *Unary:
		if x.Op == PuncBang {
			return c.facts(x.Operand, !want)
		}
	case *Binary:
		switch x.Op {
		case PuncAnd, PuncOr:
			// a && b is true only if both are; a || b is false only if both are.
			if (x.Op == PuncAnd) == want {
				for k, v := range c.survivors(c.facts(x.Left, want), x.Right) {
					out[k] = v
				}
				for k, v := range c.facts(x.Right, want) {
					out[k] = v
				}
			}
		case PuncStrictEq, PuncStrictNe:
			sym, ok := c.nullTest(x)
			if !ok {
				break
			}
			isNull := (x.Op == PuncStrictEq) == want
			if isNull {
				out[sym] = TypeNull
			} else {
				out[sym] = c.scope.typeOf(sym).NonNull()
			}
		}
	}
	return out
}

// nullTest recognizes `x === null` and `null === x` on a nullable variable.
func (c *checker) nullTest(b *Binary) (*symbol, bool) {
	id, ok := b.Left.(*Ident)
	_, rightNull := b.Right.(*NullLit)
	if !ok || !rightNull {
		id, ok = b.Right.(*Ident)
		if _, leftNull := b.Left.(*NullLit); !ok || !leftNull {
			return nil, false
		}
	}
	sym, ok := c.scope.lookup(id.Name)
	if !ok || !c.scope.typeOf(sym).IsNullable() {
		return nil, false
	}
	return sym, true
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

	declared := valueType // local inference: `let x = 5` is number
	if d.Declared != nil {
		if declared, err = c.resolve(d.Declared); err != nil {
			return err
		}
		if declared == TypeVoid {
			return c.errAt(d.NamePos, "variable %q cannot have type 'void'", d.Name)
		}
		if !assignable(valueType, declared) {
			return c.errAt(d.Value.Position(),
				"cannot assign a value of type %s to %q of type %s", valueType, d.Name, declared)
		}
	} else if valueType == TypeNull && !d.IsConst {
		// `let x = null` could never hold anything else, which is never what
		// was meant. TypeScript widens it to any; there is no any here.
		return c.errAt(d.NamePos, "cannot infer a type for %q from null alone; annotate it, e.g. 'let %s: string | null = null'",
			d.Name, d.Name)
	}

	sym := c.declare(d, d.Name, declared, d.IsConst)
	// `let x: string | null = "a"` is known non-null until reassigned.
	if declared.IsNullable() && valueType != declared {
		c.scope.narrowed[sym] = valueType
	}
	return nil
}

func (c *checker) returnStmt(r *Return) error {
	if c.current == c.info.Module {
		return c.errAt(r.Pos, "'return' is only allowed inside a function")
	}
	want := c.result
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
	if !assignable(got, want) {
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
		if t.IsNullable() {
			return c.errAt(e.Position(),
				"'%s' condition must be boolean, found %s; compare with '!== null'", kw, t)
		}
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

// value checks an expression whose value is about to be used by an operator.
// A nullable value cannot be: it has to be narrowed or defaulted with `??`.
func (c *checker) value(e Expr, op string) (Type, error) {
	t, err := c.expr(e)
	if err != nil {
		return TypeInvalid, err
	}
	if t.IsNullable() {
		return TypeInvalid, c.errAt(e.Position(), "%s is possibly null; check it with '!== null' or use '??' before %s",
			describeExpr(e), op)
	}
	return t, nil
}

// describeExpr names an expression in a "possibly null" diagnostic.
func describeExpr(e Expr) string {
	switch x := e.(type) {
	case *Ident:
		return "'" + x.Name + "'"
	case *Call:
		return "the result of '" + x.Callee.Name + "'"
	default:
		return "the value"
	}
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
		c.info.Refs[x] = Ref{Slot: sym.Slot, Global: sym.Global}
		return c.scope.typeOf(sym), nil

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
	t, err := c.value(u.Operand, "'"+u.Op.String()+"'")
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
	switch b.Op {
	case PuncNullish:
		return c.nullish(b)
	case PuncStrictEq, PuncStrictNe:
		return c.equality(b)
	case PuncAnd, PuncOr:
		return c.logical(b)
	}

	op := b.Op.String()
	left, err := c.value(b.Left, "'"+op+"'")
	if err != nil {
		return TypeInvalid, err
	}
	right, err := c.value(b.Right, "'"+op+"'")
	if err != nil {
		return TypeInvalid, err
	}

	// No implicit conversion anywhere, so operands must match exactly. The
	// message names both sides because that is the actual mistake.
	if left != right {
		return TypeInvalid, c.errAt(b.Pos,
			"operator '%s' cannot be applied to %s and %s", op, left, right)
	}
	t := left

	switch b.Op {
	case PuncStarStar:
		// Only float64 has a power opcode; integer `**` would need overflow
		// rules of its own.
		if t != TypeNumber {
			return TypeInvalid, c.errAt(b.Pos, "operator '**' requires number, found %s", t)
		}
		return t, nil

	case PuncLt, PuncLe, PuncGt, PuncGe:
		// String ordering lands with the string library (stage 8).
		if !t.IsNumeric() {
			return TypeInvalid, c.errAt(b.Pos,
				"operator '%s' requires a numeric type, found %s", op, t)
		}
		return TypeBool, nil

	case PuncPlus:
		if !t.IsNumeric() && t != TypeString {
			return TypeInvalid, c.errAt(b.Pos,
				"operator '+' requires a numeric type or string, found %s", t)
		}
		return t, nil

	case PuncMinus, PuncStar, PuncSlash, PuncPercent:
		// `%` is JavaScript's remainder, which is defined for floats too.
		if !t.IsNumeric() {
			return TypeInvalid, c.errAt(b.Pos,
				"operator '%s' requires a numeric type, found %s", op, t)
		}
		return t, nil

	default:
		return TypeInvalid, c.errAt(b.Pos, "internal error: unknown binary operator %s", op)
	}
}

// logical checks && and ||. The right side of `a && b` runs only when a is
// true, so it sees what a proves; `a || b` runs b only when a is false.
func (c *checker) logical(b *Binary) (Type, error) {
	op := b.Op.String()
	left, err := c.value(b.Left, "'"+op+"'")
	if err != nil {
		return TypeInvalid, err
	}
	pop := c.pushScope()
	c.narrow(c.facts(b.Left, b.Op == PuncAnd))
	right, err := c.value(b.Right, "'"+op+"'")
	pop()
	if err != nil {
		return TypeInvalid, err
	}
	if left != right {
		return TypeInvalid, c.errAt(b.Pos,
			"operator '%s' cannot be applied to %s and %s", op, left, right)
	}
	if left != TypeBool {
		return TypeInvalid, c.errAt(b.Pos, "operator '%s' requires boolean, found %s", op, left)
	}
	return TypeBool, nil
}

// equality checks === and !==. Comparing against null is allowed for any
// nullable type; otherwise the two sides must have the same non-null type, or
// one side may be the nullable version of the other.
func (c *checker) equality(b *Binary) (Type, error) {
	op := b.Op.String()
	left, err := c.expr(b.Left)
	if err != nil {
		return TypeInvalid, err
	}
	right, err := c.expr(b.Right)
	if err != nil {
		return TypeInvalid, err
	}
	if left == TypeVoid || right == TypeVoid {
		return TypeInvalid, c.errAt(b.Pos, "operator '%s' cannot compare void values", op)
	}
	if left == TypeNull || right == TypeNull {
		other, otherExpr := left, b.Left
		if left == TypeNull {
			other, otherExpr = right, b.Right
		}
		// A variable declared nullable may be tested even where flow analysis
		// already knows the answer; TypeScript allows it, and the test is how
		// a reader sees the intent.
		if id, ok := otherExpr.(*Ident); ok {
			if sym, found := c.scope.lookup(id.Name); found {
				other = sym.Type
			}
		}
		if other != TypeNull && !other.IsNullable() {
			// Comparing a non-nullable value with null is always false, which
			// is a bug the checker can see.
			return TypeInvalid, c.errAt(b.Pos,
				"this comparison is always %v: a value of type %s is never null", b.Op == PuncStrictNe, other)
		}
		return TypeBool, nil
	}
	if left.NonNull() != right.NonNull() {
		return TypeInvalid, c.errAt(b.Pos,
			"operator '%s' cannot be applied to %s and %s", op, left, right)
	}
	// ponytail: comparing a nullable value with a value needs a null-aware
	// equality opcode (EQ_REF, stage 9). Until then the value side is
	// narrowed first, which is what most code does anyway.
	if left.IsNullable() || right.IsNullable() {
		nullable := b.Left
		if !left.IsNullable() {
			nullable = b.Right
		}
		return TypeInvalid, c.errAt(b.Pos,
			"%s is possibly null; check it with '!== null' before comparing with '%s'", describeExpr(nullable), op)
	}
	return TypeBool, nil
}

// nullish checks `a ?? b`: a must be nullable, and the result is b's type,
// which must fit a's non-null part.
func (c *checker) nullish(b *Binary) (Type, error) {
	left, err := c.expr(b.Left)
	if err != nil {
		return TypeInvalid, err
	}
	if !left.IsNullable() && left != TypeNull {
		return TypeInvalid, c.errAt(b.Pos,
			"the left side of '??' has type %s, which is never null; '??' would never use its right side", left)
	}
	right, err := c.expr(b.Right)
	if err != nil {
		return TypeInvalid, err
	}
	if right == TypeVoid {
		return TypeInvalid, c.errAt(b.Right.Position(), "the right side of '??' cannot be void")
	}
	if left == TypeNull {
		return right, nil
	}
	base := left.NonNull()
	if !assignable(right, left) {
		return TypeInvalid, c.errAt(b.Pos, "operator '??' cannot be applied to %s and %s", left, right)
	}
	if right.IsNullable() || right == TypeNull {
		return left, nil
	}
	return base, nil
}

// template checks each substitution. Primitives convert to their printed form
// with TO_STR, the one implicit conversion in the language (spec/types.md §2).
// A nullable value prints as its value or as "null", exactly like console.log.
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
	if !assignable(got, sym.Type) {
		return TypeInvalid, c.errAt(a.Value.Position(),
			"cannot assign a value of type %s to %q of type %s", got, sym.Name, sym.Type)
	}

	// The assignment replaces whatever was known about the variable. The new
	// fact is the assigned type, valid until the next assignment; it is set in
	// the current scope, so it does not leak out of a branch.
	c.invalidate(sym)
	if sym.Type.IsNullable() {
		c.scope.narrowed[sym] = got
	}

	c.info.Refs[a.Target] = Ref{Slot: sym.Slot, Global: sym.Global}
	c.info.Types[a.Target] = sym.Type
	return got, nil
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
	sig := c.info.Sigs[c.info.FuncIndex[name]]

	if len(call.Args) != len(fn.Params) {
		return TypeInvalid, c.errAt(call.Pos,
			"function %q expects %d argument(s), found %d", name, len(fn.Params), len(call.Args))
	}
	for i, arg := range call.Args {
		got, err := c.expr(arg)
		if err != nil {
			return TypeInvalid, err
		}
		if !assignable(got, sig.Params[i]) {
			return TypeInvalid, c.errAt(arg.Position(),
				"argument %d of %q expects %s, found %s", i+1, name, sig.Params[i], got)
		}
	}
	// The callee may assign any mutable global, so nothing known about one
	// survives a call.
	c.invalidateGlobals()
	return sig.Result, nil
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

// exits reports whether control never falls through a statement: it always
// returns, breaks or continues. Narrowing after an `if` relies on it.
func exits(s Stmt) bool {
	switch x := s.(type) {
	case *Return, *Break, *Continue:
		return true
	case *Block:
		for _, inner := range x.Stmts {
			if exits(inner) {
				return true
			}
		}
		return false
	case *If:
		return x.Else != nil && exits(x.Then) && exits(x.Else)
	default:
		return false
	}
}

// effectsOf collects the variable names a region assigns and whether it calls
// a user function. Names are not resolved: a shadowing inner declaration
// makes the result conservative, never wrong.
func effectsOf(nodes ...Node) (names map[string]bool, calls bool) {
	names = map[string]bool{}
	var walk func(n Node)
	walk = func(n Node) {
		switch x := n.(type) {
		case nil:
		case *Assign:
			names[x.Target.Name] = true
			walk(x.Value)
		case *Call:
			if _, isBuiltin := builtins[x.Callee.Name]; !isBuiltin {
				calls = true
			}
			for _, a := range x.Args {
				walk(a)
			}
		case *Unary:
			walk(x.Operand)
		case *Binary:
			walk(x.Left)
			walk(x.Right)
		case *TemplateLit:
			for _, e := range x.Exprs {
				walk(e)
			}
		case *VarDecl:
			walk(x.Value)
		case *Block:
			for _, s := range x.Stmts {
				walk(s)
			}
		case *If:
			walk(x.Cond)
			walk(x.Then)
			walk(x.Else)
		case *While:
			walk(x.Cond)
			walk(x.Body)
		case *For:
			walk(x.Init)
			walk(x.Cond)
			walk(x.Post)
			walk(x.Body)
		case *Return:
			walk(x.Value)
		case *ExprStmt:
			walk(x.Expr)
		}
	}
	for _, n := range nodes {
		walk(n)
	}
	return names, calls
}

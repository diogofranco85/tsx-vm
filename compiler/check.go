package compiler

import (
	"fmt"
	"math"
)

// ModuleName is the synthesized function holding the top-level statements.
// It is the program's entry point.
const ModuleName = "<module>"

// InitName is the init function of a module in unit mode (stage 55b).
const InitName = "$init"

// symbol is a resolved variable or parameter, with the storage the codegen
// will use for it.
type symbol struct {
	Name    string
	Type    Type
	Slot    int
	Global  bool
	IsConst bool
	// owner is the function whose frame holds the slot; scope is where the
	// name was declared.
	owner *fnState
	scope *scope
	param bool
	// captured: some closure reads it as an upvalue. assigned: something
	// assigns it after its declaration. forceCell: a closure may be created
	// before the variable is initialized (a hoisted function, or a closure in
	// its own initializer), so a copy would capture nothing.
	captured, assigned, forceCell bool
	initialized                   bool
	// hoisted is the nested function declaration this name binds, if any.
	hoisted *FuncDecl
	// imported marks the local name of a binding another module exports.
	imported bool
	// mod is the module that declares it.
	mod *Module
	// linked names the .d.tsv whose compiled library holds the variable
	// (`declare const x: T;`), linkedAt where it is declared.
	linked   string
	linkedAt Pos
}

// isCell reports a variable stored in a heap cell shared by its frame and
// every closure over it (spec/types.md §7). A captured variable that is
// never assigned is copied into each closure instead.
//
// ponytail: "assigned" means anywhere, even before the capture, so a `let`
// written once before a closure reads it still gets a cell. Track the
// assignment order if the extra indirection ever shows up in a profile.
func (s *symbol) isCell() bool {
	return s != nil && !s.Global && s.captured && (s.assigned || s.forceCell)
}

// scope is one lexical level. Shadowing an outer name is allowed; redeclaring
// in the same scope is not.
//
// narrowed holds flow-sensitive refinements: inside `if (x !== null)` the
// symbol x has type `T` rather than `T | null`. A refinement belongs to the
// scope that introduced it and disappears with that scope.
type scope struct {
	names    map[string]*symbol
	order    []*symbol
	narrowed map[*symbol]Type
	parent   *scope
	// fn is the function the scope belongs to.
	fn *fnState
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

// Ref is a resolved variable reference: a local slot, a global index or,
// with Upvalue, an index into the closure's upvalues. Whether the variable
// lives in a cell is only known once its whole function has been checked,
// so codegen asks Cell() rather than reading a field fixed at resolution.
type Ref struct {
	Slot    int
	Global  bool
	Upvalue bool
	sym     *symbol
}

// Cell reports access through a heap cell.
func (r Ref) Cell() bool { return r.sym.isCell() }

// Signature is a checked function signature.
type Signature struct {
	Name   string
	Params []Type
	Result Type
	// Rest marks a last parameter that is a rest parameter.
	Rest bool
}

// Info is the output of the checker: everything codegen needs that is not in
// the AST. Keeping it separate keeps the AST free of mutable annotations.
type Info struct {
	// Libs are the compiled libraries linked into the program, in link order.
	Libs []LibUse
	// Types holds the resolved type of every expression node.
	Types map[Expr]Type
	// Refs maps each declaration and identifier use to its storage.
	Refs map[Node]Ref
	// LocalCount is the number of slots each function needs.
	LocalCount map[*FuncDecl]int
	// FuncIndex is the position of each top-level function in the bytecode
	// function table; Sigs is indexed the same way and covers every function.
	FuncIndex map[string]int
	Sigs      []Signature
	// Funcs lists every function in table order: the module, the top-level
	// declarations, then nested functions and literals as they were met.
	// FuncOf is the reverse map.
	Funcs  []*FuncDecl
	FuncOf map[*FuncDecl]int
	// Captures holds each function's upvalues, in upvalue index order.
	Captures map[*FuncDecl][]Capture
	// FuncValues maps a function literal, or a top-level function named as
	// a value, to the function table index MAKE_CLOSURE takes.
	FuncValues map[Expr]int
	// ScopeSyms lists the variables declared directly in a block, a `for`
	// or a function body (with its parameters), in declaration order, so
	// codegen can create their cells on entry.
	ScopeSyms map[Node][]*symbol
	// OptTests marks the receivers of `?.`: codegen tests each for null
	// right after evaluating it.
	OptTests map[Expr]bool
	// SelfRefs binds the name of a named function expression, in the
	// enclosing frame, so the function can call itself.
	SelfRefs map[*FuncLit]*symbol
	// Open marks a library build (`tsv build --lib`): the program is linked into
	// another one, so a class's index is written as a marker the linker maps.
	Open bool
	// Units marks a unit-mode build (stage 55b): the JSON schemas it writes
	// carry a marker, so Split and LinkUnits can renumber the types they name.
	Units bool
	// Inits holds the functions that stand for the top-level code of a module:
	// <module> (module key "") and, in unit mode, one $init per module (its
	// key).
	Inits map[*FuncDecl]string
	// Globals names the module-level variables, by global index; GlobalSyms
	// holds their symbols, so `tsv dev` can compare their types.
	Globals    []string
	GlobalSyms []*symbol
	// Literals describes each enum and literal alias with its values (dev).
	Literals []string
	// Parent is the function a nested declaration or literal sits in, which
	// gives `tsv dev` a name for it that survives edits elsewhere.
	Parent map[*FuncDecl]*FuncDecl
	// UsesAsync: the program has async code, so loops get YIELD.
	UsesAsync bool
	// Module is the synthesized entry function. It is always index 0.
	Module *FuncDecl
	// LocalNames names each function's local slots, parameters first.
	LocalNames map[*FuncDecl][]string
	// Lowered says how each library call, property and constant compiles.
	Lowered map[Expr]*Lowering
	// Called is the function table index each call of a declared top-level
	// function resolved to: a name is only unique inside its module.
	Called map[*Call]int
	// Classes lists every class, bases before subclasses.
	Classes []*classInfo
	// Access says how each property read, method call, `new` and
	// `super(...)` compiles.
	Access map[Expr]*Access
	// Bound holds each method used as a value.
	Bound map[*Member]*Bound
	// Shapes is the runtime shape of each object literal.
	Shapes map[*ObjectLit]Type
	// Spreads is how an object literal with `...o` entries is built.
	Spreads map[*ObjectLit]*spreadPlan
	// InstanceOf is the class tested by each `instanceof`.
	InstanceOf map[*Binary]Type
	// Casts is the class each checked downcast `as` tests.
	Casts map[*AsExpr]Type
	// ToStrings is the `toString()` call that prints an object in a
	// template or String().
	ToStrings map[Expr]*Call
	// Exhaustive marks each switch proven to run a clause for every value:
	// it has a default, or its cases cover a finite scrutinee.
	Exhaustive map[*Switch]bool
	// TypeOfs is the kind each `typeof x === "kind"` tests, with x.
	TypeOfs map[*Binary]TypeOfTest
	// SwitchBase is the primitive type each switch compares; CaseConsts
	// the literal of each constant case.
	SwitchBase map[*Switch]Type
	CaseConsts map[*Case]Type
	// Desugar is the expression a pipe or a postfix `?` stands for.
	Desugar map[Expr]Expr
	// ArgOrder is, for a call whose named arguments were reordered, the
	// arguments in source order, keyed by the first argument after reordering.
	ArgOrder map[Expr][]Expr
	// Matches is the plan of each `match`.
	Matches map[*Match]*MatchPlan
	// Metas holds, per decorated class or class with constructor
	// parameters, what the metadata table is built from (stage 18).
	Metas map[*classInfo]*classMeta
	// Insts records the generic and the arguments of each class and
	// interface instance, for the type descriptors.
	Insts map[Type]instRec
}

// Capture is one upvalue: the enclosing frame's local slot (FromLocal) or
// the enclosing function's upvalue at Index, for variable sym.
type Capture struct {
	FromLocal bool
	Index     int
	sym       *symbol
}

// Cell reports a capture of a cell rather than of a value.
func (c Capture) Cell() bool { return c.sym.isCell() }

// fnState is what the checker tracks for the function being checked. A
// nested function or literal links to the enclosing one through parent.
type fnState struct {
	decl   *FuncDecl
	parent *fnState
	// result is the declared or contextual return type; with infer set it
	// is inferred from the returns instead (inferred tells whether one was
	// seen yet).
	result          Type
	infer, inferred bool
	nextSlot        int
	maxSlot         int
	loopDepth       int
	switchDepth     int
	localNames      []string
	captures        []Capture
	upIndex         map[*symbol]int
	// hint is the return type the context expects of an arrow, or
	// TypeInvalid.
	hint Type
	// hoistedIn is the block scope a nested function declaration is hoisted
	// to: its closure is created when that block starts.
	hoistedIn *scope
}

type checker struct {
	// hintCall is the generic call whose result the context types as
	// hintType: the type arguments the arguments leave open come from it.
	hintCall *Call
	hintType Type
	// inferRes/inferWant carry that hint from genericCall into inferArgs.
	inferRes  *TypeNode
	inferWant Type

	file string
	info *Info
	// devirt are the virtual calls devirtualize may make direct.
	devirt []devirtSite
	generics
	// di is what the dependency-injection pass collects (check_di.go).
	di diState

	funcs   map[string]*FuncDecl
	aliases map[string]*AliasDecl
	// resolving guards alias resolution against cycles.
	resolving map[string]bool
	// globals is the module scope; every function body sees it.
	globals *scope
	// assignedNames are the names assigned anywhere in a module, and
	// closureAssigned those assigned inside one of its nested functions or
	// literals. Both are per module and by name: shadowing makes them
	// conservative, never wrong, and another module's names never leak in.
	assignedNames, closureAssigned map[*Module]map[string]bool

	fn    *fnState
	scope *scope

	// named holds the interface and class types; ifaces and classes their
	// declarations.
	named   map[string]Type
	ifaces  map[string]*InterfaceDecl
	classes map[string]*classInfo
	enums   map[string]*enumInfo
	// missing remembers what a non-exhaustive switch left uncovered, per
	// variable it narrowed, and switchMissing per switch, for diagnostics.
	missing       map[*symbol]missingInfo
	switchMissing map[*Switch]string
	// userMethods names every method a class or interface declares, so a
	// call through one is known to possibly run user code.
	userMethods map[string]bool
	// class is the class whose code is being checked, for access control;
	// ctorOf is set while its constructor is checked; inStatic inside a
	// static method.
	class    *classInfo
	ctorOf   *classInfo
	inStatic bool
	// writing is the member being assigned by a plain `o.x = v`, which may
	// be a setter without a getter.
	writing *Member

	// Modules (check_module.go): env is the name environment of the module
	// being checked, envs finds the environment of the module that declares
	// whatever stands at a position, stdEnv is the one the library templates
	// are checked in, modFn the frame the modules' top-level code shares.
	env        *modEnv
	envs       map[int]*modEnv
	stdEnv     *modEnv
	modFn      *fnState
	mods       []*Module
	allClasses []*classInfo
	// natives are the signatures of the standard library's host functions.
	natives map[*FuncDecl]Signature
	// seedGlobals maps the global names of a running program (`tsv repl`) to
	// their index; nil in a normal check.
	seedGlobals map[string]int
	// inputStarts are the lines (of the entry) where a `tsv repl` input
	// begins; nil in a normal check.
	inputStarts []int
	// units: the round is compiled in unit mode (checkOpts.units).
	units bool
}

// newInput reports that a `tsv repl` input begins between statements prev and
// next of the entry module's top level.
func (c *checker) newInput(prev, next Stmt) bool {
	if len(c.inputStarts) == 0 || c.scope != c.globals || c.env == nil || c.env.mod != c.mods[len(c.mods)-1] {
		return false
	}
	for _, b := range c.inputStarts {
		if b > prev.Position().Line && b <= next.Position().Line {
			return true
		}
	}
	return false
}

// isInit reports whether fn is the function holding a module's top-level code.
func (c *checker) isInit(fn *FuncDecl) bool {
	_, ok := c.info.Inits[fn]
	return ok
}

// register appends a function to the table and returns its index.
// setParent records the function being checked as the one fn is nested in.
func (c *checker) setParent(fn *FuncDecl) {
	if c.fn != nil && c.fn.decl != nil {
		c.info.Parent[fn] = c.fn.decl
	}
}

func (c *checker) register(fn *FuncDecl, sig Signature) int {
	idx := len(c.info.Funcs)
	c.info.Funcs = append(c.info.Funcs, fn)
	c.info.FuncOf[fn] = idx
	c.info.Sigs = append(c.info.Sigs, sig)
	return idx
}

// collectAssignments fills assignedNames, closureAssigned and userMethods,
// per module (names assigned) and over every module at once (userMethods).
func (c *checker) collectAssignments(mods []*Module) {
	c.userMethods = map[string]bool{}
	c.assignedNames = map[*Module]map[string]bool{}
	c.closureAssigned = map[*Module]map[string]bool{}
	for _, m := range mods {
		var nodes []Node
		f := m.File
		nodes = append(nodes, &Block{Stmts: f.Stmts})
		for _, fn := range f.Funcs {
			switch {
			case fn.ExprBody != nil:
				nodes = append(nodes, fn.ExprBody)
			case fn.Body != nil:
				nodes = append(nodes, fn.Body)
			}
		}
		for _, d := range f.Interfaces {
			for _, p := range d.Props {
				c.userMethods[p.Name] = c.userMethods[p.Name] || p.Method
			}
		}
		for _, d := range f.Classes {
			if d.Ctor != nil {
				nodes = append(nodes, d.Ctor.Body)
			}
			for _, mem := range d.Members {
				switch {
				case mem.Fn != nil && mem.Fn.Body != nil:
					nodes = append(nodes, mem.Fn.Body)
					c.userMethods[mem.Name] = true
				case mem.Fn != nil:
					c.userMethods[mem.Name] = true
				case mem.Value != nil:
					nodes = append(nodes, mem.Value)
				}
			}
		}
		k := c.assignKey(m)
		names, _ := c.effectsOf(nodes...)
		c.assignedNames[k] = mergeSet(c.assignedNames[k], names)
		var inner []Node
		walkFuncs(func(fn *FuncDecl) {
			inner = append(inner, &FuncLit{Fn: fn})
		}, nodes...)
		closure, _ := c.effectsOf(inner...)
		c.closureAssigned[k] = mergeSet(c.closureAssigned[k], closure)
	}
}

// assignKey is the module the assignment sets of m are kept under. The
// standard library shares one: its generic functions are checked in the
// prelude's environment, whatever module declared them.
// ponytail: std modules share names among themselves (conservative only);
// split them when a library module's narrowing is lost to another's names.
func (c *checker) assignKey(m *Module) *Module {
	if m.Std {
		return c.stdEnv.mod
	}
	return m
}

func mergeSet(dst, src map[string]bool) map[string]bool {
	if dst == nil {
		return src
	}
	for n := range src {
		dst[n] = true
	}
	return dst
}

func (c *checker) errAt(p Pos, format string, args ...any) *Error {
	file := c.file
	if p.File != 0 {
		file = fileName(p.File)
	}
	return newError(file, p.Line, p.Col, format, args...)
}

// --- types ---

// resolve turns a written type into a Type. A union is flattened, through
// aliases, so `null | null` is just `null`.
func (c *checker) resolve(n *TypeNode) (Type, error) {
	t, err := c.resolveNode(n)
	if err == nil && typeSize(t) > maxTypeSize {
		return TypeInvalid, c.errAt(n.Pos, "type is too large to expand (more than %d nodes once aliases and generics are written out)", maxTypeSize)
	}
	return t, err
}

func (c *checker) resolveNode(n *TypeNode) (Type, error) {
	switch {
	case n.Known != TypeInvalid:
		return n.Known, nil
	case n.Literal != nil:
		t, _ := literalNode(n.Literal)
		return t, nil
	case n.IsFunc:
		return c.resolveFunc(n)
	case n.IsObject:
		return c.resolveObjectNode(n)
	case n.IsTuple:
		return c.resolveTuple(n)
	case n.Keyof != nil:
		return c.resolveKeyof(n)
	case n.IndexObj != nil:
		return c.resolveIndexed(n)
	case n.Elem != nil:
		elem, err := c.resolve(n.Elem)
		if err != nil {
			return TypeInvalid, err
		}
		if elem == TypeVoid {
			return TypeInvalid, c.errAt(n.Elem.Pos, "'void' cannot be an array element type")
		}
		if n.Readonly {
			return ReadonlyArrayOf(elem), nil
		}
		return ArrayOf(elem), nil
	case n.Members == nil:
		return c.resolveName(n)
	}
	var ms []Type
	for _, m := range n.Members {
		t, err := c.resolve(m)
		if err != nil {
			return TypeInvalid, err
		}
		if t == TypeVoid {
			return TypeInvalid, c.errAt(m.Pos, "'void' cannot be part of a union")
		}
		ms = append(ms, t)
	}
	u := UnionOf(ms)
	if err := c.checkUnion(n, u); err != nil {
		return TypeInvalid, err
	}
	return u, nil
}

// resolveFunc resolves `(a: A) => R`.
func (c *checker) resolveFunc(n *TypeNode) (Type, error) {
	params := make([]Type, len(n.Params))
	for i, pn := range n.Params {
		t, err := c.resolve(pn)
		if err != nil {
			return TypeInvalid, err
		}
		params[i] = t
	}
	result, err := c.resolve(n.Result)
	if err != nil {
		return TypeInvalid, err
	}
	if len(params) > math.MaxUint8-1 {
		return TypeInvalid, c.errAt(n.Pos, "a function type takes at most %d parameters", math.MaxUint8-1)
	}
	if n.Rest {
		last := params[len(params)-1]
		if last.IsNullable() || !(last.IsArray() || last.IsTuple()) {
			return TypeInvalid, c.errAt(n.Params[len(params)-1].Pos, "the rest parameter of a function type must have an array or tuple type, found %s", last)
		}
		return RestFuncOf(params, result), nil
	}
	return FuncOf(params, result), nil
}

func (c *checker) resolveName(tn *TypeNode) (Type, error) {
	if t, ok := c.tenv[tn.Name]; ok && len(tn.Args) == 0 {
		return t, nil
	}
	if tn.Name == "$any" && c.env != nil && c.env.mod.Std {
		return typeOpaque, nil
	}
	if tn.Name == "Parameters" && len(tn.Args) == 1 && !c.isGenericName("Parameters") && c.aliases["Parameters"] == nil {
		return c.resolveParameters(tn)
	}
	if tn.Name == "Promise" {
		return c.resolvePromise(tn)
	}
	if tn.Name == "$Promisified" && len(tn.Args) == 1 && c.env != nil && c.env.mod.Std {
		return c.resolvePromisified(tn)
	}
	if (tn.Name == "$awaited" || tn.Name == "$elem") && len(tn.Args) == 1 && c.env != nil && c.env.mod.Std {
		return c.resolvePseudo(tn)
	}
	if (tn.Name == "$params" && len(tn.Args) == 1 || tn.Name == "$cat" && len(tn.Args) == 2) && c.env != nil && c.env.mod.Std {
		return c.resolveRoute(tn)
	}
	if (tn.Name == "ReadonlyArray" || tn.Name == "Readonly") && len(tn.Args) == 1 {
		return c.resolveReadonly(tn)
	}
	if len(tn.Args) > 0 || c.isGenericName(tn.Name) {
		if params := c.typeParamsOf(tn.Name); len(tn.Args) == 0 && !allDefaults(params) {
			return TypeInvalid, c.errAt(tn.Pos, "generic type %q needs type arguments, e.g. '%s<%s>'", tn.Name, tn.Name, params[0].Name)
		}
		return c.resolveGeneric(tn)
	}
	if t, ok := builtinTypes[tn.Name]; ok {
		return t, nil
	}
	if t, ok := c.named[tn.Name]; ok {
		return t, nil
	}
	if e, ok := c.enums[tn.Name]; ok {
		return e.typ, nil
	}
	a, ok := c.aliases[tn.Name]
	if !ok {
		if _, banned := rejected[tn.Name]; banned {
			return TypeInvalid, c.errAt(tn.Pos, "%s", rejected[tn.Name])
		}
		if tn.Name == "Array" {
			return TypeInvalid, c.errAt(tn.Pos, "'Array' needs an element type, e.g. 'Array<number>'")
		}
		return TypeInvalid, c.errAt(tn.Pos, "unknown type %q", tn.Name)
	}
	return c.resolveAlias(a)
}

func (c *checker) resolveAlias(a *AliasDecl) (Type, error) {
	key := "type " + declKey(a.Pos, a.Name)
	if c.resolving[key] {
		return TypeInvalid, c.errAt(a.NamePos, "type %q refers to itself", a.Name)
	}
	c.resolving[key] = true
	defer delete(c.resolving, key)
	// The alias means what its own module's names say, not the importer's.
	defer c.inDecl(a.Pos)()
	return c.resolve(a.Type)
}

// optionalParam applies a parameter's default (checked against t) or its '?'
// (which makes the type nullable) to its declared type t.
func (c *checker) optionalParam(p Param, t Type) (Type, error) {
	if p.Default != nil && !isThisDefault(p) {
		got, err := c.expect(p.Default, t)
		if err != nil {
			return t, err
		}
		if !assignable(got, t) {
			return t, c.errAt(p.Default.Position(), "the default value of %q has type %s, but the parameter is %s", p.Name, got, t)
		}
	} else if p.Optional && !isThisDefault(p) {
		t = t.OrNull()
	}
	return t, nil
}

func lastIsRest(params []Param) bool { return len(params) > 0 && params[len(params)-1].Rest }

func (c *checker) signature(fn *FuncDecl) (Signature, error) {
	sig := Signature{Name: fn.Name, Params: make([]Type, len(fn.Params)), Rest: lastIsRest(fn.Params)}
	for i, p := range fn.Params {
		t, err := c.resolve(p.Type)
		if err != nil {
			return sig, err
		}
		if t == TypeVoid {
			return sig, c.errAt(p.Pos, "parameter %q cannot have type 'void'", paramLabel(p.Name))
		}
		if err := c.restType(p, t); err != nil {
			return sig, err
		}
		if t, err = c.optionalParam(p, t); err != nil {
			return sig, err
		}
		sig.Params[i] = t
	}
	result, err := c.resolve(fn.Result)
	if err != nil {
		return sig, err
	}
	if !fn.Gen {
		if err := c.checkAsyncResult(fn, result); err != nil {
			return sig, err
		}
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

// checkFunc checks a top-level function or the module.
func (c *checker) checkFunc(fn *FuncDecl) error {
	defer c.inDecl(fn.Pos)()
	sig := c.info.Sigs[c.info.FuncOf[fn]]
	c.fn = &fnState{decl: fn, result: bodyResult(fn, sig.Result), upIndex: map[*symbol]int{}}
	if c.isInit(fn) {
		// The module's own top-level declarations live in the globals scope
		// itself, so functions see them.
		c.scope = c.globals
		c.globals.fn = c.fn
	} else {
		c.scope = newScope(c.globals)
		c.scope.fn = c.fn
	}
	return c.body(fn, sig)
}

// body checks a function's parameters and body in the current c.fn and
// c.scope, and records its frame layout.
func (c *checker) body(fn *FuncDecl, sig Signature) error {
	if fn.Gen {
		if err := c.wrapGenerator(fn, sig); err != nil {
			return err
		}
	}
	for i := range fn.Params {
		p := &fn.Params[i]
		// A method's receiver is a typed, immutable parameter.
		sym := c.declare(p, p.Name, sig.Params[i], fn.Method && i == 0)
		sym.param = true
	}
	if fn.ExprBody != nil {
		if err := c.exprBody(fn); err != nil {
			return err
		}
	} else {
		if err := c.checkStmts(fn.Body.Stmts); err != nil {
			return err
		}
		// A non-void function must return on every path. The VM has no
		// implicit return value, so this is a soundness requirement, not a
		// style rule.
		if result := c.fn.result; !fn.Extern && (c.fn.inferred || !c.fn.infer) {
			if result != TypeVoid && !(fn.GenBody && result == TypeNull) && !c.alwaysReturns(fn.Body) {
				if err := c.notExhaustive(fn.Body); err != nil {
					return err
				}
				return c.errAt(fn.NamePos, "%s must return a value of type %s on every path", fnLabel(fn), result)
			}
		}
	}
	if !c.isInit(fn) {
		c.info.ScopeSyms[fn] = c.scope.order
	}
	c.info.LocalCount[fn] = c.fn.maxSlot
	c.info.LocalNames[fn] = c.fn.localNames
	c.info.Captures[fn] = c.fn.captures
	return nil
}

// fnLabel names a function in a diagnostic.
func fnLabel(fn *FuncDecl) string {
	switch {
	case fn.Arrow && fn.Name == anonymous:
		return "the arrow function"
	case fn.Arrow:
		return fmt.Sprintf("arrow function %q", fn.Name)
	case fn.Name == anonymous:
		return "the function expression"
	case fn.Method:
		return fmt.Sprintf("method %q", fn.Name)
	}
	return fmt.Sprintf("function %q", fn.Name)
}

// declare binds a name in the current scope. Top-level declarations of the
// module become globals; everything else gets a local slot.
func (c *checker) declare(node Node, name string, t Type, isConst bool) *symbol {
	sym := &symbol{Name: name, Type: t, IsConst: isConst, owner: c.fn, scope: c.scope, initialized: true,
		assigned: c.assignedNames[c.assignKey(c.env.mod)][name], mod: c.assignKey(c.env.mod)}
	if c.scope == c.globals {
		sym.Global = true
		gname := c.globalName(name)
		if i, seeded := c.seedGlobals[gname]; seeded && c.info.GlobalSyms[i] == nil {
			sym.Slot = i
			c.info.GlobalSyms[i] = sym
		} else {
			sym.Slot = len(c.info.Globals)
			c.info.Globals = append(c.info.Globals, gname)
			c.info.GlobalSyms = append(c.info.GlobalSyms, sym)
		}
	} else {
		f := c.fn
		sym.Slot = f.nextSlot
		f.localNames = append(f.localNames, name)
		f.nextSlot++
		if f.nextSlot > f.maxSlot {
			f.maxSlot = f.nextSlot
		}
	}
	c.scope.names[name] = sym
	c.scope.order = append(c.scope.order, sym)
	c.info.Refs[node] = Ref{Slot: sym.Slot, Global: sym.Global, sym: sym}
	return sym
}

// refTo resolves a use of sym from the current function. A local of an
// enclosing function becomes an upvalue of every function in between.
func (c *checker) refTo(sym *symbol) Ref {
	if sym.Global || sym.owner == c.fn {
		return Ref{Slot: sym.Slot, Global: sym.Global, sym: sym}
	}
	return Ref{Slot: c.capture(c.fn, sym), Upvalue: true, sym: sym}
}

// capture returns sym's upvalue index in f, adding it (and the upvalues
// of the functions in between) on first use.
func (c *checker) capture(f *fnState, sym *symbol) int {
	if idx, ok := f.upIndex[sym]; ok {
		return idx
	}
	sym.captured = true
	cp := Capture{FromLocal: true, Index: sym.Slot, sym: sym}
	if f.parent != sym.owner {
		cp = Capture{Index: c.capture(f.parent, sym), sym: sym}
	} else if !sym.initialized || (f.hoistedIn != nil && f.hoistedIn == sym.scope && !sym.param) {
		// The closure is made before the variable holds its value: a copy
		// would capture nothing, so share a cell that is filled later.
		sym.forceCell = true
	}
	idx := len(f.captures)
	f.captures = append(f.captures, cp)
	f.upIndex[sym] = idx
	return idx
}

// pushScope enters a nested scope. Slots are not reused when the scope ends:
// a few wasted slots are cheaper than a liveness analysis in the MVP.
//
// ponytail: slot reuse skipped, add when a function needs more than a few
// dozen locals and frame size starts to matter.
func (c *checker) pushScope() func() {
	c.scope = newScope(c.scope)
	c.scope.fn = c.fn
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
	names, calls := c.effectsOf(nodes...)
	for name := range names {
		if sym, ok := c.scope.lookup(name); ok {
			c.invalidate(sym)
		}
	}
	if calls {
		c.invalidateCalls()
	}
}

// invalidateCalls drops what a call to user code may break: the
// refinements of mutable globals and of every variable some closure assigns.
func (c *checker) invalidateCalls() {
	for cur := c.scope; cur != nil; cur = cur.parent {
		for sym := range cur.narrowed {
			if c.callMayAssign(sym) {
				cur.narrowed[sym] = sym.Type
			}
		}
	}
}

func (c *checker) callMayAssign(sym *symbol) bool {
	return (sym.Global && !sym.IsConst) || c.closureAssigned[sym.mod][sym.Name]
}

// survivors removes from refs what an AST region may break.
func (c *checker) survivors(refs map[*symbol]Type, nodes ...Node) map[*symbol]Type {
	names, calls := c.effectsOf(nodes...)
	out := map[*symbol]Type{}
	for sym, t := range refs {
		if names[sym.Name] || (calls && c.callMayAssign(sym)) {
			continue
		}
		out[sym] = t
	}
	return out
}

// checkStmts checks a statement list in the current scope. Nested function
// declarations are hoisted: their names are bound before the first
// statement, so siblings can call each other in any order.
func (c *checker) checkStmts(stmts []Stmt) error {
	for _, s := range stmts {
		fs, ok := s.(*FuncStmt)
		if !ok {
			continue
		}
		if err := c.hoist(fs.Fn); err != nil {
			return err
		}
	}
	for i, s := range stmts {
		if i > 0 && c.newInput(stmts[i-1], s) {
			// `tsv repl`: the previous input may have stopped anywhere (a throw)
			// and the event loop ran between inputs, which can assign any
			// global, like an await: start from the declared types.
			c.globals.narrowed = map[*symbol]Type{}
		}
		if err := c.stmt(s); err != nil {
			return err
		}
		if c.exits(s) {
			if next := nextStatement(stmts[i+1:]); next != nil && !c.newInput(s, next) {
				return c.errAt(next.Position(), "unreachable code")
			}
		}
	}
	for _, s := range stmts {
		if fs, ok := s.(*FuncStmt); ok {
			if err := c.nested(fs.Fn, c.scope); err != nil {
				return err
			}
		}
	}
	return nil
}

// hoist declares a nested function's name with its signature.
func (c *checker) hoist(fn *FuncDecl) error {
	if _, exists := c.scope.names[fn.Name]; exists {
		return c.errAt(fn.NamePos, "%q is already declared in this scope", fn.Name)
	}
	if err := c.checkParamNames(fn); err != nil {
		return err
	}
	sig, err := c.signature(fn)
	if err != nil {
		return err
	}
	c.register(fn, sig)
	c.setParent(fn)
	sym := c.declare(fn, fn.Name, sig.Func(), true)
	sym.hoisted = fn
	return nil
}

func (c *checker) stmt(s Stmt) error {
	switch x := s.(type) {
	case *VarDecl:
		return c.varDecl(x)

	case *Block:
		pop := c.pushScope()
		defer pop()
		if err := c.checkStmts(x.Stmts); err != nil {
			return err
		}
		c.info.ScopeSyms[x] = c.scope.order
		return nil

	case *FuncStmt:
		// Checked at the end of its block, once every sibling is declared.
		return nil

	case *ClassStmt:
		return c.classStmt(x)

	case *InitField:
		return c.initFieldStmt(x)

	case *If:
		return c.ifStmt(x)

	case *While:
		// The next iteration sees what the body assigned, so the loop starts
		// without the refinements its own body may break.
		c.invalidateEffects(x.Cond, x.Body)
		if err := c.condition(x.Cond, "while"); err != nil {
			return err
		}
		c.fn.loopDepth++
		defer func() { c.fn.loopDepth-- }()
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
		c.fn.loopDepth++
		defer func() { c.fn.loopDepth-- }()
		if err := c.branch(x.Body, whenTrue); err != nil {
			return err
		}
		if x.Post != nil {
			if _, err := c.expr(x.Post); err != nil {
				return err
			}
		}
		c.info.ScopeSyms[x] = c.scope.order
		return nil

	case *ForOf:
		return c.forOf(x)

	case *DoWhile:
		return c.doWhile(x)

	case *Throw:
		return c.throwStmt(x)

	case *Try:
		return c.tryStmt(x)

	case *Return:
		return c.returnStmt(x)

	case *Break:
		if c.fn.loopDepth == 0 && c.fn.switchDepth == 0 {
			return c.errAt(x.Pos, "'break' outside of a loop or switch")
		}
		return nil

	case *Switch:
		return c.switchStmt(x)

	case *Continue:
		if c.fn.loopDepth == 0 {
			return c.errAt(x.Pos, "'continue' outside of a loop")
		}
		return nil

	case *ExprStmt:
		if y, ok := x.Expr.(*YieldExpr); ok && y.Delegate {
			return c.yieldFrom(x, y)
		}
		_, err := c.expr(x.Expr)
		return err

	default:
		return c.errAt(s.Position(), "internal error: unchecked statement %T", s)
	}
}

// forOf checks `for (const x of xs)`. The element variable is scoped to the
// loop, like the three-clause for's `let`.
func (c *checker) forOf(x *ForOf) error {
	pop := c.pushScope()
	defer pop()
	c.invalidateEffects(x.Body)
	t, err := c.value(x.Iter, "'for...of'")
	if err != nil {
		return err
	}
	if x.Await {
		return c.forIterator(x, t)
	}
	elem := TypeInvalid
	if coll := c.stdCollection(t); coll == "URLSearchParams" || coll == "Headers" {
		// These yield their [name, value] entries: the loop walks the
		// snapshot array entries() builds. A Map and a Set are iterables
		// (iterator()) and take the generic path below.
		method := "entries"
		m := &Member{Pos: x.Iter.Position(), Object: x.Iter, Name: method, NamePos: x.Iter.Position()}
		call := &Call{Pos: x.Iter.Position(), Callee: m}
		got, err := c.objectMethodCall(call, m, t)
		if err != nil {
			return err
		}
		c.info.Types[call] = got
		x.Iter, t = call, got
	}
	if isBytes(t) {
		// A Uint8Array yields its bytes: the loop walks the snapshot array
		// that values() builds, as it does for a Map or a Set.
		m := &Member{Pos: x.Iter.Position(), Object: x.Iter, Name: "values", NamePos: x.Iter.Position()}
		call := &Call{Pos: x.Iter.Position(), Callee: m}
		got, err := c.objectMethodCall(call, m, t)
		if err != nil {
			return err
		}
		c.info.Types[call] = got
		x.Iter, t = call, got
	}
	switch {
	case t.IsArray():
		elem = t.Elem()
	case t.IsTuple():
		elem = tupleElem(t)
	case t == TypeString:
		// A string yields its code points, as in JavaScript (D-21h);
		// length and indices stay UTF-16.
		m := &Member{Pos: x.Iter.Position(), Object: &Checked{Inner: x.Iter, Type: t}, Name: "codePoints", NamePos: x.Iter.Position()}
		call := &Call{Pos: x.Iter.Position(), Callee: m}
		got, err := c.expr(call)
		if err != nil {
			return err
		}
		x.Iter, elem = call, got.Elem()
	case c.iterates(t) || c.isGenerator(t):
		return c.forIterator(x, t)
	default:
		return c.errAt(x.Iter.Position(), "'for...of' needs an array, a string or an iterable (a value with an 'iterator()' method), found %s", t)
	}
	c.declare(x, x.Name, elem, x.IsConst)
	c.fn.loopDepth++
	defer func() { c.fn.loopDepth-- }()
	if err := c.branch(x.Body, nil); err != nil {
		return err
	}
	c.info.ScopeSyms[x] = c.scope.order
	return nil
}

// ifStmt narrows each branch by what its condition proves. When one branch
// always leaves (`if (x === null) return`), what the other branch proves
// holds for the rest of the enclosing block.
func (c *checker) ifStmt(x *If) error {
	if err := c.condition(x.Cond, "if"); err != nil {
		return err
	}
	whenTrue, whenFalse := c.facts(x.Cond, true), c.facts(x.Cond, false)
	// In an instantiated generic a branch the type arguments make
	// unreachable (a variable narrowed to never) is dropped, not checked.
	if c.cur != nil {
		if deadFacts(whenTrue) {
			x.Then = &Block{Pos: x.Then.Position(), Dead: true}
		}
		if x.Else != nil && deadFacts(whenFalse) {
			x.Else = &Block{Pos: x.Else.Position(), Dead: true}
		}
	}
	if err := c.branch(x.Then, whenTrue); err != nil {
		return err
	}
	if x.Else != nil {
		if err := c.branch(x.Else, whenFalse); err != nil {
			return err
		}
	}
	switch {
	case c.exits(x.Then) && (x.Else == nil || !c.exits(x.Else)):
		c.narrow(c.survivors(whenFalse, x.Else))
	case x.Else != nil && c.exits(x.Else) && !c.exits(x.Then):
		c.narrow(c.survivors(whenTrue, x.Then))
	}
	return nil
}

// deadFacts reports a refinement that leaves a variable with no value.
func deadFacts(refs map[*symbol]Type) bool {
	for _, t := range refs {
		if t == TypeNever {
			return true
		}
	}
	return false
}

// branch checks a statement used as a loop or branch body, with the given
// refinements in force. A bare declaration there would be unreachable by any
// later code, so it is rejected.
func (c *checker) branch(s Stmt, refs map[*symbol]Type) error {
	switch s.(type) {
	case *VarDecl, *FuncStmt:
		return c.errAt(s.Position(), "a declaration cannot be the body of 'if', 'while' or 'for'; use a block")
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
	case *Member:
		// A boolean discriminant tested on its own, `if (r.ok)`, is
		// `r.ok === true`. Only a discriminant counts: the condition is
		// already boolean, so this is never truthiness.
		if sym, prop, ok := c.discriminant(x); ok {
			isTrue := literalType(litInfo{base: TypeBool, b: true})
			out[sym] = UnionOf(discriminantSplit(c.flowType(sym), prop, isTrue, want))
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
		case KwInstanceof:
			if id, ok := x.Left.(*Ident); ok {
				if sym, found := c.scope.lookup(id.Name); found {
					out[sym] = narrowInstance(c.flowType(sym), c.info.InstanceOf[x], want)
				}
			}
		case PuncStrictEq, PuncStrictNe:
			if sym, t, ok := c.unionFact(x, (x.Op == PuncStrictEq) == want); ok {
				out[sym] = t
				break
			}
			sym, ok := c.nullTest(x)
			if !ok {
				break
			}
			isNull := (x.Op == PuncStrictEq) == want
			if isNull {
				out[sym] = TypeNull
			} else {
				out[sym] = c.flowType(sym).NonNull()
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
	if !ok || !c.flowType(sym).IsNullable() {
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
	if _, isClass := c.classes[d.Name]; isClass && c.scope == c.globals {
		return c.errAt(d.NamePos, "%q is already declared as a class", d.Name)
	}
	if _, isEnum := c.enums[d.Name]; isEnum && c.scope == c.globals {
		return c.errAt(d.NamePos, "%q is already declared as an enum", d.Name)
	}

	var declared Type
	if d.Declared != nil {
		var err error
		if declared, err = c.resolve(d.Declared); err != nil {
			return err
		}
		if declared == TypeVoid {
			return c.errAt(d.NamePos, "variable %q cannot have type 'void'", d.Name)
		}
	}
	if d.Extern {
		sym := c.declare(d, d.Name, declared, d.IsConst)
		sym.linked, sym.linkedAt = d.Linked, d.NamePos
		return nil
	}
	// An annotated function literal may call itself by the name it is being
	// bound to, as in TypeScript; the name exists before the value does.
	var early *symbol
	if lit, isLit := d.Value.(*FuncLit); isLit {
		t := declared
		if d.Declared == nil {
			t = c.literalType(lit)
		}
		if t.IsFunc() {
			early = c.declare(d, d.Name, t, d.IsConst)
			early.initialized = false
		}
	}
	valueType, shaped, err := c.shapedSource(d)
	if !shaped {
		valueType, err = c.expect(d.Value, declared)
	}
	if early != nil {
		early.initialized = true
	}
	if err != nil {
		return err
	}
	if valueType == TypeVoid {
		return c.errAt(d.Value.Position(), "cannot initialize %q with a void value", d.Name)
	}

	switch {
	case d.Declared != nil:
		if declared == TypeNever && valueType != TypeNever {
			return c.neverMismatch(d, valueType)
		}
		if !c.assignableTo(valueType, declared) {
			return c.errAt(d.Value.Position(),
				"cannot assign a value of type %s to %q of type %s", valueType, d.Name, declared)
		}
	case valueType == TypeNull && !d.IsConst:
		// `let x = null` could never hold anything else, which is never what
		// was meant. TypeScript widens it to any; there is no any here.
		return c.errAt(d.NamePos, "cannot infer a type for %q from null alone; annotate it, e.g. 'let %s: string | null = null'",
			d.Name, d.Name)
	default:
		declared = inferred(valueType) // local inference: `let x = 5` is number
	}

	sym := early
	if sym == nil {
		sym = c.declare(d, d.Name, declared, d.IsConst)
	}
	// `let x: string | null = "a"` is known non-null until reassigned.
	if declared.IsNullable() && valueType != declared {
		c.scope.narrowed[sym] = valueType
	}
	if d.Using != nil {
		return c.usingDecl(d, declared)
	}
	return nil
}

func (c *checker) returnStmt(r *Return) error {
	fn := c.fn.decl
	if c.isInit(fn) {
		return c.errAt(r.Pos, "'return' is only allowed inside a function")
	}
	if c.fn.infer {
		return c.inferReturn(r)
	}
	want := c.fn.result
	if r.Value == nil {
		if fn.GenBody && want == TypeNull {
			return nil // the generator's R is null: a bare return is `return null`
		}
		if want != TypeVoid {
			return c.errAt(r.Pos, "%s must return a value of type %s", fnLabel(fn), want)
		}
		return nil
	}
	got, err := c.expect(r.Value, want)
	if err != nil {
		return err
	}
	got = c.flattened(got, want)
	// The library's own `return await f()` may return a void value.
	if want == TypeVoid && !((fn.Synthetic || fn.VoidReturn) && got == TypeVoid) {
		return c.errAt(r.Value.Position(), "%s returns void and cannot return a value", fnLabel(fn))
	}
	if want == TypeVoid {
		return nil
	}
	if !c.assignableTo(got, want) {
		return c.errAt(r.Value.Position(),
			"cannot return a value of type %s from %s of type %s", got, fnLabel(fn), want)
	}
	return nil
}

// inferReturn folds one `return` into an arrow's inferred return type. The
// returns must agree, except that null widens the type to `T | null`.
func (c *checker) inferReturn(r *Return) error {
	got, pos := TypeVoid, r.Pos
	if r.Value != nil {
		var err error
		if got, err = c.expect(r.Value, c.fn.hint); err != nil {
			return err
		}
		pos = r.Value.Position()
		got = c.flattened(got, TypeInvalid)
		if got == TypeVoid && !c.fn.decl.Synthetic {
			return c.errAt(pos, "%s cannot return a void value", fnLabel(c.fn.decl))
		}
	}
	got = inferred(got)
	if !c.fn.inferred {
		c.fn.result, c.fn.inferred = got, true
		return nil
	}
	if joined, ok := join(c.fn.result, got); ok && (got == TypeVoid) == (c.fn.result == TypeVoid) {
		c.fn.result = joined
		return nil
	}
	return c.errAt(pos, "%s returns %s here but %s earlier; annotate its return type",
		fnLabel(c.fn.decl), got, c.fn.result)
}

// join is the common type of a and b: one of them, or `T | null` when the
// other is null.
func join(a, b Type) (Type, bool) {
	switch {
	case assignable(b, a):
		return a, true
	case assignable(a, b):
		return b, true
	case a == TypeNull:
		return b.OrNull(), b != TypeVoid
	case b == TypeNull:
		return a.OrNull(), a != TypeVoid
	case a.NonNull() == b.NonNull():
		return a.OrNull(), true
	case a.classy() && b.classy(), finite(a.NonNull()) && finite(b.NonNull()) && widen(a.NonNull()) == widen(b.NonNull()):
		// Instances of different classes, or literals of one base, make a
		// union, as in TypeScript.
		return UnionOf([]Type{a, b}), true
	}
	return TypeInvalid, false
}

func (c *checker) condition(e Expr, kw string) error {
	t, err := c.expr(e)
	if err != nil {
		return err
	}
	if widen(t) != TypeBool {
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
	if c.env != nil && !c.env.mod.Std && hasOpaque(t) {
		return TypeInvalid, c.errAt(e.Position(), "this expression has a library-internal type (%s) that a program cannot hold or pass on", t)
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
	// A variable declared nullable that the flow knows is null right now:
	// say that, instead of reporting a missing member of type null.
	if id, ok := e.(*Ident); ok && t == TypeNull {
		if sym, found := c.scope.lookup(id.Name); found && sym.Type.IsNullable() {
			return TypeInvalid, c.errAt(e.Position(), "%s is always null here; assign it a value or use '??' before %s",
				describeExpr(e), op)
		}
	}
	// An operator sees a literal type as its base: `k + "!"` on k: "a".
	return widen(t), nil
}

// expect checks e where a value of type want is expected. The expectation
// only matters to an array literal, which takes its element type from the
// context, so `let xs: number[] = []` works and `[1]` fits `(number | null)[]`.
// Pass TypeInvalid for no expectation.
func (c *checker) expect(e Expr, want Type) (Type, error) {
	if call, ok := e.(*Call); ok && want != TypeInvalid && len(call.TypeArgs) == 0 {
		prevCall, prevType := c.hintCall, c.hintType
		c.hintCall, c.hintType = call, want
		defer func() { c.hintCall, c.hintType = prevCall, prevType }()
	}
	if lt, ok := literalNode(e); ok && want != TypeInvalid {
		if t, err := c.expr(e); err != nil {
			return t, err
		}
		// A literal takes its literal type where the context lists it, as in
		// TS: `let k: "a" | "b" = "a"`. Enum members never come from a plain
		// literal; enums are nominal.
		if containsType(want.parts(), lt) {
			c.info.Types[e] = lt
			return lt, nil
		}
		return c.info.Types[e], nil
	}
	if tr, isTok := e.(*TokenRef); isTok {
		t, err := c.tokenRef(tr, want)
		if err != nil {
			return TypeInvalid, err
		}
		c.info.Types[e] = t
		return t, nil
	}
	if cond, isCond := e.(*Cond); isCond && want != TypeInvalid {
		t, err := c.conditional(cond, want)
		if err != nil {
			return TypeInvalid, err
		}
		c.info.Types[e] = t
		return t, nil
	}
	if t, ok, err := c.expectScoped(e, want); ok || err != nil {
		if err != nil {
			return TypeInvalid, err
		}
		c.info.Types[e] = t
		return t, nil
	}
	if ol, isObj := e.(*ObjectLit); isObj {
		t, err := c.objectLit(ol, want)
		if err != nil {
			return TypeInvalid, err
		}
		c.info.Types[e] = t
		return t, nil
	}
	if fl, isFunc := e.(*FuncLit); isFunc {
		ctx := soleFunc(want.NonNull())
		t, err := c.funcLit(fl, ctx)
		if err != nil {
			return TypeInvalid, err
		}
		c.info.Types[e] = t
		return t, nil
	}
	lit, ok := e.(*ArrayLit)
	if ok {
		want = c.arrayOfUnion(want)
	}
	if ok && hasSpread(lit) && want.NonNull().IsArray() {
		t, err := c.spreadLit(lit, want.NonNull().Elem())
		if err != nil {
			return TypeInvalid, err
		}
		c.info.Types[e] = t
		return t, nil
	}
	if ok && want.NonNull().IsTuple() {
		return c.tupleLit(lit, want.NonNull())
	}
	if !ok || !want.NonNull().IsArray() {
		return c.expr(e)
	}
	elem := want.NonNull().Elem()
	for i, el := range lit.Elems {
		got, err := c.expect(el, elem)
		if err != nil {
			return TypeInvalid, err
		}
		if _, packed := c.restLits[lit]; packed && !assignable(got, elem) {
			return TypeInvalid, c.restElem(lit, i, elem, got, el)
		}
		if !assignable(got, elem) {
			return TypeInvalid, c.errAt(el.Position(), "array element %d expects %s, found %s", i+1, elem, got)
		}
	}
	c.info.Types[e] = want.NonNull()
	return want.NonNull(), nil
}

// arrayOfUnion is the array member of a union of exactly one array and one
// Map (`Param[] | Map<string, Param>`, TDBC's Params), which an array literal in
// that context takes its element type from. Every other type, tuples and
// unions with other members included, is returned unchanged, so no program that
// type-checked before is typed differently.
func (c *checker) arrayOfUnion(want Type) Type {
	nn := want.NonNull()
	if !nn.IsUnion() {
		return want
	}
	var arr Type
	maps := 0
	for _, m := range nn.Members() {
		switch {
		case m.IsArray():
			if arr != TypeInvalid {
				return want
			}
			arr = m
		case c.stdCollection(m) == "Map":
			maps++
		default:
			return want
		}
	}
	if arr == TypeInvalid || maps != 1 {
		return want
	}
	return arr
}

// describeExpr names an expression in a "possibly null" diagnostic.
func describeExpr(e Expr) string {
	switch x := e.(type) {
	case *Ident:
		return "'" + x.Name + "'"
	case *Call:
		switch callee := x.Callee.(type) {
		case *Ident:
			return "the result of '" + callee.Name + "'"
		case *Member:
			return "the result of '" + callee.Name + "'"
		}
	case *Index:
		return "the element"
	case *OptChain:
		return "the result of the '?.' chain"
	case *Member:
		return "'" + x.Name + "'"
	}
	return "the value"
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
		return TypeBigInt, nil
	case *TemplateLit:
		return c.template(x)
	case *Ident:
		return c.ident(x)
	case *Unary:
		return c.unary(x)
	case *Binary:
		return c.binary(x)
	case *Assign:
		return c.assign(x)
	case *Update:
		return c.update(x)
	case *Call:
		return c.call(x)
	case *Member:
		return c.member(x)
	case *Index:
		return c.index(x)
	case *ArrayLit:
		return c.arrayLit(x)
	case *Cond:
		return c.conditional(x, TypeInvalid)
	case *FuncLit:
		return c.funcLit(x, TypeInvalid)
	case *OptChain:
		return c.optChain(x)
	case *ObjectLit:
		return c.objectLit(x, TypeInvalid)
	case *ThisExpr:
		return c.thisExpr(x)
	case *SuperExpr:
		return c.superExpr(x)
	case *NewExpr:
		return c.newExpr(x)
	case *AsExpr:
		return c.asExpr(x)
	case *ClassRef:
		return x.Type, nil
	case *TypeIdx:
		return TypeNumber, nil
	case *TokenRef:
		return c.tokenRef(x, TypeInvalid)
	case *AwaitExpr:
		return c.await(x)
	case *YieldExpr:
		return c.yieldExpr(x)
	case *Checked:
		return x.Type, nil
	case *PatGet:
		return c.patGet(x)
	case *Spread:
		return TypeInvalid, c.errAt(x.Pos, "spread syntax is only supported in array literals and as the argument of a rest parameter")
	case *BlockExpr:
		return c.blockExpr(x, TypeInvalid)
	case *Pipe:
		return c.pipe(x, TypeInvalid)
	case *TryExpr:
		return c.tryExpr(x)
	case *Match:
		return c.match(x, TypeInvalid)
	default:
		return TypeInvalid, c.errAt(e.Position(), "internal error: unchecked expression %T", e)
	}
}

func (c *checker) ident(x *Ident) (Type, error) {
	sym, ok := c.scope.lookup(x.Name)
	if ok {
		c.info.Refs[x] = c.refTo(sym)
		return c.flowType(sym), nil
	}
	if x.Name == topicName {
		return TypeInvalid, c.errAt(x.Pos, "'%%' can only be used inside a pipe step, as in 'x |> f(%%)'")
	}
	if _, isNS := c.env.namespaces[x.Name]; isNS {
		return TypeInvalid, c.errAt(x.Pos, "%q is a module namespace and cannot be used as a value; access one of its exports, e.g. '%s.name'", x.Name, x.Name)
	}
	if _, isEnum := c.enums[x.Name]; isEnum {
		return TypeInvalid, c.errAt(x.Pos, "enum %q cannot be used as a value; use one of its members, e.g. '%s.%s'",
			x.Name, x.Name, c.enums[x.Name].names[0])
	}
	if v, isConst := globalConsts[x.Name]; isConst {
		c.lower(x, &Lowering{IsConst: true, Const: v})
		return TypeNumber, nil
	}
	if _, isClass := c.classes[x.Name]; isClass {
		return TypeInvalid, c.errAt(x.Pos, "class %q cannot be used as a value; create an instance with 'new'", x.Name)
	}
	if _, isGeneric := c.gfuncs[x.Name]; isGeneric {
		return TypeInvalid, c.errAt(x.Pos, "generic function %q cannot be used as a value; call it, e.g. '%s<number>(...)'", x.Name, x.Name)
	}
	if fn, isFunc := c.funcs[x.Name]; isFunc {
		if fn.Native != "" {
			return TypeInvalid, c.errAt(x.Pos, "%q is a builtin function and cannot be used as a value", x.Name)
		}
		idx := c.info.FuncOf[fn]
		sig := c.info.Sigs[idx]
		c.info.FuncValues[x] = idx
		return sig.Func(), nil
	}
	if _, isNS := namespaces[x.Name]; isNS {
		return TypeInvalid, c.errAt(x.Pos, "%q is a namespace and cannot be used as a value", x.Name)
	}
	if isGlobalName(x.Name) {
		return TypeInvalid, c.errAt(x.Pos, "%q is a builtin function and cannot be used as a value", x.Name)
	}
	return TypeInvalid, c.errAt(x.Pos, "undefined variable %q", x.Name)
}

// index checks `a[i]` read on an array or a string. The index is a number,
// like JavaScript; a fractional or out-of-range one traps at runtime.
func (c *checker) index(x *Index) (Type, error) {
	if e, ok := c.enumOf(x.Object); ok {
		return TypeInvalid, c.errAt(x.Pos,
			"enum %q has no reverse mapping; TSX-VM enums are not objects, so 'E[value]' does not exist", e.name)
	}
	t, err := c.receiver(x.Object, x.Optional, x.Pos, "indexing")
	if err != nil {
		return TypeInvalid, err
	}
	if !t.IsArray() && !t.IsTuple() && t != TypeString && !isBytes(t) {
		return TypeInvalid, c.errAt(x.Pos, "type %s cannot be indexed; only arrays, strings and Uint8Array can", t)
	}
	it, err := c.value(x.Index, "indexing")
	if err != nil {
		return TypeInvalid, err
	}
	if it != TypeNumber {
		return TypeInvalid, c.errAt(x.Index.Position(), "an index must be number, found %s", it)
	}
	if isBytes(t) {
		c.lower(x, &Lowering{Operands: []Expr{x.Object, x.Index}, Native: "Bytes.get"})
		return TypeNumber, nil
	}
	if t == TypeString {
		c.lower(x, &Lowering{Operands: []Expr{x.Object, x.Index}, Native: "String.index"})
		return TypeString, nil
	}
	if t.IsTuple() {
		return c.tupleIndex(x, t)
	}
	return t.Elem(), nil
}

// arrayLit infers `T[]` from the elements: they share one type, and a null
// element makes it `(T | null)[]`. An empty literal needs an annotation.
func (c *checker) arrayLit(x *ArrayLit) (Type, error) {
	if len(x.Elems) == 0 {
		return TypeInvalid, c.errAt(x.Pos,
			"cannot infer the element type of an empty array; annotate it, e.g. 'let xs: number[] = []'")
	}
	if hasSpread(x) {
		return c.spreadLit(x, TypeInvalid)
	}
	var j elemJoin
	var late []Expr
	for _, el := range x.Elems {
		if c.needsContext(el) {
			late = append(late, el)
			continue
		}
		t, err := c.expr(el)
		if err != nil {
			return TypeInvalid, err
		}
		if err := c.joinElem(&j, t, el.Position()); err != nil {
			return TypeInvalid, err
		}
	}
	// `[ch.recv(), after(5)]`: a generic call whose type argument only its
	// result mentions takes it from the other elements.
	if len(late) > 0 && len(late) < len(x.Elems) {
		if base, err := c.joinResult(&j, x.Pos); err == nil && base.IsArray() {
			for _, el := range late {
				if _, err := c.expect(el, base.Elem()); err != nil {
					return TypeInvalid, err
				}
			}
			return base, nil
		}
	}
	for _, el := range late {
		t, err := c.expr(el)
		if err != nil {
			return TypeInvalid, err
		}
		if err := c.joinElem(&j, t, el.Position()); err != nil {
			return TypeInvalid, err
		}
	}
	return c.joinResult(&j, x.Pos)
}

// needsContext reports a call `f(args)` to a generic function with a type
// parameter that no parameter mentions, so only a context can give it.
func (c *checker) needsContext(e Expr) bool {
	call, ok := e.(*Call)
	if !ok || len(call.TypeArgs) > 0 {
		return false
	}
	id, ok := call.Callee.(*Ident)
	if !ok {
		return false
	}
	if _, isVar := c.scope.lookup(id.Name); isVar {
		return false
	}
	g, ok := c.gfuncs[id.Name]
	if !ok {
		return false
	}
	for _, tp := range g.decl.TypeParams {
		open := true
		for _, pn := range paramNodes(g.decl.Params) {
			if (&inferer{params: []TypeParam{tp}}).unresolved(pn) != "" {
				open = false
			}
		}
		if open && tp.Default == nil {
			return true
		}
	}
	return false
}

// elemJoin accumulates the element type of an array literal.
type elemJoin struct {
	base     Type
	nullable bool
}

// joinElem folds one element type into j: they share one type, a null makes
// the result nullable, and instances of different classes make a union.
func (c *checker) joinElem(j *elemJoin, t Type, at Pos) error {
	switch {
	case t == TypeVoid:
		return c.errAt(at, "a void value cannot be an array element")
	case t == TypeNull:
		j.nullable = true
		return nil
	case t.IsNullable():
		j.nullable = true
	}
	t = inferred(t)
	if j.base == TypeInvalid {
		j.base = t.NonNull()
	} else if u, ok := join(j.base, t.NonNull()); ok && u.IsUnion() {
		j.base = u
	} else if j.base != t.NonNull() {
		return c.errAt(at, "array elements must share one type: found %s after %s; annotate the array to mix them", t, j.base)
	}
	return nil
}

func (c *checker) joinResult(j *elemJoin, at Pos) (Type, error) {
	if j.base == TypeInvalid {
		return TypeInvalid, c.errAt(at, "cannot infer the element type of an array of nulls; annotate it")
	}
	if j.nullable {
		j.base = j.base.OrNull()
	}
	return ArrayOf(j.base), nil
}

// conditional checks `c ? a : b`. Each branch sees what the condition
// proves, like `&&` and `||`, and the context want, if any. The branches
// must agree, except that null on one side makes the result nullable.
func (c *checker) conditional(x *Cond, want Type) (Type, error) {
	if err := c.condition(x.Cond, "?:"); err != nil {
		return TypeInvalid, err
	}
	branch := func(e Expr, which bool) (Type, error) {
		pop := c.pushScope()
		defer pop()
		c.narrow(c.facts(x.Cond, which))
		return c.expect(e, want)
	}
	a, err := branch(x.Then, true)
	if err != nil {
		return TypeInvalid, err
	}
	b, err := branch(x.Else, false)
	if err != nil {
		return TypeInvalid, err
	}
	if a == TypeVoid || b == TypeVoid {
		return TypeInvalid, c.errAt(x.Pos, "a branch of '?:' cannot be void")
	}
	if t, ok := join(a, b); ok {
		return t, nil
	}
	if want != TypeInvalid && assignable(a, want) && assignable(b, want) {
		return want, nil
	}
	return TypeInvalid, c.errAt(x.Pos, "the branches of '?:' must have one type, found %s and %s", a, b)
}

func (c *checker) unary(u *Unary) (Type, error) {
	if u.Op == KwTypeof {
		return TypeInvalid, c.errAt(u.Pos, "%s", typeofOnlyInComparison)
	}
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
	case PuncTilde:
		if !t.IsNumeric() {
			return TypeInvalid, c.errAt(u.Pos, "operator '~' requires a numeric type, found %s", t)
		}
		return t, nil
	case PuncMinus, PuncPlus:
		if !t.IsNumeric() {
			return TypeInvalid, c.errAt(u.Pos,
				"operator '%s' requires a numeric type, found %s", u.Op, t)
		}
		if u.Op == PuncPlus && t == TypeBigInt {
			// As in JavaScript, where +1n throws: unary plus converts to number.
			return TypeInvalid, c.errAt(u.Pos, "operator '+' cannot be applied to bigint; use Number(x)")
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
	case KwInstanceof:
		return c.instanceOf(b)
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

	if left.IsClass() {
		return c.operatorCall(b, left)
	}

	// No implicit conversion anywhere, so operands must match exactly. The
	// message names both sides because that is the actual mistake.
	for _, t := range []Type{left, right} {
		if t.IsUnion() {
			return TypeInvalid, c.errAt(b.Pos, "operator '%s' cannot be applied to the union %s; narrow it first", op, t)
		}
	}
	if left != right {
		return TypeInvalid, c.errAt(b.Pos,
			"operator '%s' cannot be applied to %s and %s", op, left, right)
	}
	t := left

	switch b.Op {
	case PuncStarStar:
		// float64 and bigint have power opcodes; fixed-width integer `**`
		// would need overflow rules of its own.
		if t != TypeNumber && t != TypeBigInt {
			return TypeInvalid, c.errAt(b.Pos, "operator '**' requires number or bigint, found %s", t)
		}
		return t, nil

	case PuncLt, PuncLe, PuncGt, PuncGe:
		// Strings order by UTF-16 code units, like JavaScript.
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

	case PuncAmp, PuncPipe, PuncCaret, PuncShl, PuncShr, PuncUshr:
		if !t.IsNumeric() {
			return TypeInvalid, c.errAt(b.Pos,
				"operator '%s' requires a numeric type, found %s", op, t)
		}
		if b.Op == PuncUshr && t == TypeBigInt {
			return TypeInvalid, c.errAt(b.Pos, "BigInts have no unsigned right shift, use >> instead")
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
	if isTypeof(b.Left) || isTypeof(b.Right) {
		return c.typeofTest(b)
	}
	op := b.Op.String()
	left, right, err := c.comparedSides(b)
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
		if other != TypeNull && !other.IsNullable() && c.cur == nil {
			// Comparing a non-nullable value with null is always false, which
			// is a bug the checker can see.
			return TypeInvalid, c.errAt(b.Pos,
				"this comparison is always %v: a value of type %s is never null", b.Op == PuncStrictNe, other)
		}
		return TypeBool, nil
	}
	if err := c.comparable(b.Pos, op, left, right); err != nil {
		return TypeInvalid, err
	}
	// ponytail: comparing a nullable primitive with a value needs a
	// null-aware equality opcode. Until then the value side is narrowed
	// first, which is what most code does anyway.
	if left.NonNull().isRef() {
		// EQ_REF compares identities and treats null like any reference.
		return TypeBool, nil
	}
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
	right, err := c.expect(b.Right, left.NonNull())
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
	if !c.assignableTo(right, left) {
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
		if t.NonNull().IsArray() || t.NonNull().IsTuple() {
			return TypeInvalid, c.errAt(e.Position(),
				"an array cannot be used in a template; convert it with '.join(\",\")'")
		}
		if t.NonNull().IsFunc() {
			return TypeInvalid, c.errAt(e.Position(), "a function cannot be used in a template")
		}
		if t.IsUnion() && !t.isPrimitive() && !t.isObjectish() {
			return TypeInvalid, c.errAt(e.Position(), "a value of the union %s cannot be used in a template; narrow it first", t)
		}
		if t.NonNull().isObjectish() {
			call, err := c.toStringCall(e, t)
			if err != nil {
				return TypeInvalid, err
			}
			c.info.ToStrings[e] = call
		}
	}
	return TypeString, nil
}

func (c *checker) assign(a *Assign) (Type, error) {
	if ix, isElem := a.Target.(*Index); isElem {
		return c.assignElement(a, ix)
	}
	if m, isProp := a.Target.(*Member); isProp {
		return c.assignMember(a, m)
	}
	target := a.Target.(*Ident)
	sym, err := c.assignable(target)
	if err != nil {
		return TypeInvalid, err
	}

	var got Type
	if a.Combined != nil {
		got, err = c.expr(a.Combined)
	} else {
		got, err = c.expect(a.Value, sym.Type)
	}
	if err != nil {
		return TypeInvalid, err
	}
	if !c.assignableTo(got, sym.Type) {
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
	c.info.Refs[target] = c.refTo(sym)
	return got, nil
}

// assignable resolves an assignment target variable.
func (c *checker) assignable(target *Ident) (*symbol, error) {
	sym, ok := c.scope.lookup(target.Name)
	if !ok {
		if _, isFunc := c.funcs[target.Name]; isFunc {
			return nil, c.errAt(target.Pos, "cannot assign to function %q", target.Name)
		}
		return nil, c.errAt(target.Pos, "undefined variable %q", target.Name)
	}
	if sym.imported {
		return nil, c.errAt(target.Pos, "cannot assign to %q: it is imported from another module, and imported bindings are read-only", target.Name)
	}
	if sym.IsConst {
		return nil, c.errAt(target.Pos, "cannot assign to constant %q", target.Name)
	}
	return sym, nil
}

// assignElement checks `a[i] = v` and `a[i] op= v`. Nothing is narrowed: an
// element may be written through another reference to the same array.
func (c *checker) assignElement(a *Assign, ix *Index) (Type, error) {
	var got Type
	var err error
	if a.Combined != nil {
		got, err = c.expr(a.Combined)
	} else {
		_, err = c.expr(ix)
	}
	if err != nil {
		return TypeInvalid, err
	}
	elem, err := c.writableElement(ix)
	if err != nil {
		return TypeInvalid, err
	}
	if a.Combined == nil {
		if got, err = c.expect(a.Value, elem); err != nil {
			return TypeInvalid, err
		}
	}
	if !c.assignableTo(got, elem) {
		return TypeInvalid, c.errAt(a.Value.Position(),
			"cannot assign a value of type %s to an element of type %s", got, elem)
	}
	return got, nil
}

// writableElement rejects string targets, after ix has been checked.
func (c *checker) writableElement(ix *Index) (Type, error) {
	if c.info.Types[ix.Object] == TypeString {
		return TypeInvalid, c.errAt(ix.Pos, "cannot assign to a character of a string; strings are immutable")
	}
	if c.info.Types[ix.Object].IsReadonlyArray() {
		return TypeInvalid, c.errAt(ix.Pos, "cannot assign to an element of %s: the array is readonly", c.info.Types[ix.Object])
	}
	if _, isConst := ix.Index.(*NumberLit); c.info.Types[ix.Object].IsTuple() && !isConst {
		return TypeInvalid, c.errAt(ix.Index.Position(),
			"a tuple element can only be assigned at a constant index, which says which position's type applies")
	}
	return c.info.Types[ix], nil
}

// update checks `++x`, `x--` and the element forms. The operand keeps its
// type, which must be number, i32 or i64.
func (c *checker) update(u *Update) (Type, error) {
	op := "'" + u.Op.String() + "'"
	var t Type
	var err error
	switch target := u.Target.(type) {
	case *Ident:
		if _, err := c.assignable(target); err != nil {
			return TypeInvalid, err
		}
		t, err = c.value(target, op)
	case *Index:
		if t, err = c.value(target, op); err == nil {
			_, err = c.writableElement(target)
		}
	case *Member:
		if t, err = c.value(target, op); err == nil {
			err = c.writableMember(target)
		}
	}
	if err != nil {
		return TypeInvalid, err
	}
	// The written-back value has the operand's own type, so a literal type
	// (`0 | 1`) is refused: x++ could leave it.
	if id, isVar := u.Target.(*Ident); isVar {
		t = c.info.Types[id]
	}
	if t != TypeNumber && t != TypeI32 && t != TypeI64 {
		return TypeInvalid, c.errAt(u.Pos, "operator %s requires number, i32 or i64, found %s", op, t)
	}
	return t, nil
}

func (c *checker) call(call *Call) (Type, error) {
	t, err := c.callInner(call)
	if err == nil && call.Names != nil {
		return TypeInvalid, c.errAt(call.NamePos[firstNamed(call.Names)],
			"named arguments are only supported when calling a declared function, method or constructor")
	}
	return t, err
}

func (c *checker) callInner(call *Call) (Type, error) {
	if sx, isSuper := call.Callee.(*SuperExpr); isSuper {
		return c.superCall(call, sx)
	}
	c.tokenArgs(call)
	c.modeCall(call)
	if m, isMember := call.Callee.(*Member); isMember {
		if name, ok := c.qualified(m); ok {
			// `ns.f(x)` is a call of the function the import bound as "ns.f".
			if _, isFn := c.funcs[name]; isFn {
				call.Callee = &Ident{Pos: m.NamePos, Name: name}
				return c.namedCall(call, call.Callee.(*Ident))
			}
		}
		if call.Optional {
			return TypeInvalid, c.errAt(call.Pos, "method '%s' is never null; call it without '?.'", m.Name)
		}
		if t, done, err := c.copyCall(call, m); done {
			return t, err
		}
		return c.memberCall(call, m)
	}
	if id, ok := call.Callee.(*Ident); ok {
		if _, isVar := c.scope.lookup(id.Name); !isVar {
			return c.namedCall(call, id)
		}
	}
	return c.valueCall(call)
}

// namedCall checks a call to a declared top-level function, a library
// function or a conversion, which compile to CALL or CALL_NATIVE.
func (c *checker) namedCall(call *Call, callee *Ident) (Type, error) {
	name := callee.Name
	if t, done, err := c.eqCall(call, callee); done {
		return t, err
	}
	name = callee.Name
	if c.inSynthetic() {
		if asyncHelpers[name] {
			return c.asyncHelper(call, name)
		}
		if g, _ := c.stdFunc(name); g != nil {
			return c.genericCall(call, g)
		}
	}
	if name == "typeIndex" && c.env != nil && c.env.mod.Std && len(call.TypeArgs) == 1 && len(call.Args) == 0 {
		return c.typeIndexCall(call)
	}
	if name == "rowSchema" && c.env != nil && c.env.mod.Std && len(call.TypeArgs) == 1 && len(call.Args) == 0 {
		return c.rowSchemaCall(call)
	}
	if name == "typeRefParts" && c.env != nil && c.env.mod.Std && len(call.TypeArgs) == 1 && len(call.Args) == 0 {
		return c.typeRefCall(call)
	}
	if (name == "jsonSchemaOf" || name == "jsonWriteSchemaOf") && c.env != nil && c.env.mod.Std && len(call.TypeArgs) == 1 && len(call.Args) == 0 {
		return c.jsonSchemaCall(call)
	}
	if name == "routeParams" && c.env != nil && c.env.mod.Std && len(call.TypeArgs) == 1 && len(call.Args) == 1 {
		return c.routeParamsCall(call)
	}
	if name == "cast" && c.env != nil && c.env.mod.Std && len(call.TypeArgs) == 1 && len(call.Args) == 1 {
		return c.castCall(call)
	}
	if name == "applyArgs" && c.env != nil && c.env.mod.Std && len(call.Args) == 2 {
		return c.applyArgs(call)
	}
	if name == "promisifyOf" && c.env != nil && c.env.mod.Std && len(call.TypeArgs) == 1 && len(call.Args) == 1 {
		return c.promisifyCall(call)
	}
	if name == "collectArgs" && c.env != nil && c.env.mod.Std && len(call.TypeArgs) == 1 && len(call.Args) == 1 {
		return c.collectArgs(call)
	}
	if genHelpers[name] && c.env != nil && c.env.mod.Std {
		return c.genHelper(call, name)
	}
	if timerFuncs[name] {
		return c.timerCall(call, name)
	}
	if f, isHelper := helperNatives[name]; isHelper && c.fn.decl.Synthetic {
		self, err := c.expr(call.Args[0])
		if err != nil {
			return TypeInvalid, err
		}
		return c.libCall(call, name, f, nil, self)
	}
	if g, isGeneric := c.gfuncs[name]; isGeneric {
		if t, custom := c.customPromisify(call, g); custom {
			return t, nil
		}
		return c.genericCall(call, g)
	}
	fn, ok := c.funcs[name]
	if !ok {
		if f, isLib := globalFuncs[name]; isLib {
			return c.libCall(call, name, f, nil, TypeInvalid)
		}
		if conversions[name] {
			return c.conversion(call, name)
		}
		if _, isClass := c.classes[name]; isClass {
			if c.classes[name].decl.Record {
				return TypeInvalid, c.errAt(callee.Pos, "record %q is created with 'new': write 'new %s(...)'", name, name)
			}
			return TypeInvalid, c.errAt(callee.Pos, "class %q must be called with 'new'", name)
		}
		return TypeInvalid, c.errAt(callee.Pos, "undefined function %q", name)
	}
	if call.Optional {
		return TypeInvalid, c.errAt(call.Pos, "function %q is never null; call it without '?.'", name)
	}
	if err := c.classArg(call, fn); err != nil {
		return TypeInvalid, err
	}
	fn = c.withEncoding(call, fn)
	if fn.Native != "" {
		return c.nativeCall(call, name, fn)
	}
	sig := c.info.Sigs[c.info.FuncOf[fn]]
	c.info.Called[call] = c.info.FuncOf[fn]

	if err := c.reorder(call, fn.Params, name); err != nil {
		return TypeInvalid, err
	}
	if err := c.fillOptional(call, name, fn); err != nil {
		return TypeInvalid, err
	}
	if len(call.Args) != len(fn.Params) {
		return TypeInvalid, c.errAt(call.Pos,
			"function %q expects %d argument(s), found %d", name, len(fn.Params), len(call.Args))
	}
	for i, arg := range call.Args {
		if err := c.argument(arg, sig.Params[i], i, name); err != nil {
			return TypeInvalid, err
		}
	}
	// The callee may assign any mutable global, or run a closure that
	// assigns a local, so nothing known about those survives a call.
	c.invalidateCalls()
	return sig.Result, nil
}

// isTrue reports the literal `true`.
func isTrue(e Expr) bool {
	b, ok := e.(*BoolLit)
	return ok && b.Value
}

// breaksOut reports a `break` that leaves the loop whose body is n: one not
// nested in an inner loop or switch (it would leave that one) or a function.
func breaksOut(n Node) bool {
	switch n.(type) {
	case *Break:
		return true
	case *While, *For, *ForOf, *DoWhile, *Switch, *FuncLit, *FuncStmt:
		return false
	}
	for _, ch := range children(n) {
		if breaksOut(ch) {
			return true
		}
	}
	return false
}

// alwaysReturns reports whether every path through a statement returns. It is
// deliberately syntactic: a loop whose condition is the literal `true` (or
// absent in `for`) and that has no `break` of its own never falls through, as
// in TS; any other constant condition is not proved. The one semantic
// input is a switch's exhaustiveness, which the checker has proved.
func (c *checker) alwaysReturns(s Stmt) bool {
	if c.callsNever(s) {
		return true
	}
	switch x := s.(type) {
	case *Return, *Throw:
		return true
	case *Try:
		return tryEnds(x, c.alwaysReturns)
	case *DoWhile:
		return (c.alwaysReturns(x.Body) && !hasLoopJump(x.Body)) || (isTrue(x.Cond) && !breaksOut(x.Body))
	case *While:
		return isTrue(x.Cond) && !breaksOut(x.Body)
	case *For:
		return (x.Cond == nil || isTrue(x.Cond)) && !breaksOut(x.Body)
	case *Block:
		return x.Dead || c.someStmt(x.Stmts, c.alwaysReturns)
	case *If:
		return x.Else != nil && c.alwaysReturns(x.Then) && c.alwaysReturns(x.Else)
	case *Switch:
		return c.switchEnds(x, c.alwaysReturns)
	default:
		return false
	}
}

// exits reports whether control never falls through a statement: it always
// returns, breaks or continues. Narrowing after an `if` relies on it.
func (c *checker) exits(s Stmt) bool {
	if c.callsNever(s) {
		return true
	}
	switch x := s.(type) {
	case *Return, *Break, *Continue, *Throw:
		return true
	case *Try:
		return tryEnds(x, c.exits)
	case *DoWhile:
		return c.exits(x.Body) && !hasLoopJump(x.Body)
	case *Block:
		return x.Dead || c.someStmt(x.Stmts, c.exits)
	case *If:
		return x.Else != nil && c.exits(x.Then) && c.exits(x.Else)
	case *Switch:
		return c.switchEnds(x, c.exits)
	default:
		return false
	}
}

func (c *checker) someStmt(stmts []Stmt, f func(Stmt) bool) bool {
	for _, s := range stmts {
		if f(s) {
			return true
		}
	}
	return false
}

// nextStatement is the first statement that runs code; a nested function
// declaration is hoisted, so it is never unreachable.
func nextStatement(stmts []Stmt) Stmt {
	for _, s := range stmts {
		if _, hoisted := s.(*FuncStmt); !hoisted {
			return s
		}
	}
	return nil
}

// effectsOf collects the variable names a region assigns, closures written
// in it included, and whether it may run user code. Names are not resolved:
// a shadowing inner declaration makes the result conservative, never wrong.
func (c *checker) effectsOf(nodes ...Node) (names map[string]bool, calls bool) {
	names = map[string]bool{}
	var walk func(n Node)
	walk = func(n Node) {
		switch x := n.(type) {
		case *Assign:
			if id, ok := x.Target.(*Ident); ok {
				names[id.Name] = true
			}
		case *Update:
			if id, ok := x.Target.(*Ident); ok {
				names[id.Name] = true
			}
		case *Member:
			// A getter or a setter is user code.
			calls = calls || c.userMethods["get$"+x.Name] || c.userMethods["set$"+x.Name]
		case *Call:
			calls = calls || c.runsUserCode(x)
		case *NewExpr:
			calls = true
		case *AwaitExpr:
			// Suspended, the fiber lets any other code run.
			calls = true
		}
		for _, ch := range children(n) {
			walk(ch)
		}
	}
	for _, n := range nodes {
		walk(n)
	}
	return names, calls
}

// runsUserCode reports a call that may run a user function: anything but a
// library function, a conversion or a library method that takes no
// callback. Any name a class or interface declares as a method counts as
// user code, and so does a name that is no library method at all (a
// property holding a function).
func (c *checker) runsUserCode(call *Call) bool {
	switch callee := call.Callee.(type) {
	case *Ident:
		return !isGlobalName(callee.Name)
	case *Member:
		if id, ok := callee.Object.(*Ident); ok {
			if _, isNS := namespaces[id.Name]; isNS {
				return false
			}
		}
		if c.userMethods[callee.Name] {
			return true
		}
		if _, takesCallback := callbackMethods[callee.Name]; takesCallback {
			return callee.Name != "sort" || len(call.Args) > 0
		}
		_, isStr := stringMethods[callee.Name]
		_, isArr := arrayMethods[callee.Name]
		return !isStr && !isArr && callee.Name != "toString" && callee.Name != "toFixed"
	}
	return true
}

// walkFuncs calls f for every function literal and nested declaration in
// nodes, at any depth.
func walkFuncs(f func(*FuncDecl), nodes ...Node) {
	for _, n := range nodes {
		switch x := n.(type) {
		case *FuncLit:
			f(x.Fn)
		case *FuncStmt:
			f(x.Fn)
		}
		walkFuncs(f, children(n)...)
	}
}

// children lists a node's direct sub-nodes, the body of a function literal
// or nested declaration included.
func children(n Node) []Node {
	var out []Node
	add := func(ns ...Node) {
		for _, c := range ns {
			if c != nil {
				out = append(out, c)
			}
		}
	}
	exprs := func(es []Expr) {
		for _, e := range es {
			add(e)
		}
	}
	fnBody := func(fn *FuncDecl) {
		if fn.Body != nil {
			add(fn.Body)
		}
		if fn.ExprBody != nil {
			add(fn.ExprBody)
		}
	}
	switch x := n.(type) {
	case *Assign:
		add(x.Target, x.Value)
	case *Update:
		add(x.Target)
	case *Call:
		add(x.Callee)
		exprs(x.Args)
	case *Member:
		add(x.Object)
	case *Index:
		add(x.Object, x.Index)
	case *OptChain:
		add(x.Inner)
	case *FuncLit:
		fnBody(x.Fn)
	case *FuncStmt:
		fnBody(x.Fn)
	case *ArrayLit:
		exprs(x.Elems)
	case *Spread:
		add(x.Operand)
	case *Cond:
		add(x.Cond, x.Then, x.Else)
	case *BlockExpr:
		add(x.Block, x.Value)
	case *Pipe:
		add(x.Left, x.Right)
	case *TryExpr:
		add(x.Operand)
	case *Match:
		add(x.Subject)
		for _, a := range x.Arms {
			if a.Guard != nil {
				add(a.Guard)
			}
			add(a.Body)
		}
	case *Unary:
		add(x.Operand)
	case *Binary:
		add(x.Left, x.Right)
	case *TemplateLit:
		exprs(x.Exprs)
	case *VarDecl:
		add(x.Value)
	case *Block:
		for _, s := range x.Stmts {
			add(s)
		}
	case *If:
		add(x.Cond, x.Then)
		if x.Else != nil {
			add(x.Else)
		}
	case *While:
		add(x.Cond, x.Body)
	case *For:
		if x.Init != nil {
			add(x.Init)
		}
		if x.Cond != nil {
			add(x.Cond)
		}
		if x.Post != nil {
			add(x.Post)
		}
		add(x.Body)
	case *ForOf:
		add(x.Iter, x.Body)
	case *DoWhile:
		add(x.Body, x.Cond)
	case *Throw:
		add(x.Value)
	case *Try:
		add(x.Block)
		if x.Catch != nil {
			add(x.Catch)
		}
		if x.Finally != nil {
			add(x.Finally)
		}
	case *Return:
		if x.Value != nil {
			add(x.Value)
		}
	case *ExprStmt:
		add(x.Expr)
	case *Switch:
		add(x.Disc)
		for _, cl := range x.Cases {
			add(cl)
		}
	case *Case:
		if x.Test != nil {
			add(x.Test)
		}
		for _, st := range x.Body {
			add(st)
		}
	case *ObjectLit:
		for _, p := range x.Props {
			add(p.Value)
		}
	case *NewExpr:
		exprs(x.Args)
	case *AsExpr:
		add(x.Expr)
	case *AwaitExpr:
		add(x.Operand)
	case *YieldExpr:
		add(x.Value)
	case *Checked:
		add(x.Inner)
	case *PatGet:
		if x.Default != nil {
			add(x.Default)
		}
	case *InitField:
		add(x.Assign)
	}
	return out
}

// flowType is the symbol's type at this point in the flow, after
// narrowing. Inside a closure, a refinement made outside it holds only for a
// variable nothing ever assigns, since the closure may run after any
// assignment; inside a hoisted function, which may run before the code that
// proved it, no outside refinement holds.
func (c *checker) flowType(sym *symbol) Type {
	trust := true
	for cur := c.scope; cur != nil; cur = cur.parent {
		if trust {
			if t, ok := cur.narrowed[sym]; ok {
				return t
			}
		}
		if cur.parent != nil && cur.parent.fn != cur.fn && cur.fn != nil {
			if sym.assigned || cur.fn.hoistedIn != nil {
				trust = false
			}
		}
	}
	return sym.Type
}

// literalType is the type of a fully annotated function literal, known
// before its body is checked, or TypeInvalid.
func (c *checker) literalType(lit *FuncLit) Type {
	fn := lit.Fn
	if fn.Result == nil {
		return TypeInvalid
	}
	params := make([]Type, len(fn.Params))
	for i, p := range fn.Params {
		if p.Type == nil {
			return TypeInvalid
		}
		t, err := c.resolve(p.Type)
		if err != nil {
			return TypeInvalid
		}
		params[i] = t
	}
	result, err := c.resolve(fn.Result)
	if err != nil {
		return TypeInvalid
	}
	return funcOf(params, result, lastIsRest(fn.Params))
}

// soleFunc is the function type a context gives an unannotated arrow: t itself,
// or the only function type among the members of a union (`exec(cmd, options |
// callback)`); TypeInvalid when there is none or the choice is ambiguous.
func soleFunc(t Type) Type {
	if t.IsFunc() {
		return t
	}
	if !t.IsUnion() {
		return TypeInvalid
	}
	found := TypeInvalid
	for _, m := range t.Members() {
		if m.IsFunc() {
			if found != TypeInvalid {
				return TypeInvalid
			}
			found = m
		}
	}
	return found
}

// funcLit checks an arrow or a function expression. ctx is the function
// type the context expects, or TypeInvalid: it gives unannotated parameters
// their types and guides the inferred return type.
func (c *checker) funcLit(lit *FuncLit, ctx Type) (Type, error) {
	fn := lit.Fn
	if err := c.checkParamNames(fn); err != nil {
		return TypeInvalid, err
	}
	sig := Signature{Name: fn.Name, Params: make([]Type, len(fn.Params)), Rest: lastIsRest(fn.Params)}
	for i, p := range fn.Params {
		switch {
		case p.Type != nil:
			t, err := c.resolve(p.Type)
			if err != nil {
				return TypeInvalid, err
			}
			if err := c.restType(p, t); err != nil {
				return TypeInvalid, err
			}
			if t, err = c.optionalParam(p, t); err != nil {
				return TypeInvalid, err
			}
			sig.Params[i] = t
		case ctx != TypeInvalid && i < len(ctx.Params()) && p.Rest == (ctx.IsRestFunc() && i == len(ctx.Params())-1):
			sig.Params[i] = ctx.Params()[i]
		default:
			return TypeInvalid, c.errAt(p.Pos, "parameter %q needs a type annotation; nothing gives it one here", paramLabel(p.Name))
		}
	}
	hint := TypeInvalid
	if ctx != TypeInvalid {
		hint = ctx.Result()
		if fn.Async && hint.IsPromise() {
			hint = hint.Elem()
		}
	}
	infer := fn.Result == nil
	if !infer {
		t, err := c.resolve(fn.Result)
		if err != nil {
			return TypeInvalid, err
		}
		if !fn.Gen {
			if err := c.checkAsyncResult(fn, t); err != nil {
				return TypeInvalid, err
			}
		}
		sig.Result = t
	}
	idx := c.register(fn, sig)
	c.setParent(fn)
	if lit.SelfName {
		pop := c.pushScope()
		defer pop()
		self := c.declare(lit, fn.Name, sig.Func(), true)
		self.initialized = false
		c.info.SelfRefs[lit] = self
	}
	result, err := c.inside(fn, sig, nil, infer, hint)
	if err != nil {
		return TypeInvalid, err
	}
	sig.Result = result
	c.info.Sigs[idx] = sig
	c.info.FuncValues[lit] = idx
	return sig.Func(), nil
}

// nested checks a function declaration hoisted to scope.
func (c *checker) nested(fn *FuncDecl, hoistedIn *scope) error {
	sig := c.info.Sigs[c.info.FuncOf[fn]]
	_, err := c.inside(fn, sig, hoistedIn, false, TypeInvalid)
	return err
}

// inside checks a nested function's body in a fresh frame whose scope sees
// the enclosing one, and returns its (possibly inferred) result type.
func (c *checker) inside(fn *FuncDecl, sig Signature, hoistedIn *scope, infer bool, hint Type) (Type, error) {
	outerFn, outerScope := c.fn, c.scope
	defer func() { c.fn, c.scope = outerFn, outerScope }()
	c.fn = &fnState{decl: fn, parent: outerFn, result: bodyResult(fn, sig.Result), infer: infer,
		upIndex: map[*symbol]int{}, hoistedIn: hoistedIn, hint: hint}
	c.scope = newScope(outerScope)
	c.scope.fn = c.fn
	if err := c.body(fn, sig); err != nil {
		return TypeInvalid, err
	}
	result := c.fn.result
	if infer && fn.Body != nil && !c.fn.inferred {
		result = TypeVoid
	}
	// A context's return type wins when the body's fits it, so
	// `(x: number) => x` serves where `(x: number) => number | null` is
	// expected.
	if infer && hint != TypeInvalid && assignable(result, hint) {
		result = hint
	}
	if fn.Async {
		result = PromiseOf(result)
	}
	return result, nil
}

// exprBody checks an arrow's expression body. Where the context expects
// void, the value is evaluated and discarded, as in `xs.forEach(x =>
// out.push(x))`.
func (c *checker) exprBody(fn *FuncDecl) error {
	want := c.fn.hint
	if !c.fn.infer {
		want = c.fn.result
	}
	got, err := c.expect(fn.ExprBody, want)
	if err != nil {
		return err
	}
	got = c.flattened(got, want)
	switch {
	case c.fn.infer && c.fn.hint == TypeVoid:
		got = TypeVoid
	case !c.fn.infer:
		if !c.assignableTo(got, c.fn.result) {
			return c.errAt(fn.ExprBody.Position(),
				"cannot return a value of type %s from %s of type %s", got, fnLabel(fn), c.fn.result)
		}
		return nil
	}
	c.fn.result, c.fn.inferred = got, true
	return nil
}

// valueCall checks a call through a function-typed value, which compiles to
// CALL_CLOSURE.
func (c *checker) valueCall(call *Call) (Type, error) {
	t, err := c.receiver(call.Callee, call.Optional, call.Pos, "calling it")
	if err != nil {
		return TypeInvalid, err
	}
	return c.callValue(call, t)
}

// callValue checks the arguments of a call through a value of type t.
func (c *checker) callValue(call *Call, t Type) (Type, error) {
	if !t.IsFunc() {
		if id, ok := call.Callee.(*Ident); ok {
			return TypeInvalid, c.errAt(id.Pos, "%q is a variable of type %s, not a function", id.Name, t)
		}
		return TypeInvalid, c.errAt(call.Pos, "a value of type %s cannot be called", t)
	}
	name := "the function"
	switch callee := call.Callee.(type) {
	case *Ident:
		name = callee.Name
	case *Member:
		name = callee.Name
	}
	params := t.Params()
	if t.IsRestFunc() {
		if err := c.packRestN(call, len(params), fmt.Sprintf("%q", name)); err != nil {
			return TypeInvalid, err
		}
	} else if (c.fn.decl.Synthetic || c.fn.decl.Lib) && len(call.Args) > len(params) {
		// The standard library passes a callback every argument its method
		// has; the callback takes a prefix of them (spec/types.md section 6).
		call.Args = call.Args[:len(params)]
	}
	if len(call.Args) != len(params) {
		return TypeInvalid, c.errAt(call.Pos, "%q expects %d argument(s), found %d", name, len(params), len(call.Args))
	}
	for i, arg := range call.Args {
		if err := c.argument(arg, params[i], i, name); err != nil {
			return TypeInvalid, err
		}
	}
	c.invalidateCalls()
	return t.Result(), nil
}

// receiver checks the object of a member access, an index or a call. With
// optional (`?.`) the object must be nullable, codegen tests it for null,
// and the rest of the chain sees its non-null type.
func (c *checker) receiver(e Expr, optional bool, at Pos, op string) (Type, error) {
	if !optional {
		return c.value(e, op)
	}
	t, err := c.expr(e)
	if err != nil {
		return TypeInvalid, err
	}
	// As with `=== null`, a variable declared nullable may be tested where
	// the flow already knows the answer; the declared type is then used.
	if id, ok := e.(*Ident); ok && !t.IsNullable() {
		if sym, found := c.scope.lookup(id.Name); found && sym.Type.IsNullable() {
			t = sym.Type
		}
	}
	if t == TypeNull {
		return TypeInvalid, c.errAt(at, "the left side of '?.' is always null here, so the chain never runs")
	}
	if !t.IsNullable() {
		return TypeInvalid, c.errAt(at,
			"the left side of '?.' has type %s, which is never null; use '.' instead", t)
	}
	c.info.OptTests[e] = true
	return t.NonNull(), nil
}

// optChain types `a?.b...`: the chain's type made nullable, since a null at
// any '?.' makes the whole chain null.
func (c *checker) optChain(x *OptChain) (Type, error) {
	t, err := c.expr(x.Inner)
	if err != nil {
		return TypeInvalid, err
	}
	return t.OrNull(), nil
}

// withEncoding is how readFileSync(path) returns a Buffer and
// readFileSync(path, "utf8") a string with one signature per name: a library
// function that has a sibling called `name$text` is called through it when
// the call gives a second argument. The sibling needs no export; it is found
// in the module that declares the function.
func (c *checker) withEncoding(call *Call, fn *FuncDecl) *FuncDecl {
	if len(call.Args) != 2 || !isStdFile(fileName(fn.Pos.File)) {
		return fn
	}
	if env := c.envs[fn.Pos.File]; env != nil {
		if alt, ok := env.funcs[fn.Name+"$text"]; ok {
			return alt
		}
	}
	return fn
}

// assignableTo is assignable, except that only library code may pass a value
// to a `$any` slot: a program could otherwise hand a native a value of the
// wrong runtime type.
func (c *checker) assignableTo(from, to Type) bool {
	if to == typeOpaque && from != typeOpaque && (c.env == nil || !c.env.mod.Std) {
		return false
	}
	return assignable(from, to)
}

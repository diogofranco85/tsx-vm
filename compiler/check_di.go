package compiler

import (
	"sort"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Dependency injection (stage 19); see spec/di.md. The container itself is
// the standard module "di" (stdlib/modules/di.tsv). What lives here is what
// only the compiler can do: turn a class or an interface written where a
// token is expected into a token value, build the registration of every
// injectable class from its constructor types, fill the providers table of
// the bytecode and prove the dependency graph where the program makes it
// statically knowable.

const diModule = "@std/di.tsv"

// diEnv is the environment of the `di` module, nil when the program does not
// import it.
func (c *checker) diEnv() *modEnv { return c.envs[fileID(diModule)] }

// TokenRef is a class or an interface named where a token is expected, as in
// `container.resolve(Logger)` or `@inject(FileLogger)`: the checker rewrites
// the argument into it. T is the type it names; As, when set, is the type the
// token stands for instead (a class given where its interface is expected).
type TokenRef struct {
	Pos   Pos
	Name  string
	T     Type
	Iface bool
	As    Type
	// Provided: the token is the one a provider is registered under.
	Provided bool
}

func (r *TokenRef) Position() Pos { return r.Pos }
func (*TokenRef) exprNode()       {}

// diClass is one injectable class, as the graph validation sees it.
type diClass struct {
	k        *classInfo
	pos      Pos
	deps     []diDep
	provides []Type
	prov     *diProvider
}

type diDep struct {
	kind     vm.DepKind
	typ      Type
	name     string
	optional bool
	pos      Pos
	// events is the E of an `EventEmitter<E>` parameter, given by the
	// container itself (kind DepName, name "$events"); TypeInvalid otherwise.
	events Type
}

// diProvider is the compiler's form of vm.ProviderInfo, kept until codegen
// can give the types their table indexes.
type diProvider struct {
	life     byte
	scope    string
	name     string
	tags     []string
	eager    bool
	provides []Type
	deps     []diDep
}

// diState is what the checker collects while it walks the program.
type diState struct {
	classes []*diClass
	// dynamic are the types a program registers through the container API
	// (`container.register(Logger, ...)`): the graph cannot say nothing
	// provides them, so a dependency on one is not reported.
	dynamic map[Type]bool
}

func (c *checker) diFuncName(e Expr) string { return c.stdFuncName(e, c.diEnv(), diModule) }

// stdFuncName is the name of the function of the library module (file key
// module) that e names, or "" when e names anything else.
func (c *checker) stdFuncName(e Expr, env *modEnv, module string) string {
	if env == nil {
		return ""
	}
	var name string
	switch x := e.(type) {
	case *Ident:
		name = x.Name
	case *Member:
		q, ok := c.qualified(x)
		if !ok {
			return ""
		}
		name = q
	default:
		return ""
	}
	var d *FuncDecl
	if g, ok := c.gfuncs[name]; ok {
		d = g.decl
	} else if f, ok := c.funcs[name]; ok {
		d = f
	}
	if d == nil || d.Pos.File != fileID(module) {
		return ""
	}
	return d.Name
}

// diMethods are the container methods whose arguments may name a class or an
// interface as a token; registering ones also tell the graph that the type is
// provided at run time.
var diMethods = map[string]bool{"register": true, "registerSingleton": true, "registerInstance": true,
	"resolve": true, "resolveAll": true, "resolveAsync": true, "isRegistered": true, "override": true, "swap": true,
	"when": true, "needs": true, "give": true, "get": true, "getOrNull": true, "all": true}

var diRegisters = map[string]bool{"register": true, "registerSingleton": true, "registerInstance": true,
	"override": true, "swap": true, "needs": true, "provide": true, "provideWith": true}

// tokenArgs rewrites, in a call that takes tokens, each argument that is a
// bare class or interface name into a TokenRef.
func (c *checker) tokenArgs(call *Call) {
	if c.diEnv() == nil || len(call.Args) == 0 {
		return
	}
	registers := false
	switch callee := call.Callee.(type) {
	case *Ident:
		name := c.diFuncName(callee)
		if name == "" {
			return
		}
		registers = diRegisters[name]
	case *Member:
		if name := c.diFuncName(callee); name != "" {
			registers = diRegisters[name]
		} else if !diMethods[callee.Name] {
			return
		} else {
			registers = diRegisters[callee.Name]
		}
	default:
		return
	}
	for i := range call.Args {
		call.Args[i] = c.tokenize(call.Args[i], registers && i == 0)
	}
}

func (c *checker) tokenize(e Expr, provided bool) Expr {
	switch x := e.(type) {
	case *Ident, *Member:
		name, ok := c.nameOf(x)
		if !ok {
			return e
		}
		if id, isId := x.(*Ident); isId {
			if _, isVar := c.scope.lookup(id.Name); isVar {
				return e
			}
		}
		t, ok := c.named[name]
		if !ok {
			return e
		}
		_, generic := c.gclasses[name]
		if generic || !(t.IsClass() || (t.IsObject() && t.obj().name != "")) {
			return e
		}
		if provided {
			if c.di.dynamic == nil {
				c.di.dynamic = map[Type]bool{}
			}
			c.di.dynamic[t] = true
		}
		return &TokenRef{Pos: e.Position(), Name: name, T: t, Iface: !t.IsClass(), Provided: provided}
	case *ObjectLit:
		for i := range x.Props {
			if x.Props[i].Spread {
				continue
			}
			x.Props[i].Value = c.tokenize(x.Props[i].Value, false)
		}
	case *ArrayLit:
		for i := range x.Elems {
			x.Elems[i] = c.tokenize(x.Elems[i], false)
		}
	}
	return e
}

// tokenOfWant is the X of a `Token<X>` member of want, if it has one.
func (c *checker) tokenOfWant(want Type) (Type, bool) {
	for _, p := range want.NonNull().parts() {
		if !p.IsClass() {
			continue
		}
		rec, ok := c.instOf[p]
		if ok && rec.generic == "Token" && p.obj().class.decl.Pos.File == fileID(diModule) {
			return rec.args[0], true
		}
	}
	return TypeInvalid, false
}

// tokenRef checks a TokenRef against the type expected where it stands.
func (c *checker) tokenRef(x *TokenRef, want Type) (Type, error) {
	if x.As == TypeInvalid && want != TypeInvalid {
		if target, ok := c.tokenOfWant(want); ok && target != x.T && !x.Iface && assignable(x.T, target) {
			if x.Provided {
				return TypeInvalid, c.errAt(x.Pos, "a provider registered under %s must give a %s, not a %s: register it as %s, or give the interface it implements", x.Name, x.Name, target, x.Name)
			}
			x.As = target
		}
	}
	env := c.diEnv()
	stood := x.T
	if x.As != TypeInvalid {
		stood = x.As
	}
	tok, err := c.instClass(env.gclasses["Token"], []Type{stood}, x.Pos)
	if err != nil {
		return TypeInvalid, err
	}
	fn, args := "classToken", []Type{x.T}
	switch {
	case x.Iface:
		fn = "ifaceToken"
	case x.As != TypeInvalid:
		fn, args = "classTokenAs", []Type{x.As, x.T}
	}
	idx, _, err := c.instFunc(env.gfuncs[fn], args, x.Pos, "")
	if err != nil {
		return TypeInvalid, err
	}
	c.lower(x, &Lowering{Operands: []Expr{&TypeIdx{Pos: x.Pos, T: x.T}}, IsCall: true, Func: idx})
	return tok, nil
}

// --- injectable classes ---

type diOptions struct {
	life     string
	scope    string
	name     string
	tags     []string
	eager    bool
	provides []Type
}

var diLifecycles = []string{"transient", "singleton", "scoped"}

// diDecorators finds the decorators of the di module on a target, by the name
// of the function each one calls.
func (c *checker) diDecorators(decs []*Decorator) map[string]*Decorator {
	out := map[string]*Decorator{}
	for _, d := range decs {
		root := d.Expr
		if call, ok := root.(*Call); ok {
			root = call.Callee
		}
		if name := c.diFuncName(root); name != "" {
			out[name] = d
		}
	}
	return out
}

func (c *checker) literalString(e Expr, what string) (string, error) {
	if s, ok := e.(*StringLit); ok {
		return s.Value, nil
	}
	return "", c.errAt(e.Position(), "%s must be a string literal, so the container can be checked at compile time", what)
}

func (c *checker) literalBool(e Expr, what string) (bool, error) {
	if b, ok := e.(*BoolLit); ok {
		return b.Value, nil
	}
	return false, c.errAt(e.Position(), "%s must be true or false written out, so the container can be checked at compile time", what)
}

// diOptions reads the options object of @injectable, @singleton or @scoped.
func (c *checker) readOptions(e Expr, o *diOptions) error {
	if _, none := e.(*NullLit); none {
		return nil
	}
	lit, ok := e.(*ObjectLit)
	if !ok {
		return c.errAt(e.Position(), "the options of an injectable class must be an object literal, so the container can be checked at compile time")
	}
	for _, p := range lit.Props {
		var err error
		switch p.Name {
		case "lifecycle":
			if o.life, err = c.literalString(p.Value, "'lifecycle'"); err != nil {
				return err
			}
		case "scope":
			if o.scope, err = c.literalString(p.Value, "'scope'"); err != nil {
				return err
			}
		case "name":
			if o.name, err = c.literalString(p.Value, "'name'"); err != nil {
				return err
			}
		case "eager":
			if o.eager, err = c.literalBool(p.Value, "'eager'"); err != nil {
				return err
			}
		case "lazy":
			lazy, err := c.literalBool(p.Value, "'lazy'")
			if err != nil {
				return err
			}
			o.eager = !lazy
		case "tags":
			arr, ok := p.Value.(*ArrayLit)
			if !ok {
				return c.errAt(p.Value.Position(), "'tags' must be an array literal of strings")
			}
			for _, el := range arr.Elems {
				s, err := c.literalString(el, "a tag")
				if err != nil {
					return err
				}
				o.tags = append(o.tags, s)
			}
		case "implements":
			items := []Expr{p.Value}
			if arr, ok := p.Value.(*ArrayLit); ok {
				items = arr.Elems
			}
			for _, it := range items {
				tr, ok := it.(*TokenRef)
				if !ok || !tr.Iface {
					return c.errAt(it.Position(), "'implements' must name an interface")
				}
				o.provides = append(o.provides, tr.T)
			}
		}
	}
	return nil
}

// namedInterface reports an interface type that has a name.
func namedInterface(t Type) bool { return t.IsObject() && t.obj().name != "" }

// diClassOf validates the di decorators of k and returns its entry, nil when
// the class is not injectable.
func (c *checker) diClassOf(k *classInfo) (*diClass, error) {
	decs := c.diDecorators(k.decl.Decorators)
	var kinds []string
	for _, n := range []string{"injectable", "singleton", "scoped"} {
		if decs[n] != nil {
			kinds = append(kinds, n)
		}
	}
	if len(kinds) == 0 {
		for _, n := range []string{"inject", "injectAll"} {
			for _, p := range k.decl.Ctor.paramsOrNil() {
				if c.diDecorators(p.Decorators)[n] != nil {
					return nil, c.errAt(p.Pos, "@%s only works on a class marked @injectable, @singleton or @scoped", n)
				}
			}
		}
		return nil, nil
	}
	first := decs[kinds[0]]
	if len(kinds) > 1 {
		return nil, c.errAt(decs[kinds[1]].Pos, "a class takes one of @injectable, @singleton and @scoped, not both @%s and @%s", kinds[0], kinds[1])
	}
	if k.decl.Abstract {
		return nil, c.errAt(first.Pos, "an abstract class cannot be injectable: nothing can create it")
	}
	o := &diOptions{life: "transient"}
	call, _ := first.Expr.(*Call)
	switch kinds[0] {
	case "singleton":
		o.life = "singleton"
	case "scoped":
		o.life = "scoped"
		s, err := c.literalString(call.Args[0], "the scope of @scoped")
		if err != nil {
			return nil, err
		}
		o.scope = s
	}
	optArg := 0
	if kinds[0] == "scoped" {
		optArg = 1
	}
	if call != nil && len(call.Args) > optArg {
		fixed := o.life
		if err := c.readOptions(call.Args[optArg], o); err != nil {
			return nil, err
		}
		if kinds[0] != "injectable" && o.life != fixed {
			return nil, c.errAt(call.Args[optArg].Position(), "@%s already fixes the lifecycle: remove the 'lifecycle' option", kinds[0])
		}
	}
	if o.life != "transient" && o.life != "singleton" && o.life != "scoped" {
		return nil, c.errAt(first.Pos, "unknown lifecycle %q: use \"transient\", \"singleton\" or \"scoped\"", o.life)
	}
	if o.life == "scoped" && o.scope == "" {
		return nil, c.errAt(first.Pos, "a scoped class needs a scope name: @scoped(\"request\") or @injectable({ lifecycle: \"scoped\", scope: \"request\" })")
	}
	if o.life != "scoped" && o.scope != "" {
		return nil, c.errAt(first.Pos, "'scope' only goes with the \"scoped\" lifecycle")
	}
	if o.life == "scoped" && o.eager {
		return nil, c.errAt(first.Pos, "a scoped class cannot be eager: its instance belongs to a scope that does not exist yet")
	}
	if o.eager && o.life != "singleton" {
		return nil, c.errAt(first.Pos, "only a singleton can be eager")
	}
	provides := o.provides
	for _, it := range k.impls {
		if namedInterface(it) {
			provides = append(provides, it)
		}
	}
	seen := map[Type]bool{}
	var uniq []Type
	for _, t := range provides {
		if !seen[t] {
			if !assignable(k.typ, t) {
				return nil, c.errAt(first.Pos, "%s does not satisfy %s, so it cannot be bound to it", k.name, t)
			}
			seen[t] = true
			uniq = append(uniq, t)
		}
	}
	prov := &diProvider{life: byte(indexOf(diLifecycles, o.life)), scope: o.scope, name: o.name, tags: o.tags, eager: o.eager, provides: uniq}
	cl := &diClass{k: k, pos: first.Pos, provides: uniq, prov: prov}
	if err := c.diDeps(cl); err != nil {
		return nil, err
	}
	prov.deps = cl.deps
	return cl, nil
}

func indexOf(xs []string, s string) int {
	for i, x := range xs {
		if x == s {
			return i
		}
	}
	return -1
}

// paramsOrNil are the written constructor parameters of a class, without the
// receiver.
func (f *FuncDecl) paramsOrNil() []Param {
	if f == nil {
		return nil
	}
	ps := f.Params
	if len(ps) > 0 && ps[0].Name == "this" && ps[0].Type == nil {
		ps = ps[1:]
	}
	return ps
}

// diDeps classifies each constructor parameter of an injectable class.
func (c *checker) diDeps(cl *diClass) error {
	k := cl.k
	if k.ctor == nil {
		return nil
	}
	for i, p := range k.ctor.Params[1:] {
		t := k.ctorSig.Params[i+1]
		if p.Rest {
			return c.errAt(p.Pos, "the constructor of %s cannot take a rest parameter: the container resolves each parameter as a dependency", k.name)
		}
		decs := c.diDecorators(p.Decorators)
		dep := diDep{pos: p.Pos, optional: t.IsNullable()}
		base := t.NonNull()
		describe := func() string { return "parameter " + p.Name + " of " + k.name }
		switch {
		case decs["inject"] != nil && decs["injectAll"] != nil:
			return c.errAt(decs["injectAll"].Pos, "%s takes @inject or @injectAll, not both", describe())
		case decs["injectAll"] != nil:
			call := decs["injectAll"].Expr.(*Call)
			tr, ok := call.Args[0].(*TokenRef)
			if !ok || !tr.Iface {
				return c.errAt(call.Args[0].Position(), "@injectAll takes an interface: @injectAll(Logger)")
			}
			if !base.IsArray() || !assignable(tr.T, base.Elem()) || !assignable(base.Elem(), tr.T) {
				return c.errAt(p.Pos, "%s must be typed %s[] to take @injectAll(%s), found %s", describe(), tr.T, tr.T, t)
			}
			dep.kind, dep.typ = vm.DepAll, tr.T
		case decs["inject"] != nil:
			call := decs["inject"].Expr.(*Call)
			switch a := call.Args[0].(type) {
			case *StringLit:
				dep.kind, dep.name = vm.DepName, a.Value
			case *TokenRef:
				if !assignable(a.T, base) {
					return c.errAt(call.Args[0].Position(), "@inject(%s) cannot be given to %s of type %s", a.Name, describe(), t)
				}
				dep.typ = a.T
				if a.Iface {
					dep.kind = vm.DepInterface
				}
			default:
				return c.errAt(call.Args[0].Position(), "@inject takes a class, an interface or a string literal, so the container can be checked at compile time")
			}
		case c.eventMapOf(base) != TypeInvalid:
			dep.kind, dep.name, dep.events = vm.DepName, "$events", c.eventMapOf(base)
		case base.IsClass():
			dep.kind, dep.typ = vm.DepClass, base
		case namedInterface(base):
			dep.kind, dep.typ = vm.DepInterface, base
		default:
			return c.errAt(p.Pos, "cannot inject %s of type %s: only a class or an interface is resolved by its type; name it with @inject(\"name\")", describe(), t)
		}
		cl.deps = append(cl.deps, dep)
	}
	return nil
}

// diRegistration builds the expressions that make the class resolvable: the
// registration of the class itself, and one per interface it provides.
func (c *checker) diRegistration(cl *diClass) ([]Expr, error) {
	env := c.diEnv()
	k, pos := cl.k, cl.pos
	c.bindEntity("$diRegisterClass", env, "diRegisterClass")
	c.bindEntity("$diProvide", env, "diProvide")
	resolver := env.named["Resolver"]
	known := func(t Type) *TypeNode { return &TypeNode{Pos: pos, Known: t} }
	id := func(n string) *Ident { return &Ident{Pos: pos, Name: n} }
	idx := func(t Type) Expr { return &TypeIdx{Pos: pos, T: t} }
	access := func(m string, t Type, args ...Expr) Expr {
		return &Call{Pos: pos, Callee: &Member{Pos: pos, Object: id("r"), Name: m, NamePos: pos},
			TypeArgs: []*TypeNode{known(t)}, Args: args}
	}
	factory := func(result Type, body Expr) Expr {
		return &FuncLit{Pos: pos, Fn: &FuncDecl{Pos: pos, Name: anonymous, NamePos: pos, Arrow: true,
			Params: []Param{{Pos: pos, Name: "r", Type: known(resolver)}}, Result: known(result), ExprBody: body}}
	}
	var args []Expr
	for _, d := range cl.deps {
		opt := ""
		if d.optional {
			opt = "Opt"
		}
		dt := d.typ
		switch d.kind {
		case vm.DepClass:
			args = append(args, access("cls"+opt, dt, idx(dt)))
		case vm.DepInterface:
			args = append(args, access("iface"+opt, dt, idx(dt)))
		case vm.DepAll:
			args = append(args, access("allOf", dt, idx(dt)))
		case vm.DepName:
			if d.events != TypeInvalid {
				args = append(args, access("events", d.events))
				break
			}
			var want Type
			for i, p := range k.ctor.Params[1:] {
				if p.Pos == d.pos {
					want = k.ctorSig.Params[i+1].NonNull()
				}
			}
			args = append(args, access("byName"+opt, want, &StringLit{Pos: pos, Value: d.name}))
		}
	}
	hook := func(name string) (Expr, error) {
		m := k.method(name)
		if m == nil {
			return &NullLit{Pos: pos}, nil
		}
		call := &Call{Pos: pos, Callee: &Member{Pos: pos, Object: id("x"), Name: name, NamePos: pos}}
		var body Stmt = &ExprStmt{Pos: pos, Expr: call}
		switch {
		case len(m.typ.Params()) != 0:
			return nil, c.errAt(pos, "%s.%s must take no parameters", k.name, name)
		case m.typ.Result() == PromiseOf(TypeVoid):
			body = &ExprStmt{Pos: pos, Expr: &AwaitExpr{Pos: pos, Operand: call}}
		case m.typ.Result() != TypeVoid:
			return nil, c.errAt(pos, "%s.%s must return void or Promise<void>", k.name, name)
		}
		return &FuncLit{Pos: pos, Fn: &FuncDecl{Pos: pos, Name: anonymous, NamePos: pos, Arrow: true, Async: true,
			Params: []Param{{Pos: pos, Name: "x", Type: known(k.typ)}}, Result: known(PromiseOf(TypeVoid)),
			Body: &Block{Pos: pos, Stmts: []Stmt{body}}}}, nil
	}
	initFn, err := hook("onInit")
	if err != nil {
		return nil, err
	}
	destroyFn, err := hook("onDestroy")
	if err != nil {
		return nil, err
	}
	var wireFn Expr = &NullLit{Pos: pos}
	if maps := eventMapsOf(k); len(maps) > 0 {
		c.bindEntity("$diWire", env, "diWire")
		var stmts []Stmt
		for _, m := range maps {
			stmts = append(stmts, &ExprStmt{Pos: pos, Expr: &Call{Pos: pos, Callee: id("$diWire"),
				TypeArgs: []*TypeNode{known(k.typ), known(m)}, Args: []Expr{id("x"), id("box"), id("into")}}})
		}
		wireFn = &FuncLit{Pos: pos, Fn: &FuncDecl{Pos: pos, Name: anonymous, NamePos: pos, Arrow: true,
			Params: []Param{{Pos: pos, Name: "x", Type: known(k.typ)}, {Pos: pos, Name: "box", Type: known(env.named["Container"])},
				{Pos: pos, Name: "into", Type: known(ArrayOf(FuncOf(nil, TypeVoid)))}},
			Result: known(TypeVoid), Body: &Block{Pos: pos, Stmts: stmts}}}
	}
	reg := &Call{Pos: pos, Callee: id("$diRegisterClass"), TypeArgs: []*TypeNode{known(k.typ)},
		Args: []Expr{idx(k.typ), factory(k.typ, &NewExpr{Pos: pos, Class: k.name, ClassPos: pos, Args: args}), initFn, destroyFn, wireFn}}
	out := []Expr{reg}
	for _, it := range cl.provides {
		out = append(out, &Call{Pos: pos, Callee: id("$diProvide"), TypeArgs: []*TypeNode{known(it)},
			Args: []Expr{idx(it), idx(k.typ), factory(it, access("cls", k.typ, idx(k.typ)))}})
	}
	return out, nil
}

// diClassStmt runs for each class of the program: if it is injectable, it
// records it for the graph check and builds its registration.
func (c *checker) diClassStmt(s *ClassStmt, k *classInfo) error {
	if c.diEnv() == nil || c.env.mod.Std {
		return nil
	}
	cl, err := c.diClassOf(k)
	if err != nil || cl == nil {
		return err
	}
	exprs, err := c.diRegistration(cl)
	if err != nil {
		return err
	}
	for _, e := range exprs {
		if _, err := c.expr(e); err != nil {
			return err
		}
	}
	s.Register = exprs
	c.di.classes = append(c.di.classes, cl)
	if meta := c.info.Metas[k]; meta != nil {
		meta.provider = cl.prov
	} else {
		c.info.Metas[k] = &classMeta{provider: cl.prov}
	}
	return nil
}

// --- the graph ---

type diWalk struct {
	c      *checker
	byType map[Type]*diClass
	byIf   map[Type][]*diClass
	done   map[*diClass]bool
	path   []*diClass
}

func (w *diWalk) names() string {
	parts := make([]string, len(w.path))
	for i, p := range w.path {
		parts[i] = p.k.name
	}
	return strings.Join(parts, " -> ")
}

// fail reports a problem with the dependency d of the class on top of the
// path: the chain from the root to the dependency, then what is wrong.
func (w *diWalk) fail(d diDep, leaf, format string, args ...any) error {
	chain := w.names()
	if leaf != "" {
		chain += " -> " + leaf
	}
	return w.c.errAt(d.pos, chain+": "+format, args...)
}

func (w *diWalk) visit(cl *diClass) error {
	if w.done[cl] {
		return nil
	}
	w.path = append(w.path, cl)
	defer func() { w.path = w.path[:len(w.path)-1] }()
	for _, d := range cl.deps {
		var targets []*diClass
		switch d.kind {
		case vm.DepName:
			continue
		case vm.DepClass:
			t := w.byType[d.typ]
			if t == nil {
				if d.optional || w.c.di.dynamic[d.typ] {
					continue
				}
				return w.fail(d, d.typ.String(), "%s is not injectable: mark it @injectable, @singleton or @scoped, or register it with container.register", d.typ)
			}
			targets = []*diClass{t}
		case vm.DepInterface:
			impls := w.byIf[d.typ]
			if w.c.di.dynamic[d.typ] {
				continue
			}
			switch {
			case len(impls) == 0 && d.optional:
				continue
			case len(impls) == 0:
				return w.fail(d, d.typ.String(), "no implementation registered for interface %s%s", d.typ, w.c.diHint())
			case len(impls) > 1:
				names := make([]string, len(impls))
				for i, im := range impls {
					names[i] = im.k.name
				}
				return w.fail(d, d.typ.String(), "several implementations of %s (%s): use @inject(Class) or @inject(\"name\")", d.typ, strings.Join(names, ", "))
			}
			targets = impls
		case vm.DepAll:
			targets = w.byIf[d.typ]
		}
		for _, t := range targets {
			for _, p := range w.path {
				if p == t {
					return w.fail(d, t.k.name, "circular dependency")
				}
			}
			if err := w.visit(t); err != nil {
				return err
			}
		}
	}
	w.done[cl] = true
	return nil
}

// diValidate proves the graph of the injectable classes: every dependency
// has exactly one provider, and nothing depends on itself. A provider that
// the program registers through the container API is invisible to it, so a
// dependency on such a type is left to the run-time check.
func (c *checker) diValidate() error {
	w := &diWalk{c: c, byType: map[Type]*diClass{}, byIf: map[Type][]*diClass{}, done: map[*diClass]bool{}}
	for _, cl := range c.di.classes {
		w.byType[cl.k.typ] = cl
		for _, it := range cl.provides {
			w.byIf[it] = append(w.byIf[it], cl)
		}
	}
	referenced := map[*diClass]bool{}
	for _, cl := range c.di.classes {
		for _, d := range cl.deps {
			switch d.kind {
			case vm.DepClass:
				referenced[w.byType[d.typ]] = true
			case vm.DepInterface, vm.DepAll:
				for _, t := range w.byIf[d.typ] {
					referenced[t] = true
				}
			}
		}
	}
	for _, cl := range c.di.classes {
		if cl.prov.life == 1 {
			if err := w.noScoped(cl, cl, map[*diClass]bool{}); err != nil {
				return err
			}
		}
	}
	roots := append([]*diClass{}, c.di.classes...)
	sort.SliceStable(roots, func(i, j int) bool { return !referenced[roots[i]] && referenced[roots[j]] })
	for _, cl := range roots {
		if err := w.visit(cl); err != nil {
			return err
		}
	}
	return nil
}

// noScoped rejects a singleton that reaches a scoped class through its
// dependencies: it would keep the instance of the first scope for ever.
func (w *diWalk) noScoped(root, cl *diClass, seen map[*diClass]bool) error {
	if seen[cl] {
		return nil
	}
	seen[cl] = true
	for _, d := range cl.deps {
		var targets []*diClass
		switch d.kind {
		case vm.DepClass:
			targets = []*diClass{w.byType[d.typ]}
		case vm.DepInterface, vm.DepAll:
			targets = w.byIf[d.typ]
		}
		for _, t := range targets {
			switch {
			case t == nil:
			case t.prov.life == 2:
				return w.c.errAt(d.pos, "%s is a singleton and depends on the scoped %s: it would keep the first scope's instance; make it @scoped or resolve %s inside the scope", root.k.name, t.k.name, t.k.name)
			case t.prov.life == 0:
				if err := w.noScoped(root, t, seen); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// eventMapOf is the E of the library's EventEmitter<E>, which the container
// provides itself (container.events<E>()); TypeInvalid for any other type.
func (c *checker) eventMapOf(t Type) Type {
	if !t.IsClass() || t.obj().class.decl.Pos.File != fileID(eventsModule) {
		return TypeInvalid
	}
	if rec, ok := c.instOf[t]; ok && rec.generic == "EventEmitter" {
		return rec.args[0]
	}
	return TypeInvalid
}

// eventMapsOf lists the event maps whose @OnEvent handlers k declares or
// inherits, each once.
func eventMapsOf(k *classInfo) []Type {
	var out []Type
	for ; k != nil; k = k.base {
		for _, m := range k.eventMaps {
			dup := false
			for _, o := range out {
				dup = dup || o == m
			}
			if !dup {
				out = append(out, m)
			}
		}
	}
	return out
}

// diHint says how a class gets into the program: a class nobody imports is
// invisible to the compiler.
func (c *checker) diHint() string {
	hint := " (the class must be part of the program: import its file"
	if e := c.mods[len(c.mods)-1]; e.ctx != nil && e.ctx.man != nil {
		hint += " or add it to tsv.autoImport.include in " + manifestFile
	}
	return hint + ")"
}

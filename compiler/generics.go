package compiler

import (
	"fmt"
	"slices"
	"strings"

	"github.com/diogofranco85/tsx-vm/stdlib"
)

// Generics by monomorphization (stage 11b); see spec/types.md section 6.
//
// A generic declaration is a template: the parser keeps its tokens, and each
// instantiation parses them again, so every instance owns its AST and the
// checker's per-node tables never mix two instances. The type parameters are
// bound in c.tenv while an instance is resolved and checked.
//
// ponytail: a generic body is checked per instance, not once in the abstract,
// so `a + b` on an unconstrained T is only rejected for the instances that
// misuse it. Add an abstract pass over constraints when that matters.

// generics is the checker's generic state.
type generics struct {
	// tenv binds the type parameters of the instance being resolved or
	// checked.
	tenv map[string]Type
	// cur is the instance being built or checked, for cycle reports.
	cur *inst

	gfuncs map[string]*gfunc
	// stdfuncs are the standard library's generic functions (stdlib/array.tsv),
	// parsed on first use and kept apart from the program's names.
	stdfuncs map[string]*gfunc
	gclasses map[string]*ClassDecl
	gifaces  map[string]*InterfaceDecl

	cinst map[string]*classInfo
	// shosts are the stand-in owners of the static methods of generic classes.
	shosts map[*ClassDecl]*classInfo
	iinst  map[string]Type
	finst  map[string]int
	// instOf records the generic and the arguments of every class and
	// interface instance, to infer from an argument of type Box<number>.
	instOf map[Type]instRec

	// pending are instances created before the classes were built;
	// instClasses every instance class, in build order.
	pending     []*classInfo
	instClasses []*classInfo
	classPhase  bool
	// queue holds the body checks of instances, run after everything else.
	queue     []func() error
	ifaceDone map[string]bool
	// restLits are the array literals a call built from the arguments of a
	// rest parameter (stage 34a), for the wording of an arity or type error.
	restLits map[*ArrayLit]restInfo
	// tooEarly is set by a keyof or indexed access on a class whose members
	// are not laid out yet; the alias pass retries once they are.
	tooEarly bool
}

func newGenerics() generics {
	return generics{stdfuncs: map[string]*gfunc{},

		gfuncs: map[string]*gfunc{}, gclasses: map[string]*ClassDecl{}, gifaces: map[string]*InterfaceDecl{},
		cinst: map[string]*classInfo{}, iinst: map[string]Type{}, finst: map[string]int{},
		instOf: map[Type]instRec{}, ifaceDone: map[string]bool{}, restLits: map[*ArrayLit]restInfo{},
	}
}

// gfunc is a generic function template. std marks the standard library's,
// whose instances are synthetic: no line table, and a scope that sees nothing
// the user declared.
type gfunc struct {
	decl *FuncDecl
	file string
	std  bool
}

type instRec struct {
	generic string
	args    []Type
}

// inst is one instantiation, linked to the one that asked for it.
type inst struct {
	generic string
	name    string
	args    []Type
	parent  *inst
	at      Pos // where the instantiation was asked for
}

func typeKey(ts []Type) string {
	var b strings.Builder
	for _, t := range ts {
		fmt.Fprintf(&b, ",%d", int(t))
	}
	return b.String()
}

func instName(base string, ts []Type) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = t.String()
	}
	return base + "<" + strings.Join(parts, ", ") + ">"
}

// withEnv binds env (and, when given, the current instance) until the
// returned function runs.
func (c *checker) withEnv(env map[string]Type, in *inst) func() {
	savedEnv, savedCur := c.tenv, c.cur
	c.tenv = env
	if in != nil {
		c.cur = in
	}
	return func() { c.tenv, c.cur = savedEnv, savedCur }
}

// enter starts an instantiation. An instance that asks, through the chain of
// the instances being built, for the same generic again with a type that
// contains an earlier argument would expand without end: that is the cycle.
func (c *checker) enter(generic, name string, args []Type, at Pos) (*inst, error) {
	in := &inst{generic: generic, name: name, args: args, parent: c.cur, at: at}
	for a := c.cur; a != nil; a = a.parent {
		if a.generic != generic || !c.grows(args, a.args) {
			continue
		}
		var chain []string
		for x := in; ; x = x.parent {
			chain = append([]string{x.name}, chain...)
			if x == a {
				break
			}
		}
		return nil, c.errAt(at, "recursive instantiation of %q would expand without end: %s", generic, strings.Join(chain, " -> "))
	}
	return in, nil
}

// grows reports a type argument that properly contains the one it replaces.
func (c *checker) grows(now, before []Type) bool {
	for i := range now {
		if i < len(before) && now[i] != before[i] && c.occurs(now[i], before[i]) {
			return true
		}
	}
	return false
}

func (c *checker) occurs(t, sub Type) bool {
	for _, p := range t.parts() {
		if p == sub {
			return true
		}
		switch {
		case p.IsArray():
			if c.occurs(p.Elem(), sub) {
				return true
			}
		case p.IsFunc():
			for _, q := range append([]Type{p.Result()}, p.Params()...) {
				if c.occurs(q, sub) {
					return true
				}
			}
		case p.IsTuple():
			for _, q := range p.TupleElems() {
				if c.occurs(q, sub) {
					return true
				}
			}
		case p.IsClass() || p.IsObject():
			for _, q := range c.instOf[p].args {
				if c.occurs(q, sub) {
					return true
				}
			}
			if p.IsObject() && p.obj().name == "" {
				for _, m := range p.obj().members {
					if c.occurs(m.Type, sub) {
						return true
					}
				}
			}
		}
	}
	return false
}

// bindParams completes the type arguments of a generic (defaults fill the
// missing tail), checks each against its constraint and returns the binding.
func (c *checker) bindParams(params []TypeParam, given []Type, what string, at Pos, base ...map[string]Type) (map[string]Type, []Type, error) {
	min := 0
	for _, p := range params {
		if p.Default == nil {
			min++
		}
	}
	if len(given) > len(params) || len(given) < min {
		want := fmt.Sprint(len(params))
		if min != len(params) {
			want = fmt.Sprintf("%d to %d", min, len(params))
		}
		return nil, nil, c.errAt(at, "%s expects %s type argument(s), found %d", what, want, len(given))
	}
	env := map[string]Type{}
	for _, b := range base {
		for k, v := range b {
			env[k] = v
		}
	}
	full := make([]Type, len(params))
	for i, p := range params {
		if i < len(given) {
			full[i] = given[i]
		} else {
			restore := c.withEnv(env, nil)
			t, err := c.resolve(p.Default)
			restore()
			if err != nil {
				return nil, nil, err
			}
			full[i] = t
		}
		env[p.Name] = full[i]
	}
	for i, p := range params {
		if p.Extends == nil {
			continue
		}
		if ok, pseudo := c.pseudoBound(p.Extends.Name, full[i], isStdFile(fileName(p.Extends.Pos.File))); pseudo {
			if !ok {
				return nil, nil, c.errAt(at, "type %s does not satisfy the constraint %s of type parameter %q in %s",
					full[i], pseudoBounds[p.Extends.Name], p.Name, what)
			}
			continue
		}
		restore := c.withEnv(env, nil)
		// The bound means what the declaring module's names say, not the caller's.
		back := c.inDecl(p.Extends.Pos)
		bound, err := c.resolve(p.Extends)
		back()
		restore()
		if err != nil {
			return nil, nil, err
		}
		// A union of keys would pick Events[K] as the union of the listeners'
		// types, and a listener for one key would be accepted for another.
		if p.Extends.Keyof != nil && isStdFile(fileName(p.Extends.Pos.File)) && full[i].NonNull().IsUnion() && assignable(full[i], bound) {
			return nil, nil, c.errAt(at, "type parameter %q of %s must be a single key of %s, found the union %s; call it once per key",
				p.Name, what, p.Extends.Keyof, full[i])
		}
		if p.Extends.Keyof != nil && !assignable(full[i], bound) && full[i].every(func(t Type) bool { return t == TypeString }) {
			return nil, nil, c.errAt(at, "type parameter %q of %s must be a string literal that is a key of %s (%s); a value of type string cannot be proved to be one",
				p.Name, what, p.Extends.Keyof, bound)
		}
		if !assignable(full[i], bound) {
			return nil, nil, c.errAt(at, "type %s does not satisfy the constraint %s of type parameter %q in %s",
				full[i], bound, p.Name, what)
		}
	}
	return env, full, nil
}

// resolveArgs resolves written type arguments.
func (c *checker) resolveArgs(nodes []*TypeNode) ([]Type, error) {
	out := make([]Type, len(nodes))
	for i, n := range nodes {
		t, err := c.resolve(n)
		if err != nil {
			return nil, err
		}
		if t == TypeVoid {
			return nil, c.errAt(n.Pos, "'void' cannot be a type argument")
		}
		out[i] = t
	}
	return out, nil
}

// isGenericName reports a name declared with type parameters.
func (c *checker) isGenericName(name string) bool {
	if _, ok := c.gclasses[name]; ok {
		return true
	}
	if _, ok := c.gifaces[name]; ok {
		return true
	}
	a, ok := c.aliases[name]
	return ok && len(a.TypeParams) > 0
}

// typeParamsOf lists the type parameters of a generic type name.
func (c *checker) typeParamsOf(name string) []TypeParam {
	switch {
	case c.gclasses[name] != nil:
		return c.gclasses[name].TypeParams
	case c.gifaces[name] != nil:
		return c.gifaces[name].TypeParams
	case c.aliases[name] != nil:
		return c.aliases[name].TypeParams
	}
	return nil
}

func allDefaults(ps []TypeParam) bool {
	for _, p := range ps {
		if p.Default == nil {
			return false
		}
	}
	return true
}

// resolveGeneric resolves a reference to a generic class, interface or
// alias, or a type written with arguments that has none.
func (c *checker) resolveGeneric(tn *TypeNode) (Type, error) {
	args, err := c.resolveArgs(tn.Args)
	if err != nil {
		return TypeInvalid, err
	}
	if d, ok := c.gclasses[tn.Name]; ok {
		return c.instClass(d, args, tn.Pos)
	}
	if d, ok := c.gifaces[tn.Name]; ok {
		return c.instIface(d, args, tn.Pos)
	}
	if a, ok := c.aliases[tn.Name]; ok && len(a.TypeParams) > 0 {
		return c.instAlias(a, args, tn.Pos)
	}
	if _, ok := builtinTypes[tn.Name]; ok {
		return TypeInvalid, c.errAt(tn.Pos, "type %q is not generic", tn.Name)
	}
	_, isNamed := c.named[tn.Name]
	_, isEnum := c.enums[tn.Name]
	_, isAlias := c.aliases[tn.Name]
	if isNamed || isEnum || isAlias {
		return TypeInvalid, c.errAt(tn.Pos, "type %q is not generic", tn.Name)
	}
	return TypeInvalid, c.errAt(tn.Pos, "unknown type %q", tn.Name)
}

func (c *checker) instAlias(a *AliasDecl, args []Type, at Pos) (Type, error) {
	env, full, err := c.bindParams(a.TypeParams, args, fmt.Sprintf("type %q", a.Name), at)
	if err != nil {
		return TypeInvalid, err
	}
	key := "alias " + declKey(a.Pos, a.Name) + typeKey(full)
	if c.resolving[key] {
		return TypeInvalid, c.errAt(a.NamePos, "type %q refers to itself", a.Name)
	}
	in, err := c.enter("alias "+a.Name, instName(a.Name, full), full, at)
	if err != nil {
		return TypeInvalid, err
	}
	c.resolving[key] = true
	defer delete(c.resolving, key)
	defer c.withEnv(env, in)()
	defer c.inDecl(a.Pos)()
	return c.resolve(a.Type)
}

// --- interfaces ---

// baseMembers collects the members an interface inherits from its extends
// list, the bases being plain or generic interfaces.
func (c *checker) baseMembers(owner string, extends []*TypeNode) ([]member, error) {
	var inherited []member
	for _, e := range extends {
		var bt Type
		if base, ok := c.ifaces[e.Name]; ok && len(e.Args) == 0 {
			if err := c.resolveInterface(base, c.ifaceDone); err != nil {
				return nil, err
			}
			bt = c.named[base.Name]
		} else if _, generic := c.gifaces[e.Name]; generic || len(e.Args) > 0 {
			t, err := c.resolve(e)
			if err != nil {
				return nil, err
			}
			if !t.IsObject() || t.obj().name == "" {
				return nil, c.errAt(e.Pos, "an interface can only extend an interface; %q is not one", e.Name)
			}
			bt = t
		} else {
			return nil, c.errAt(e.Pos, "an interface can only extend an interface; %q is not one", e.Name)
		}
		for _, m := range bt.obj().members {
			for _, prev := range inherited {
				if prev.Name == m.Name && !equivalent(prev.Type, m.Type) {
					return nil, c.errAt(e.Pos, "member %q has different types in the base interfaces of %q", m.Name, owner)
				}
			}
			inherited = append(inherited, m)
		}
	}
	return inherited, nil
}

func (c *checker) instIface(d *InterfaceDecl, args []Type, at Pos) (Type, error) {
	env, full, err := c.bindParams(d.TypeParams, args, fmt.Sprintf("interface %q", d.Name), at)
	if err != nil {
		return TypeInvalid, err
	}
	key := declKey(d.Pos, d.Name) + typeKey(full)
	if t, ok := c.iinst[key]; ok {
		return t, nil
	}
	name := instName(d.Name, full)
	in, err := c.enter("interface "+d.Name, name, full, at)
	if err != nil {
		return TypeInvalid, err
	}
	t := newObjectType(typeObject, &objInfo{name: name})
	c.iinst[key] = t
	c.instOf[t] = instRec{d.Name, full}
	defer c.withEnv(env, in)()
	defer c.inDecl(d.Pos)()
	inherited, err := c.baseMembers(name, d.Extends)
	if err != nil {
		return TypeInvalid, err
	}
	ms, err := c.members(d.Props, inherited)
	if err != nil {
		return TypeInvalid, err
	}
	t.obj().members = ms
	return t, nil
}

// --- classes ---

// instClass returns the class type Box<args>, creating it on first use. The
// instance is built at once when the program's classes are, and queued
// otherwise (an alias or an interface may name it before they are).
func (c *checker) instClass(d *ClassDecl, args []Type, at Pos) (Type, error) {
	env, full, err := c.bindParams(d.TypeParams, args, fmt.Sprintf("class %q", d.Name), at)
	if err != nil {
		return TypeInvalid, err
	}
	key := declKey(d.Pos, d.Name) + typeKey(full)
	if k, ok := c.cinst[key]; ok {
		return k.typ, nil
	}
	name := instName(d.Name, full)
	in, err := c.enter("class "+d.Name, name, full, at)
	if err != nil {
		return TypeInvalid, err
	}
	p := &parser{file: fileName(d.Pos.File), toks: d.Toks, std: isStdFile(fileName(d.Pos.File))}
	nd, err := p.classDecl()
	if err != nil {
		return TypeInvalid, err
	}
	nd.Name, nd.TypeParams = name, nil
	nd.Members = slices.DeleteFunc(nd.Members, func(m *ClassMember) bool { return m.Static }) // statics belong to staticHost
	k := &classInfo{decl: nd, name: name, smethods: map[string]*FuncDecl{}, tenv: env, inst: in,
		gmethods: map[string]*ClassMember{}, gstatics: map[string]*ClassMember{}}
	k.typ = newObjectType(typeClass, &objInfo{name: name, class: k})
	c.cinst[key] = k
	c.instOf[k.typ] = instRec{d.Name, full}
	func() {
		defer c.withEnv(env, in)()
		defer c.inDecl(d.Pos)()
		if nd.Extends != nil {
			var bt Type
			if bt, err = c.resolve(nd.Extends); err != nil {
				return
			}
			if !bt.IsClass() {
				err = c.errAt(nd.Extends.Pos, "a class can only extend a class; %q is not one", nd.Extends.Name)
				return
			}
			k.base = bt.obj().class
			k.base.subs = append(k.base.subs, k)
		}
	}()
	if err != nil {
		return TypeInvalid, err
	}
	c.queue = append(c.queue, func() error {
		defer c.withEnv(k.tenv, k.inst)()
		defer c.inDecl(d.Pos)()
		if err := c.checkImplements(k); err != nil {
			return err
		}
		return c.checkClassBodies(k)
	})
	if !c.classPhase {
		c.pending = append(c.pending, k)
		return k.typ, nil
	}
	return k.typ, c.ensureBuilt(k)
}

// ensureBuilt lays a class out once, its base first.
func (c *checker) ensureBuilt(k *classInfo) error {
	switch k.state {
	case classBuilt:
		return nil
	case classBuilding:
		return c.errAt(k.decl.NamePos, "class %q extends itself", k.name)
	}
	k.state = classBuilding
	if k.base != nil {
		if err := c.ensureBuilt(k.base); err != nil {
			return err
		}
	}
	defer c.withEnv(k.tenv, k.inst)()
	defer c.inDecl(k.decl.Pos)()
	if err := c.buildClass(k); err != nil {
		return err
	}
	k.state = classBuilt
	if k.inst != nil {
		c.instClasses = append(c.instClasses, k)
	}
	return nil
}

// drainPending builds the class instances created before the classes were.
func (c *checker) drainPending() error {
	for len(c.pending) > 0 {
		k := c.pending[0]
		c.pending = c.pending[1:]
		if err := c.ensureBuilt(k); err != nil {
			return err
		}
	}
	return nil
}

// drain builds the pending instances and runs the queued body checks, which
// may create more of both.
func (c *checker) drain() error {
	for {
		switch {
		case len(c.pending) > 0:
			k := c.pending[0]
			c.pending = c.pending[1:]
			if err := c.ensureBuilt(k); err != nil {
				return err
			}
		case len(c.queue) > 0:
			job := c.queue[0]
			c.queue = c.queue[1:]
			if err := job(); err != nil {
				return err
			}
		default:
			return nil
		}
	}
}

// genericMethod finds a generic method of k or of a base class.
func (k *classInfo) genericMethod(name string, static bool) (*classInfo, *ClassMember) {
	for cur := k; cur != nil; cur = cur.base {
		set := cur.gmethods
		if static {
			set = cur.gstatics
		}
		if m, ok := set[name]; ok {
			return cur, m
		}
	}
	return nil, nil
}

// --- functions and methods ---

// instFunc returns the function table index and signature of a generic
// function instance. display overrides the instance's name.
func (c *checker) instFunc(g *gfunc, args []Type, at Pos, display string) (int, Signature, error) {
	d := g.decl
	env, full, err := c.bindParams(d.TypeParams, args, fmt.Sprintf("function %q", d.Name), at)
	if err != nil {
		return 0, Signature{}, err
	}
	name := display
	if name == "" {
		name = instName(d.Name, full)
	}
	key := declKey(d.Pos, name) + typeKey(full)
	if idx, ok := c.finst[key]; ok {
		return idx, c.info.Sigs[idx], nil
	}
	in, err := c.enter("function "+d.Name, name, full, at)
	if err != nil {
		return 0, Signature{}, err
	}
	home := c.envs[d.Pos.File]
	if g.std {
		home = c.stdEnv
	}
	p := &parser{file: g.file, toks: d.Toks, std: g.std}
	var fn *FuncDecl
	if d.Arrow {
		fn, err = p.genericArrowDecl()
	} else {
		fn, err = p.funcDecl()
	}
	if err != nil {
		return 0, Signature{}, err
	}
	fn.Name, fn.TypeParams, fn.Toks, fn.Synthetic = name, nil, nil, g.std
	fn.VoidReturn = g.std || isStdFile(fileName(d.Pos.File))
	restore := c.withEnv(env, in)
	back := c.use(home)
	sig, err := c.signature(fn)
	back()
	restore()
	if err != nil {
		return 0, Signature{}, err
	}
	idx := c.register(fn, sig)
	c.finst[key] = idx
	c.queue = append(c.queue, func() error {
		defer c.withEnv(env, in)()
		defer c.use(home)()
		if !g.std {
			return c.checkFunc(fn)
		}
		outerFn, outerScope := c.fn, c.scope
		defer func() { c.fn, c.scope = outerFn, outerScope }()
		// A fresh scope with no parent: nothing the user declares is
		// visible, so a user variable called Math cannot change the helper.
		c.fn = &fnState{decl: fn, result: bodyResult(fn, sig.Result), upIndex: map[*symbol]int{}, hint: TypeInvalid}
		c.scope = newScope(nil)
		c.scope.fn = c.fn
		if err := c.body(fn, sig); err != nil {
			return fmt.Errorf("internal error: helper %s: %w", name, err)
		}
		return nil
	})
	return idx, sig, nil
}

// instMethod instantiates a generic method of owner, which is checked with
// the class's own type arguments in scope. A method of a class takes the
// receiver first; a static one does not.
func (c *checker) instMethod(owner *classInfo, m *ClassMember, args []Type, at Pos) (int, Signature, error) {
	what := fmt.Sprintf("method %q", m.Name)
	env, full, err := c.bindParams(m.Fn.TypeParams, args, what, at, owner.tenv)
	if err != nil {
		return 0, Signature{}, err
	}
	name := instName(owner.name+"."+m.Name, full)
	key := declKey(owner.decl.Pos, name) + typeKey(full)
	if idx, ok := c.finst[key]; ok {
		return idx, c.info.Sigs[idx], nil
	}
	in, err := c.enter("method "+m.Name, name, full, at)
	if err != nil {
		return 0, Signature{}, err
	}
	// The method's tokens are parsed as the only member of a class.
	first := m.Toks[0]
	at0 := func(kind TokenKind, text string) Token {
		return Token{Kind: kind, Text: text, Str: text, Line: first.Line, Col: first.Col, File: first.File}
	}
	toks := []Token{at0(KwClass, "class"), at0(TokIdent, "$m"), at0(PuncLBrace, "{")}
	toks = append(toks, m.Toks[:len(m.Toks)-3]...)
	toks = append(toks, at0(PuncRBrace, "}"), at0(TokEOF, ""), at0(TokEOF, ""), at0(TokEOF, ""))
	p := &parser{file: fileName(first.File), toks: toks, std: isStdFile(fileName(first.File))}
	wrap, err := p.classDecl()
	if err != nil {
		return 0, Signature{}, err
	}
	member := wrap.Members[0]
	fn := member.Fn
	fn.Name, fn.TypeParams = name, nil
	fn.Lib = isStdFile(fileName(owner.decl.Pos.File))
	fn.VoidReturn = fn.Lib // a std method may `return await f()` of a void value when R is void
	merged := map[string]Type{}
	for k, v := range owner.tenv {
		merged[k] = v
	}
	for k, v := range env {
		merged[k] = v
	}
	restore := c.withEnv(merged, in)
	back := c.inDecl(owner.decl.Pos)
	sig, err := c.methodSig(fn)
	back()
	restore()
	if err != nil {
		return 0, Signature{}, err
	}
	if !m.Static {
		fn.Params = append([]Param{{Pos: fn.Pos, Name: "this"}}, fn.Params...)
		sig = Signature{Name: name, Params: append([]Type{owner.typ}, sig.Params...), Result: sig.Result, Rest: sig.Rest}
	}
	sig.Name = name
	idx := c.register(fn, sig)
	c.finst[key] = idx
	c.queue = append(c.queue, func() error {
		defer c.withEnv(merged, in)()
		defer c.inDecl(owner.decl.Pos)()
		savedClass, savedStatic := c.class, c.inStatic
		c.class, c.inStatic = owner, m.Static
		defer func() { c.class, c.inStatic = savedClass, savedStatic }()
		return c.checkFunc(fn)
	})
	return idx, sig, nil
}

// --- inference ---

// inferer binds the type parameters of one call from its arguments.
type inferer struct {
	c      *checker
	params []TypeParam
	// base is the environment outside the parameters, such as the type
	// arguments of the class a generic method belongs to.
	base  map[string]Type
	bound map[string]Type
}

func (in *inferer) isParam(name string) bool {
	for _, p := range in.params {
		if p.Name == name {
			return true
		}
	}
	return false
}

func (in *inferer) env() map[string]Type {
	env := map[string]Type{}
	for k, v := range in.base {
		env[k] = v
	}
	for k, v := range in.bound {
		env[k] = v
	}
	return env
}

// keyParam reports a type parameter bounded by `keyof T`, which keeps the
// literal type of its argument: `f("data")` binds K to "data", not string.
func (in *inferer) keyParam(name string) bool {
	for _, p := range in.params {
		if p.Name == name {
			return p.Extends != nil && (p.Extends.Keyof != nil || p.Extends.Name == "$route")
		}
	}
	return false
}

// routeParam reports a type parameter bounded by `$route`: its argument must
// be a string literal (the router types ctx.params from it).
func (in *inferer) routeParam(name string) bool {
	for _, p := range in.params {
		if p.Name == name {
			return p.Extends != nil && p.Extends.Name == "$route"
		}
	}
	return false
}

func (in *inferer) bind(name string, t Type) {
	if t == TypeVoid || t == TypeNever || t == TypeInvalid {
		return
	}
	if in.keyParam(name) {
		if prev, done := in.bound[name]; done && prev != t {
			t = UnionOf([]Type{prev, t})
		}
		in.bound[name] = t
		return
	}
	if u := inferred(t); u != t {
		t = u // an enum keeps its type; widen would make it number
	} else {
		t = widen(t)
	}
	if prev, done := in.bound[name]; done {
		// The common type: a later argument whose type accepts the bound one replaces it.
		if prev != t && assignable(prev, t) {
			in.bound[name] = t
		}
		return
	}
	in.bound[name] = t
}

// unresolved names a type parameter of the call that n mentions and that has
// no type yet, or "".
func (in *inferer) unresolved(n *TypeNode) string {
	if n == nil {
		return ""
	}
	if in.isParam(n.Name) {
		if _, ok := in.bound[n.Name]; !ok {
			return n.Name
		}
	}
	kids := append(append(append([]*TypeNode{n.Elem, n.Result}, n.Members...), n.Params...), n.Tuple...)
	kids = append(kids, n.Args...)
	kids = append(kids, n.Keyof, n.IndexObj, n.IndexKey)
	for _, p := range n.Props {
		kids = append(kids, p.Type)
	}
	for _, k := range kids {
		if name := in.unresolved(k); name != "" {
			return name
		}
	}
	return ""
}

func (in *inferer) resolve(n *TypeNode) (Type, error) {
	// The type was written in the callee's module, which may name what the
	// caller's module never imported (a Resolver, for `call((r) => ...)`).
	defer in.c.inDecl(n.Pos)()
	defer in.c.withEnv(in.env(), nil)()
	return in.c.resolve(n)
}

// unify matches a parameter's written type against an argument's type and
// binds the type parameters it meets. What does not match binds nothing: the
// assignability check that follows reports it.
func (in *inferer) unify(n *TypeNode, t Type) {
	if n == nil || t == TypeInvalid {
		return
	}
	switch {
	case n.Known != TypeInvalid || n.Literal != nil:
	case n.Keyof != nil || n.IndexObj != nil:
		// Nothing to learn from a type computed from others.
	case n.IsFunc:
		if t.IsFunc() {
			ps := t.Params()
			for i, pn := range n.Params {
				if i < len(ps) {
					in.unify(pn, ps[i])
				}
			}
			in.unify(n.Result, t.Result())
		}
	case n.IsTuple:
		if t.IsTuple() {
			for i, en := range n.Tuple {
				if i < len(t.TupleElems()) {
					in.unify(en, t.TupleElems()[i])
				}
			}
		}
	case n.IsObject:
		if t.NonNull().hasMembers() {
			for _, p := range n.Props {
				if m, ok := t.NonNull().obj().member(p.Name); ok {
					in.unify(p.Type, m.Type)
				}
			}
		}
	case n.Elem != nil:
		if t.NonNull().IsArray() {
			in.unify(n.Elem, t.NonNull().Elem())
		}
	case n.Members != nil:
		nullable := false
		var bare *TypeNode
		for _, m := range n.Members {
			switch {
			case m.Name == "null":
				nullable = true
			case in.isParam(m.Name) && len(m.Args) == 0:
				bare = m
			default:
				in.unify(m, t.NonNull())
			}
		}
		if bare != nil {
			if nullable {
				t = t.NonNull()
			}
			in.bind(bare.Name, t)
		}
	case n.Name == "Promise" && len(n.Args) == 1:
		if t.NonNull().IsPromise() {
			if e := t.NonNull().Elem(); e == TypeVoid && in.isParam(n.Args[0].Name) && len(n.Args[0].Args) == 0 {
				// An async arrow without a value is Promise<void>: R is void.
				if _, done := in.bound[n.Args[0].Name]; !done {
					in.bound[n.Args[0].Name] = TypeVoid
				}
			} else {
				in.unify(n.Args[0], e)
			}
		}
	case len(n.Args) > 0:
		if rec, ok := in.c.instanceNamed(t.NonNull(), n.Name); ok {
			for i, an := range n.Args {
				if i < len(rec.args) {
					in.unify(an, rec.args[i])
				}
			}
		} else if el, ok := in.c.iteratedElem(t); ok && n.Name == "Iterable" && len(n.Args) == 1 {
			in.unify(n.Args[0], el) // Iterable is structural
		} else if el, ok := in.c.asyncIteratedElem(t); ok && n.Name == "AsyncIterable" && len(n.Args) == 1 {
			in.unify(n.Args[0], el)
		}
	case in.isParam(n.Name):
		in.bind(n.Name, t)
	}
}

// unifyExpected learns from the type a call's result is expected to have,
// binding only the parameters nothing else bound.
func (in *inferer) unifyExpected(n *TypeNode, want Type) {
	saved := in.bound
	in.bound = map[string]Type{}
	in.unify(n, want)
	for k, v := range in.bound {
		if _, done := saved[k]; !done {
			saved[k] = v
		}
	}
	in.bound = saved
}

// instanceNamed finds the instance of the generic called name that t is, or
// that a class t extends.
func (c *checker) instanceNamed(t Type, name string) (instRec, bool) {
	for {
		if rec, ok := c.instOf[t]; ok && rec.generic == name {
			return rec, true
		}
		if !t.IsClass() || t.obj().class.base == nil {
			return instRec{}, false
		}
		t = t.obj().class.base.typ
	}
}

func (in *inferer) cannotInfer(name string, at Pos, what string) error {
	return in.c.errAt(at, "cannot infer type argument %q of %q from the arguments; write the type arguments explicitly", name, what)
}

// contextFor is the function type a context-sensitive argument is checked
// against: the parameters of the written function type, resolved with what is
// bound so far, and its result when that is already known.
func (in *inferer) contextFor(n *TypeNode, lit *FuncLit, what string) (Type, error) {
	if n != nil && (n.IndexObj != nil || n.Keyof != nil) && in.unresolved(n) == "" {
		// `listener: Events[K]`: with K bound it is the function type the
		// argument is checked against.
		t, err := in.resolve(n)
		if err != nil {
			return TypeInvalid, err
		}
		if t.IsFunc() && !t.IsNullable() {
			return t, nil
		}
		return TypeInvalid, nil
	}
	if n == nil || !n.IsFunc {
		return TypeInvalid, nil
	}
	params := make([]Type, len(n.Params))
	for i, pn := range n.Params {
		if name := in.unresolved(pn); name != "" {
			return TypeInvalid, in.cannotInfer(name, lit.Pos, what)
		}
		t, err := in.resolve(pn)
		if err != nil {
			return TypeInvalid, err
		}
		params[i] = t
	}
	result := TypeInvalid
	if in.unresolved(n.Result) == "" {
		var err error
		if result, err = in.resolve(n.Result); err != nil {
			return TypeInvalid, err
		}
	}
	return funcOf(params, result, n.Rest), nil
}

// contextSensitive reports a function literal with an unannotated parameter,
// which can only be checked once the other arguments have fixed its types.
func contextSensitive(e Expr) bool {
	lit, ok := e.(*FuncLit)
	if !ok {
		return false
	}
	for _, p := range lit.Fn.Params {
		if p.Type == nil {
			return true
		}
	}
	return false
}

// inferArgs completes the type arguments of a generic call or `new`. nodes
// are the parameters' written types, one per argument. With every argument
// written there is nothing to infer and the arguments are left unchecked;
// otherwise they are checked here, once, and their types returned.
func (c *checker) inferArgs(params []TypeParam, base map[string]Type, nodes []*TypeNode, args []Expr,
	explicit []Type, what string, at Pos) (targs, types []Type, err error) {
	res, want := c.inferRes, c.inferWant
	c.inferRes, c.inferWant = nil, TypeInvalid
	n := len(params)
	if len(explicit) > n {
		return nil, nil, c.errAt(at, "%q expects at most %d type argument(s), found %d", what, n, len(explicit))
	}
	in := &inferer{c: c, params: params, base: base, bound: map[string]Type{}}
	if err := in.tied(explicit, at, what); err != nil {
		return nil, nil, err
	}
	if len(explicit) == n {
		return explicit, nil, nil
	}
	for i, t := range explicit {
		in.bound[params[i].Name] = t
	}
	types = make([]Type, len(args))
	mentions := &inferer{params: params}
	// An object literal waits for the other arguments, so what they bound
	// flows into it as its expected type (`override(Logger, { useValue: x })`).
	for pass := 0; pass < 2; pass++ {
		for i, a := range args {
			_, obj := a.(*ObjectLit)
			if contextSensitive(a) || mentions.unresolved(nodes[i]) == "" || obj != (pass == 1) {
				continue
			}
			if pass == 1 && in.unresolved(nodes[i]) == "" {
				continue
			}
			if rest, packed := a.(*ArrayLit); packed && c.isRest(rest) {
				// The trailing arguments of a rest parameter: only a `T[]`
				// rest teaches anything, one element at a time.
				if nodes[i].Elem != nil {
					for _, el := range rest.Elems {
						if _, sp := el.(*Spread); sp || contextSensitive(el) {
							continue
						}
						t, err := c.expr(el)
						if err != nil {
							return nil, nil, err
						}
						in.unify(nodes[i].Elem, t)
					}
				}
				continue
			}
			t, err := c.expr(a)
			if err != nil {
				return nil, nil, err
			}
			if _, isLit := a.(*StringLit); !isLit && nodes[i].Name != "" && in.routeParam(nodes[i].Name) && len(nodes[i].Args) == 0 {
				return nil, nil, in.c.errAt(a.Position(), "a route must be a string literal so that its parameters can be typed, found %s", t)
			}
			if lit, ok := a.(*StringLit); ok && nodes[i].Name != "" && in.keyParam(nodes[i].Name) && len(nodes[i].Args) == 0 {
				t = literalType(litInfo{base: TypeString, str: lit.Value})
				c.info.Types[a] = t
			}
			types[i] = t
			in.unify(nodes[i], t)
		}
	}
	for i, a := range args {
		if !contextSensitive(a) {
			continue
		}
		lit := a.(*FuncLit)
		ctx, err := in.contextFor(nodes[i], lit, what)
		if err != nil {
			return nil, nil, err
		}
		t, err := c.funcLit(lit, ctx)
		if err != nil {
			return nil, nil, err
		}
		c.info.Types[a] = t
		types[i] = t
		in.unify(nodes[i], t)
	}
	if res != nil {
		// What the arguments left open comes from the type the context expects.
		in.unifyExpected(res, want)
	}
	targs = make([]Type, n)
	for i, p := range params {
		t, ok := in.bound[p.Name]
		if !ok {
			if p.Default == nil {
				return nil, nil, in.cannotInfer(p.Name, at, what)
			}
			if t, err = in.resolve(p.Default); err != nil {
				return nil, nil, err
			}
			in.bound[p.Name] = t
		}
		targs[i] = t
	}
	return targs, types, nil
}

// tied rejects an explicit type argument for a standard-library parameter
// that has a bound and a default (`D extends $fn = V`): the default ties it to
// another type, so the argument may only repeat that type. Otherwise the bound
// would be checked against a type that is not the receiver's.
func (in *inferer) tied(explicit []Type, at Pos, what string) error {
	for i, t := range explicit {
		p := in.params[i]
		if p.Default == nil || p.Extends == nil || !isStdFile(fileName(p.Extends.Pos.File)) {
			continue
		}
		def, err := in.resolve(p.Default)
		if err != nil {
			return err
		}
		if !assignable(t, def) || !assignable(def, t) {
			return in.c.errAt(at, "type argument %s of %q in %q must be %s, the type it is tied to", t, p.Name, what, def)
		}
	}
	return nil
}

// checkArgs checks the arguments of a generic call against the instance's
// parameters. Arguments inference already checked keep their types.
func (c *checker) checkArgs(args []Expr, params, types []Type, name string) error {
	for i, arg := range args {
		if types != nil && i < len(types) && types[i] != TypeInvalid {
			if !c.assignableTo(types[i], params[i]) {
				return c.errAt(arg.Position(), "argument %d of %q expects %s, found %s", i+1, name, params[i], types[i])
			}
			continue
		}
		if err := c.argument(arg, params[i], i, name); err != nil {
			return err
		}
	}
	return nil
}

func paramNodes(ps []Param) []*TypeNode {
	out := make([]*TypeNode, len(ps))
	for i, p := range ps {
		out[i] = p.Type
	}
	return out
}

// genericCall checks a call to a generic function.
func (c *checker) genericCall(call *Call, g *gfunc) (Type, error) {
	d := g.decl
	if call.Optional {
		return TypeInvalid, c.errAt(call.Pos, "function %q is never null; call it without '?.'", d.Name)
	}
	if err := c.packRest(call, d.Params, fmt.Sprintf("function %q", d.Name)); err != nil {
		return TypeInvalid, err
	}
	if err := c.reorder(call, d.Params, d.Name); err != nil {
		return TypeInvalid, err
	}
	padOptional(call, d.Params)
	if len(call.Args) != len(d.Params) {
		return TypeInvalid, c.errAt(call.Pos, "function %q expects %d argument(s), found %d", d.Name, len(d.Params), len(call.Args))
	}
	explicit, err := c.resolveArgs(call.TypeArgs)
	if err != nil {
		return TypeInvalid, err
	}
	if c.hintCall == call {
		c.inferRes, c.inferWant = d.Result, c.hintType
	}
	targs, types, err := c.inferArgs(d.TypeParams, nil, paramNodes(d.Params), call.Args, explicit, d.Name, call.Pos)
	if err != nil {
		return TypeInvalid, err
	}
	idx, sig, err := c.instFunc(g, targs, call.Pos, "")
	if err != nil {
		return TypeInvalid, err
	}
	if err := c.checkArgs(call.Args, sig.Params, types, d.Name); err != nil {
		return TypeInvalid, err
	}
	c.lower(call, &Lowering{Operands: call.Args, IsCall: true, Func: idx})
	c.invalidateCalls()
	return sig.Result, nil
}

// genericMethodCall checks `obj.m<T>(args)` on a class instance, and
// `C.m<T>(args)` when static.
func (c *checker) genericMethodCall(call *Call, m *Member, t Type, owner *classInfo, gm *ClassMember) (Type, error) {
	fn := gm.Fn
	recv := t
	if _, isSuper := m.Object.(*SuperExpr); isSuper || gm.Static {
		recv = TypeInvalid
	}
	if err := c.checkAccess(m.NamePos, m.Name, gm.Access, owner, recv); err != nil {
		return TypeInvalid, err
	}
	if err := c.packRest(call, fn.Params, fmt.Sprintf("%q", m.Name)); err != nil {
		return TypeInvalid, err
	}
	if err := c.reorder(call, fn.Params, m.Name); err != nil {
		return TypeInvalid, err
	}
	padOptional(call, fn.Params)
	if len(call.Args) != len(fn.Params) {
		return TypeInvalid, c.errAt(call.Pos, "%q expects %d argument(s), found %d", m.Name, len(fn.Params), len(call.Args))
	}
	explicit, err := c.resolveArgs(call.TypeArgs)
	if err != nil {
		return TypeInvalid, err
	}
	targs, types, err := c.inferArgs(fn.TypeParams, owner.tenv, paramNodes(fn.Params), call.Args, explicit, m.Name, call.Pos)
	if err != nil {
		return TypeInvalid, err
	}
	idx, sig, err := c.instMethod(owner, gm, targs, call.Pos)
	if err != nil {
		return TypeInvalid, err
	}
	params := sig.Params
	if !gm.Static {
		params = params[1:]
	}
	if err := c.checkArgs(call.Args, params, types, m.Name); err != nil {
		return TypeInvalid, err
	}
	if gm.Static {
		c.lower(call, &Lowering{Operands: call.Args, IsCall: true, Func: idx})
	} else {
		c.info.Access[call] = &Access{Kind: AccDirect, Type: t, Func: idx}
	}
	c.invalidateCalls()
	return sig.Result, nil
}

// newGeneric resolves the class a `new Box(...)` or `new Box<number>(...)`
// creates, inferring the type arguments from the constructor's arguments. It
// also returns the types of the arguments inference checked.
func (c *checker) newGeneric(x *NewExpr, d *ClassDecl) (*classInfo, []Type, error) {
	explicit, err := c.resolveArgs(x.TypeArgs)
	if err != nil {
		return nil, nil, err
	}
	nodes := c.ctorNodes(d)
	n := len(x.Args)
	if len(nodes) < n {
		n = len(nodes)
	}
	targs, types, err := c.inferArgs(d.TypeParams, nil, nodes[:n], x.Args[:n], explicit, d.Name, x.Pos)
	if err != nil {
		return nil, nil, err
	}
	t, err := c.instClass(d, targs, x.Pos)
	if err != nil {
		return nil, nil, err
	}
	return t.obj().class, types, nil
}

// ctorNodes are the written parameter types of d's constructor; a class
// without one inherits its base's, with the base's type parameters replaced
// by the arguments of `extends`.
func (c *checker) ctorNodes(d *ClassDecl) []*TypeNode {
	if d.Ctor != nil {
		return paramNodes(d.Ctor.Params)
	}
	if d.Extends == nil {
		return nil
	}
	bd, ok := c.gclasses[d.Extends.Name]
	if !ok {
		return nil
	}
	sub := map[string]*TypeNode{}
	for i, tp := range bd.TypeParams {
		if i < len(d.Extends.Args) {
			sub[tp.Name] = d.Extends.Args[i]
		}
	}
	nodes := c.ctorNodes(bd)
	out := make([]*TypeNode, len(nodes))
	for i, n := range nodes {
		out[i] = substNode(n, sub)
	}
	return out
}

func substNode(n *TypeNode, sub map[string]*TypeNode) *TypeNode {
	if n == nil {
		return nil
	}
	if r, ok := sub[n.Name]; ok && len(n.Args) == 0 && !n.IsFunc && !n.IsObject && !n.IsTuple && n.Elem == nil && n.Members == nil && n.Keyof == nil && n.IndexObj == nil {
		return r
	}
	cp := *n
	cp.Elem, cp.Result = substNode(n.Elem, sub), substNode(n.Result, sub)
	cp.Keyof, cp.IndexObj, cp.IndexKey = substNode(n.Keyof, sub), substNode(n.IndexObj, sub), substNode(n.IndexKey, sub)
	for _, f := range []struct{ dst, src *[]*TypeNode }{{&cp.Members, &n.Members}, {&cp.Params, &n.Params}, {&cp.Tuple, &n.Tuple}, {&cp.Args, &n.Args}} {
		if *f.src != nil {
			*f.dst = make([]*TypeNode, len(*f.src))
			for i, k := range *f.src {
				(*f.dst)[i] = substNode(k, sub)
			}
		}
	}
	if n.Props != nil {
		cp.Props = make([]*PropSig, len(n.Props))
		for i, pr := range n.Props {
			q := *pr
			q.Type = substNode(pr.Type, sub)
			cp.Props[i] = &q
		}
	}
	return &cp
}

// checkTemplates validates the generic declarations, so a mistake in one
// that is never instantiated is still reported.
func (c *checker) checkTemplates() error {
	for _, d := range c.gclasses {
		for _, m := range d.Members {
			if err := c.checkStaticOfGeneric(d, m); err != nil {
				return err
			}
		}
	}
	var lists [][]TypeParam
	for _, d := range c.gclasses {
		lists = append(lists, d.TypeParams)
	}
	for _, d := range c.gifaces {
		lists = append(lists, d.TypeParams)
	}
	for _, a := range c.aliases {
		lists = append(lists, a.TypeParams)
	}
	for _, g := range c.gfuncs {
		if !g.std {
			lists = append(lists, g.decl.TypeParams)
		}
	}
	for _, l := range lists {
		if err := c.checkDefaults(l); err != nil {
			return err
		}
	}
	for _, g := range c.gfuncs {
		if err := c.checkParamNames(g.decl); err != nil {
			return err
		}
	}
	return nil
}

// checkDefaults reports a default that does not satisfy its parameter's
// bound. ponytail: only when both are closed types (neither names another
// type parameter, which fails to resolve here); the use site checks the rest.
func (c *checker) checkDefaults(ps []TypeParam) error {
	for _, p := range ps {
		if p.Default == nil || p.Extends == nil {
			continue
		}
		def, err1 := c.resolve(p.Default)
		if _, pseudo := pseudoBounds[p.Extends.Name]; pseudo {
			continue
		}
		bound, err2 := c.resolve(p.Extends)
		if err1 == nil && err2 == nil && !assignable(def, bound) {
			return c.errAt(p.Default.Pos, "default type %s does not satisfy the constraint %s of type parameter %q", def, bound, p.Name)
		}
	}
	return nil
}

// stdFunc returns a generic function of the standard library.
func (c *checker) stdFunc(name string) (*gfunc, error) {
	if len(c.stdfuncs) == 0 {
		for _, src := range []struct{ text, file string }{{stdlib.ArrayLib, "array.tsv"}, {stdlib.PromiseLib, "promise.tsv"}} {
			lib, err := Parse(src.text, src.file)
			if err != nil {
				return nil, fmt.Errorf("internal error: %w", err)
			}
			for _, fn := range lib.Funcs {
				c.stdfuncs[fn.Name] = &gfunc{decl: fn, file: src.file, std: true}
			}
		}
	}
	return c.stdfuncs[name], nil
}

// pseudoBounds are the bounds only the standard library may write, because
// no type of the language says them: any function, a string or an array, any
// promise. The "test" module uses them so a matcher exists only for the
// values it makes sense for (`expect(1).toThrow()` is a compile error).
var pseudoBounds = map[string]string{"$fn": "a function of no parameters", "$len": "a string or an array", "$prom": "a Promise", "$route": "a string literal", "$cb": "a function whose last parameter is a callback (err: Error | null, value) => void"}

// pseudoBound reports whether t meets the pseudo-bound name, and whether name
// is one at all (in a standard-library file).
func (c *checker) pseudoBound(name string, t Type, std bool) (ok, pseudo bool) {
	if _, is := pseudoBounds[name]; !is || !std {
		return false, false
	}
	if t.IsNullable() {
		return false, true
	}
	switch name {
	case "$fn":
		return t.IsFunc() && len(t.Params()) == 0, true
	case "$len":
		return t == TypeString || t.IsArray(), true
	case "$cb":
		_, ok := c.callbackShape(t)
		return ok, true
	case "$route":
		return t.IsLiteral() && t.litBase() == TypeString && t.lit().enum == nil, true
	}
	return t.IsPromise(), true
}

// resolvePseudo resolves `$awaited<T>` (the T of a Promise<T>, void as null,
// else T itself) and `$elem<T>` (the element of an array, a string for a
// string, never for anything else): the library's way to say what a matcher
// of the "test" module accepts, so `expect([1]).toContain("a")` is an error.
func (c *checker) resolvePseudo(tn *TypeNode) (Type, error) {
	t, err := c.resolve(tn.Args[0])
	if err != nil {
		return TypeInvalid, err
	}
	if tn.Name == "$awaited" {
		if t.IsPromise() && !t.IsNullable() {
			return voidToNull(t.Elem()), nil
		}
		return t, nil
	}
	switch {
	case t == TypeString:
		return TypeString, nil
	case t.IsArray():
		return t.Elem(), nil
	}
	return TypeInvalid, c.errAt(tn.Pos, "type %s is not a string or an array", t)
}

// checkStaticOfGeneric enforces stage 47: a generic class may declare static
// methods (the class's type parameters are not in scope there, as in TS, so
// a static that needs a type declares its own); static fields and accessors stay refused.
func (c *checker) checkStaticOfGeneric(d *ClassDecl, m *ClassMember) error {
	if !m.Static {
		return nil
	}
	switch {
	case m.Fn == nil:
		return c.errAt(m.NamePos, "a generic class cannot declare static fields; declare them outside the class")
	case m.Accessor != "":
		return c.errAt(m.NamePos, "a generic class cannot declare static accessors; declare them outside the class")
	}
	// ponytail: a token scan, so a local variable named like a class
	// parameter is refused too; the scope of a type is not tracked here.
	own := map[string]bool{}
	for _, p := range m.Fn.TypeParams {
		own[p.Name] = true
	}
	for _, p := range d.TypeParams {
		if own[p.Name] {
			continue
		}
		for _, t := range m.Toks {
			if t.Kind == TokIdent && t.Text == p.Name {
				return c.errAt(Pos{Line: t.Line, Col: t.Col, File: t.File}, "type parameter %q of class %q is not in scope in a static method", p.Name, d.Name)
			}
		}
	}
	return nil
}

// staticHost is the stand-in owner of the static methods of a generic class:
// they are instantiated per call, with no binding for the class's parameters.
func (c *checker) staticHost(d *ClassDecl) *classInfo {
	if k, ok := c.shosts[d]; ok {
		return k
	}
	k := &classInfo{decl: d, name: d.Name, smethods: map[string]*FuncDecl{}, tenv: map[string]Type{},
		gmethods: map[string]*ClassMember{}, gstatics: map[string]*ClassMember{}}
	for _, m := range d.Members {
		if m.Static && m.Fn != nil && m.Accessor == "" {
			k.gstatics[m.Name] = m
		}
	}
	if c.shosts == nil {
		c.shosts = map[*ClassDecl]*classInfo{}
	}
	c.shosts[d] = k
	return k
}

// genericStaticCall checks `Box.make<U>(args)` on a generic class.
func (c *checker) genericStaticCall(call *Call, m *Member, d *ClassDecl) (Type, error) {
	k := c.staticHost(d)
	gm, ok := k.gstatics[m.Name]
	if !ok {
		return TypeInvalid, c.noProperty(m, "class '"+d.Name+"'")
	}
	return c.genericMethodCall(call, m, TypeInvalid, k, gm)
}

// genericClassOf reports a name that stands for a generic class.
func (c *checker) genericClassOf(e Expr) (*ClassDecl, bool) {
	name, ok := c.nameOf(e)
	if !ok {
		return nil, false
	}
	if id, plain := e.(*Ident); plain {
		if _, isVar := c.scope.lookup(id.Name); isVar {
			return nil, false
		}
	}
	d, ok := c.gclasses[name]
	return d, ok
}

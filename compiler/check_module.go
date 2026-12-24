package compiler

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// The checker's name environment, one per module (stage 13). A module's
// declarations, its imports and the implicit standard-library names all live
// in these maps; the checker's own fields of the same names point at the
// maps of the module being checked and are swapped by setEnv, so the rest of
// the checker keeps reading `c.funcs`, `c.classes` and the like unchanged.

// modEnv is what a module's code can name.
type modEnv struct {
	mod      *Module
	funcs    map[string]*FuncDecl
	aliases  map[string]*AliasDecl
	named    map[string]Type
	classes  map[string]*classInfo
	enums    map[string]*enumInfo
	ifaces   map[string]*InterfaceDecl
	gfuncs   map[string]*gfunc
	gclasses map[string]*ClassDecl
	gifaces  map[string]*InterfaceDecl
	globals  *scope
	// namespaces are the `import * as ns` bindings, by local name.
	namespaces map[string]*Module
	// ordered are the module's own non-generic classes, bases first.
	ordered []*classInfo
}

func newEnv(m *Module) *modEnv {
	return &modEnv{mod: m,
		funcs: map[string]*FuncDecl{}, aliases: map[string]*AliasDecl{}, named: map[string]Type{},
		classes: map[string]*classInfo{}, enums: map[string]*enumInfo{}, ifaces: map[string]*InterfaceDecl{},
		gfuncs: map[string]*gfunc{}, gclasses: map[string]*ClassDecl{}, gifaces: map[string]*InterfaceDecl{},
		globals: newScope(nil), namespaces: map[string]*Module{},
	}
}

// setEnv makes e the environment the checker reads.
func (c *checker) setEnv(e *modEnv) {
	c.env = e
	c.funcs, c.aliases, c.named, c.classes, c.enums = e.funcs, e.aliases, e.named, e.classes, e.enums
	c.ifaces, c.gfuncs, c.gclasses, c.gifaces, c.globals = e.ifaces, e.gfuncs, e.gclasses, e.gifaces, e.globals
	c.file = e.mod.Name
}

// use switches to e until the returned function runs.
func (c *checker) use(e *modEnv) func() {
	prev := c.env
	if e == nil || e == prev {
		return func() {}
	}
	c.setEnv(e)
	return func() { c.setEnv(prev) }
}

// inDecl switches to the environment of the module that declares whatever
// stands at p: a type written in module A means what A's names say, wherever
// the checker happens to be when it needs it.
func (c *checker) inDecl(p Pos) func() { return c.use(c.envs[p.File]) }

// declKey identifies a declaration across modules.
func declKey(p Pos, name string) string { return fmt.Sprintf("%d:%s", p.File, name) }

// bindEntity makes the declaration `name` of module env src visible in the
// current environment as `local`. imported marks a variable that cannot be
// assigned from here.
func (c *checker) bindEntity(local string, src *modEnv, name string) {
	e := c.env
	// A library function may have siblings `name$skip`, `name$only` and
	// `name$todo`, which `name.skip(...)` calls (see modeCall).
	if src.mod.Std {
		for _, mode := range []string{"$skip", "$only", "$todo"} {
			if _, has := src.funcs[name+mode]; has {
				e.funcs[local+mode] = src.funcs[name+mode]
			}
			if _, has := src.gfuncs[name+mode]; has {
				e.gfuncs[local+mode] = src.gfuncs[name+mode]
			}
		}
	}
	if v, ok := src.funcs[name]; ok {
		e.funcs[local] = v
	}
	if v, ok := src.gfuncs[name]; ok {
		e.gfuncs[local] = v
	}
	if v, ok := src.aliases[name]; ok {
		e.aliases[local] = v
	}
	if v, ok := src.named[name]; ok {
		e.named[local] = v
	}
	if v, ok := src.classes[name]; ok {
		e.classes[local] = v
	}
	if v, ok := src.enums[name]; ok {
		e.enums[local] = v
	}
	if v, ok := src.ifaces[name]; ok {
		e.ifaces[local] = v
	}
	if v, ok := src.gclasses[name]; ok {
		e.gclasses[local] = v
	}
	if v, ok := src.gifaces[name]; ok {
		e.gifaces[local] = v
	}
	if sym, ok := src.globals.names[name]; ok {
		cp := *sym
		cp.imported = true
		e.globals.names[local] = &cp
	}
}

// bindIntl makes the exports of tsv:intl visible as the global namespace
// `Intl` (Intl.NumberFormat, Intl.DateTimeFormatOptions...), and its
// extension methods (toLocaleString, localeCompare...) as methods of the
// types they extend.
func (c *checker) bindIntl(m *Module) {
	c.env.namespaces["Intl"] = m
	c.bindExports(m, "Intl")
	for name, e := range m.exports {
		if strings.HasPrefix(name, "ext$") {
			c.bindEntity(name, e.mod.env, e.name)
		}
	}
}

// bindExports makes every export of m visible, under prefix when given.
func (c *checker) bindExports(m *Module, prefix string) {
	names := make([]string, 0, len(m.exports))
	for n := range m.exports {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		e := m.exports[n]
		if e.internal != "" && e.internal != c.env.mod.Pkg {
			continue
		}
		local := n
		if prefix != "" {
			local = prefix + "." + n
		}
		if n == "default" && prefix == "" {
			continue
		}
		c.bindEntity(local, e.mod.env, e.name)
	}
}

// bindImports binds what m imports, and the implicit names every module
// sees: the prelude chunks before it, and the standard modules it mentions.
func (c *checker) bindImports(m *Module, before []*Module) error {
	for _, p := range before {
		if isPrelude(p.Name) {
			c.bindExports(p, "")
		}
	}
	for _, s := range m.implicit {
		if s.Key == stdModuleKey("intl") {
			c.bindIntl(s)
			continue
		}
		c.bindExports(s, "")
	}
	if err := c.bindExtensions(m); err != nil {
		return err
	}
	own := declared(m.File)
	taken := map[string]Pos{}
	claim := func(local string, at Pos) error {
		if own[local] {
			return newError(m.Name, at.Line, at.Col, "%q is already declared in this file", local)
		}
		if prev, dup := taken[local]; dup {
			return newError(m.Name, at.Line, at.Col, "%q is already imported at line %d", local, prev.Line)
		}
		taken[local] = at
		return nil
	}
	internalErr := func(e *exportEntry, name string, at Pos) error {
		if e.internal != "" && e.internal != m.Pkg {
			if e.mod.Pkg != e.mod.Dir {
				return newError(m.Name, at.Line, at.Col,
					"%q is 'internal' to the package of %s: an internal export can only be imported by files of the same package (the directory of its tsv.package.json)",
					name, e.mod.Name)
			}
			return newError(m.Name, at.Line, at.Col,
				"%q is 'internal' to the directory of %s: an internal export can only be imported by files in the same directory",
				name, e.mod.Name)
		}
		return nil
	}
	for _, ri := range m.imports {
		d := ri.decl
		if d.Default == "" && d.Namespace == "" && len(d.Names) == 0 {
			continue
		}
		path := d.Ref.Path
		if d.Default != "" && ri.target.nsDefault() && ri.target.exports["default"] == nil {
			// A standard module's default is the namespace of its named exports
			// (process and cluster declare a real default object).
			if err := claim(d.Default, d.Pos); err != nil {
				return err
			}
			c.env.namespaces[d.Default] = ri.target
			c.bindExports(ri.target, d.Default)
		} else if d.Default != "" {
			e := ri.target.exports["default"]
			if e == nil {
				return newError(m.Name, d.Ref.Pos.Line, d.Ref.Pos.Col, "module %q has no default export", path)
			}
			if err := internalErr(e, "default", d.Pos); err != nil {
				return err
			}
			if err := claim(d.Default, d.Pos); err != nil {
				return err
			}
			c.bindEntity(d.Default, e.mod.env, e.name)
		}
		for _, s := range d.Names {
			e := ri.target.exports[s.Name]
			if e == nil {
				return newError(m.Name, s.Pos.Line, s.Pos.Col, "module %q has no export %q", path, s.Name)
			}
			if err := internalErr(e, s.Name, s.Pos); err != nil {
				return err
			}
			if err := claim(s.Alias, s.Pos); err != nil {
				return err
			}
			c.bindEntity(s.Alias, e.mod.env, e.name)
		}
		if d.Namespace != "" {
			if err := claim(d.Namespace, d.Pos); err != nil {
				return err
			}
			c.env.namespaces[d.Namespace] = ri.target
			c.bindExports(ri.target, d.Namespace)
		}
	}
	return nil
}

// Check resolves names and types for a parsed file and everything it
// imports. It returns the first error found, so a program either type
// checks completely or not at all.
func Check(f *File) (*Info, error) {
	mods, err := loadParsed(f)
	if err != nil {
		return nil, err
	}
	return checkModules(mods)
}

// globalName is the name a module-level variable gets in the program's
// global table: the entry module's own names stay as written, every other
// module's are prefixed with its file, so two modules can both declare `x`.
func (c *checker) globalName(name string) string {
	// A unit names its own globals alike whichever module ends the round.
	if c.env == nil || (c.env.mod == c.mods[len(c.mods)-1] && !c.units) {
		return name
	}
	return c.env.mod.Name + ":" + name
}

func checkModules(mods []*Module) (*Info, error) {
	info, err := checkAll(mods, checkOpts{})
	if err != nil {
		return nil, err
	}
	return info, nil
}

// checkOpts are what `tsv repl` and the language server ask of the checker;
// the zero value is a normal check.
type checkOpts struct {
	// keep, when set, picks the top-level statements the module function runs
	// (`tsv repl` skips what already ran).
	keep func(*Module, Stmt) bool
	// globals, when set, are the global names of the running program, in
	// index order: a global keeps its index, new ones follow (`tsv repl`).
	globals []string
	// inputs are the first lines of the inputs of a `tsv repl` session.
	inputs []int
	// open: classes may gain subclasses this check does not see (a compiled
	// library, a `tsv repl` session), so calls stay virtual.
	open bool
	// units compiles for the per-module cache (stage 55b, compileUnits): open,
	// and every module gets its own init function instead of sharing the
	// <module> function.
	units bool
	// async says the whole program uses async code, which the round of a
	// unit does not see: its loops yield (codegen loopTop).
	async bool
}

// checkAll is checkModules for callers that want more. The Info built so far
// is returned with an error (the language server reads it; the checker stops
// at its first error).
func checkAll(mods []*Module, o checkOpts) (*Info, error) {
	keep := o.keep
	o.open = o.open || o.units
	entry := mods[len(mods)-1]
	module := &FuncDecl{Pos: Pos{Line: 1, Col: 1, File: fileID(entry.Name)}, Name: ModuleName, Body: &Block{}}
	// The big maps are sized from the declarations (a large program has ~25
	// typed expressions and ~12 bound names per function or class), so they
	// do not rehash their way up.
	decls := 0
	for _, m := range mods {
		decls += len(m.File.Funcs) + len(m.File.Classes)
	}
	c := &checker{
		info: &Info{
			Types:      make(map[Expr]Type, decls*20),
			Refs:       make(map[Node]Ref, decls*10),
			LocalCount: make(map[*FuncDecl]int, decls*2),
			FuncIndex:  map[string]int{},
			FuncOf:     make(map[*FuncDecl]int, decls*2),
			Parent:     map[*FuncDecl]*FuncDecl{},
			Captures:   map[*FuncDecl][]Capture{},
			FuncValues: map[Expr]int{},
			ScopeSyms:  make(map[Node][]*symbol, decls*3),
			OptTests:   map[Expr]bool{},
			SelfRefs:   map[*FuncLit]*symbol{},
			Module:     module,
			LocalNames: map[*FuncDecl][]string{},
			Lowered:    map[Expr]*Lowering{},
			Called:     map[*Call]int{},
			Access:     make(map[Expr]*Access, decls*3),
			Bound:      map[*Member]*Bound{},
			Shapes:     map[*ObjectLit]Type{},
			Spreads:    map[*ObjectLit]*spreadPlan{},
			InstanceOf: map[*Binary]Type{},
			Catches:    map[Node]Type{},
			Casts:      map[*AsExpr]Type{},
			ToStrings:  map[Expr]*Call{},
			Exhaustive: map[*Switch]bool{},
			TypeOfs:    map[*Binary]TypeOfTest{},
			SwitchBase: map[*Switch]Type{},
			CaseConsts: map[*Case]Type{},
			Metas:      map[*classInfo]*classMeta{},
			Desugar:    map[Expr]Expr{},
			ArgOrder:   map[Expr][]Expr{},
			Matches:    map[*Match]*MatchPlan{},
			Inits:      map[*FuncDecl]string{module: ""},
		},
		resolving: map[string]bool{},
		missing:   map[*symbol]missingInfo{},

		switchMissing: map[*Switch]string{},
		generics:      newGenerics(),
		envs:          map[int]*modEnv{},
		mods:          mods,
		natives:       map[*FuncDecl]Signature{},
	}
	c.inputStarts = o.inputs
	c.units = o.units
	c.info.UsesAsync = o.async
	if o.globals != nil {
		c.seedGlobals = map[string]int{}
		for i, g := range o.globals {
			c.seedGlobals[g] = i
		}
		c.info.Globals = append([]string(nil), o.globals...)
		c.info.GlobalSyms = make([]*symbol, len(o.globals))
	}
	for _, m := range mods {
		m.env = newEnv(m)
		c.envs[fileID(m.Name)] = m.env
		for _, n := range m.alias {
			c.envs[fileID(n)] = m.env
		}
		if m.Lib != nil {
			c.info.Libs = append(c.info.Libs, LibUse{ID: m.Name, Lib: m.Lib})
		}
		c.info.UsesAsync = c.info.UsesAsync || m.File.UsesAsync
	}
	c.stdEnv = newEnv(&Module{Name: "<std>", Std: true})
	for _, m := range mods {
		if isPrelude(m.Name) {
			c.stdEnv = m.env
		}
	}
	c.collectAssignments(mods)

	// The module function comes first, so the entry index is always 0. Its
	// frame is shared by every module's top-level code.
	c.info.FuncIndex[ModuleName] = c.register(module, Signature{Name: ModuleName, Result: TypeVoid})
	c.modFn = &fnState{decl: module, result: TypeVoid, upIndex: map[*symbol]int{}}

	for _, m := range mods {
		init := module
		if o.units {
			init = c.newInit(m)
		}
		if err := c.checkModule(m); err != nil {
			return c.info, err
		}
		stmts := m.File.Stmts
		if keep != nil {
			stmts = nil
			for _, st := range m.File.Stmts {
				if keep(m, st) {
					stmts = append(stmts, st)
				}
			}
		}
		init.Body.Stmts = append(init.Body.Stmts, stmts...)
		if o.units {
			c.finishInit(init)
		}
	}
	if err := c.diValidate(); err != nil {
		return c.info, err
	}
	if o.units {
		c.info.LocalCount[module] = 0
	} else {
		c.info.LocalCount[module] = c.modFn.maxSlot
		c.info.LocalNames[module] = c.modFn.localNames
		c.info.Captures[module] = c.modFn.captures
	}
	c.devirtualize(o.open || o.globals != nil)
	c.info.Open = o.open
	c.info.Units = o.units
	c.info.Classes = append(c.allClasses, c.instClasses...)
	c.info.Literals = c.literalSigs(mods)
	c.info.Insts = c.instOf
	return c.info, nil
}

// newInit starts the init function of m (unit mode): its own frame, which
// the module's top-level code is checked in.
func (c *checker) newInit(m *Module) *FuncDecl {
	init := &FuncDecl{Pos: Pos{Line: 1, Col: 1, File: fileID(m.Name)}, Name: InitName, Body: &Block{}}
	c.register(init, Signature{Name: InitName, Result: TypeVoid})
	c.info.Inits[init] = m.Key
	c.modFn = &fnState{decl: init, result: TypeVoid, upIndex: map[*symbol]int{}}
	return init
}

// finishInit records the frame layout of an init function.
func (c *checker) finishInit(init *FuncDecl) {
	c.info.LocalCount[init] = c.modFn.maxSlot
	c.info.LocalNames[init] = c.modFn.localNames
	c.info.Captures[init] = c.modFn.captures
}

// clashes refuses a declaration that redeclares a name the preludes own.
func (c *checker) clashes(f *File) error {
	check := func(name string, at Pos) error {
		switch {
		case f.UsesErrors && preludeClasses[name]:
			return c.errAt(at, "cannot redeclare the built-in class %q", name)
		case f.UsesAsync && preludeAsync[name]:
			return c.errAt(at, "cannot redeclare the built-in %q", name)
		}
		return nil
	}
	for _, d := range f.Classes {
		if err := check(d.Name, d.NamePos); err != nil {
			return err
		}
	}
	for _, d := range f.Interfaces {
		if err := check(d.Name, d.NamePos); err != nil {
			return err
		}
	}
	for _, d := range f.Aliases {
		if err := check(d.Name, d.NamePos); err != nil {
			return err
		}
	}
	for _, d := range f.Enums {
		if err := check(d.Name, d.NamePos); err != nil {
			return err
		}
	}
	return nil
}

// checkModule runs every phase of the checker for one module, in its own
// name environment: declarations, then the module's top-level code, then the
// bodies of its functions and classes.
func (c *checker) checkModule(m *Module) error {
	f := m.File
	c.setEnv(m.env)
	c.classPhase = false
	if err := c.bindImports(m, c.mods); err != nil {
		return err
	}
	if !m.Std {
		c.unbindOwn(f)
	}
	if err := c.applyTraits(f); err != nil {
		return err
	}
	if !m.Std {
		if err := c.clashes(f); err != nil {
			return err
		}
	}
	for _, a := range f.Aliases {
		if _, isBuiltin := builtinTypes[a.Name]; isBuiltin {
			return c.errAt(a.NamePos, "cannot redeclare the built-in type %q", a.Name)
		}
		if prev, ok := c.aliases[a.Name]; ok && prev.Pos.File == a.Pos.File {
			return c.errAt(a.NamePos, "type %q is already declared at line %d", a.Name, prev.NamePos.Line)
		}
		c.aliases[a.Name] = a
	}
	if err := c.declareTypes(f); err != nil {
		return err
	}
	if err := c.declareEnums(f); err != nil {
		return err
	}
	for _, a := range f.Aliases {
		if len(a.TypeParams) > 0 {
			continue
		}
		c.tooEarly = false
		if _, err := c.resolveAlias(a); err != nil && !c.tooEarly {
			return err
		}
	}
	for _, d := range f.Interfaces {
		if len(d.TypeParams) > 0 {
			continue
		}
		if err := c.resolveInterface(d, c.ifaceDone); err != nil {
			return err
		}
	}

	// Pass 1: collect signatures so functions can call each other in any
	// order, including recursively.
	own := map[string]*FuncDecl{}
	for _, fn := range f.Funcs {
		if isGlobalName(fn.Name) && !m.Std {
			return c.errAt(fn.NamePos, "cannot redeclare the builtin function %q", fn.Name)
		}
		if prev, ok := own[fn.Name]; ok {
			return c.errAt(fn.NamePos, "function %q is already declared at line %d", fn.Name, prev.NamePos.Line)
		}
		own[fn.Name] = fn
		if err := c.checkParamNames(fn); err != nil {
			return err
		}
		if len(fn.TypeParams) > 0 {
			c.gfuncs[fn.Name] = &gfunc{decl: fn, file: f.Name}
			c.funcs[fn.Name] = fn
			continue
		}
		sig, err := c.signature(fn)
		if err != nil {
			return err
		}
		c.funcs[fn.Name] = fn
		if fn.Native != "" {
			c.natives[fn] = sig
			continue
		}
		c.info.FuncIndex[fn.Name] = c.register(fn, sig)
	}
	ordered, err := c.orderClasses(f)
	if err != nil {
		return err
	}
	c.classPhase = true
	for _, k := range ordered {
		if err := c.ensureBuilt(k); err != nil {
			return err
		}
	}
	if err := c.drainPending(); err != nil {
		return err
	}
	for _, a := range f.Aliases {
		// The aliases that named a class's keys before it was laid out.
		if len(a.TypeParams) == 0 {
			if _, err := c.resolveAlias(a); err != nil {
				return err
			}
		}
	}
	for _, k := range ordered {
		if err := c.checkImplements(k); err != nil {
			return err
		}
	}
	if err := c.checkTemplates(); err != nil {
		return err
	}

	// Pass 2: the module body first, so its declarations exist as globals
	// before any function body refers to them.
	c.fn, c.scope = c.modFn, c.globals
	c.globals.fn = c.modFn
	if err := c.checkStmts(f.Stmts); err != nil {
		return err
	}
	f.Stmts = append(hoistProviders(f.Stmts), f.Stmts...)
	// What the module code proved about a global does not hold inside a
	// function, which may run at any point of the module's execution.
	c.globals.narrowed = map[*symbol]Type{}
	for _, fn := range f.Funcs {
		if len(fn.TypeParams) > 0 || fn.Native != "" {
			continue
		}
		if err := c.checkFunc(fn); err != nil {
			return err
		}
	}
	for _, k := range ordered {
		if err := c.checkClassBodies(k); err != nil {
			return err
		}
	}
	if err := c.drain(); err != nil {
		return err
	}
	c.allClasses = append(c.allClasses, ordered...)
	return nil
}

// loadParsed links a file that was already parsed (the checker's entry point
// for tests), with its imports read from disk.
func loadParsed(f *File) ([]*Module, error) {
	abs, err := filepath.Abs(f.Name)
	if err != nil {
		return nil, err
	}
	l, err := newLoader(abs, osRead)
	if err != nil {
		return nil, err
	}
	m := &Module{Key: abs, Name: f.Name, Dir: filepath.Dir(abs), Pkg: filepath.Dir(abs), File: f, ctx: l.local}
	l.mods[abs] = m
	if err := l.visit(m); err != nil {
		return nil, err
	}
	return l.finish()
}

// qualified resolves `ns.name`, a reference through an `import * as ns`
// namespace, to the local name the import bound ("ns.name"). A variable
// called ns shadows the namespace.
func (c *checker) qualified(e Expr) (string, bool) {
	m, ok := e.(*Member)
	if !ok || m.Optional {
		return "", false
	}
	switch obj := m.Object.(type) {
	case *Ident:
		if _, isNS := c.env.namespaces[obj.Name]; !isNS {
			return "", false
		}
		if sym, isVar := c.scope.lookup(obj.Name); isVar && !sym.imported {
			return "", false
		}
		return obj.Name + "." + m.Name, true
	}
	return "", false
}

// nameOf is the name an expression writes when it can name a class, an enum
// or a function: a plain identifier, or `ns.name` through a namespace.
func (c *checker) nameOf(e Expr) (string, bool) {
	if id, ok := e.(*Ident); ok {
		return id.Name, true
	}
	return c.qualified(e)
}

// qualifiedValue checks `ns.name` read as a value: a variable or a function
// of the imported module.
func (c *checker) qualifiedValue(m *Member, name string) (Type, error) {
	if sym, ok := c.scope.lookup(name); ok {
		c.info.Refs[m] = c.refTo(sym)
		return c.flowType(sym), nil
	}
	if fn, ok := c.funcs[name]; ok {
		if fn.Native != "" {
			return TypeInvalid, c.errAt(m.NamePos, "%q is a builtin function and cannot be used as a value", name)
		}
		if _, generic := c.gfuncs[name]; generic {
			return TypeInvalid, c.errAt(m.NamePos, "generic function %q cannot be used as a value; call it, e.g. '%s<number>(...)'", name, name)
		}
		idx := c.info.FuncOf[fn]
		c.info.FuncValues[m] = idx
		sig := c.info.Sigs[idx]
		return sig.Func(), nil
	}
	if _, ok := c.classes[name]; ok {
		return TypeInvalid, c.errAt(m.NamePos, "class %q cannot be used as a value; create an instance with 'new'", name)
	}
	return TypeInvalid, c.errAt(m.NamePos, "module %q has no export %q (or it is not a value)", m.Object.(*Ident).Name, m.Name)
}

// nativeCall checks a call of a host function declared with `native`: its
// arguments are checked like any function's, and it compiles to CALL_NATIVE.
func (c *checker) nativeCall(call *Call, name string, fn *FuncDecl) (Type, error) {
	if err := c.fillOptional(call, name, fn); err != nil {
		return TypeInvalid, err
	}
	sig := c.natives[fn]
	if len(call.Args) != len(sig.Params) {
		return TypeInvalid, c.errAt(call.Pos, "function %q expects %d argument(s), found %d", name, len(sig.Params), len(call.Args))
	}
	for i, arg := range call.Args {
		if err := c.argument(arg, sig.Params[i], i, name); err != nil {
			return TypeInvalid, err
		}
	}
	c.lower(call, &Lowering{Operands: call.Args, Native: fn.Native, Async: sig.Result.IsPromise()})
	return sig.Result, nil
}

// fillOptional appends a null for each trailing optional parameter the call
// leaves out, so code generation always passes every argument. Only the
// standard library declares optional parameters on functions.
func (c *checker) fillOptional(call *Call, name string, fn *FuncDecl) error {
	if n := len(fn.Params); n > 0 && fn.Params[n-1].Rest {
		return c.packRest(call, fn.Params, fmt.Sprintf("function %q", name))
	}
	required := len(fn.Params)
	for required > 0 && fn.Params[required-1].Optional {
		required--
	}
	if n := len(call.Args); n < required || n > len(fn.Params) {
		if required == len(fn.Params) {
			return nil // the ordinary arity error follows
		}
		return c.errAt(call.Pos, "function %q expects %d to %d argument(s), found %d", name, required, len(fn.Params), n)
	}
	for i := len(call.Args); i < len(fn.Params); i++ {
		call.Args = append(call.Args, defaultOf(fn.Params[i], call.Pos))
	}
	return nil
}

// unbindOwn removes the implicit bindings of the names a module declares
// itself, so its own `class Map` or `function parse` wins over the library's.
func (c *checker) unbindOwn(f *File) {
	e := c.env
	for n := range declared(f) {
		delete(e.funcs, n)
		delete(e.gfuncs, n)
		delete(e.aliases, n)
		delete(e.named, n)
		delete(e.classes, n)
		delete(e.enums, n)
		delete(e.ifaces, n)
		delete(e.gclasses, n)
		delete(e.gifaces, n)
		delete(e.globals.names, n)
	}
}

// hoistProviders moves the provider registrations of the module's top-level
// injectable classes (stage 19) to the start of its code, as function
// declarations are hoisted: a class used before its declaration is still
// resolvable. Decorators keep running where the class is declared.
func hoistProviders(stmts []Stmt) []Stmt {
	var out []Stmt
	for _, s := range stmts {
		if cs, ok := s.(*ClassStmt); ok {
			for _, e := range cs.Register {
				out = append(out, &ExprStmt{Pos: e.Position(), Expr: e})
			}
			cs.Register = nil
		}
	}
	return out
}

// literalSigs lists every enum and every alias of literals as text with its
// values, so `tsv dev` can tell that values the running program may hold in
// its heap are no longer the type's members (sorted, without duplicates).
func (c *checker) literalSigs(mods []*Module) []string {
	set := map[string]bool{}
	for _, m := range mods {
		restore := c.use(m.env)
		for name, e := range m.env.enums {
			var vals []string
			for _, n := range e.names {
				if l := e.members[n]; l.IsLiteral() {
					v := l.lit()
					vals = append(vals, fmt.Sprintf("%s=%q/%v", n, v.str, v.num))
				} else {
					vals = append(vals, n)
				}
			}
			set["enum "+name+": "+strings.Join(vals, ",")] = true
		}
		for name, a := range m.env.aliases {
			if len(a.TypeParams) > 0 {
				continue
			}
			if t, err := c.resolveAlias(a); err == nil && allLiterals(t) {
				set["type "+name+": "+t.String()] = true
			}
		}
		restore()
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func allLiterals(t Type) bool {
	if t.IsLiteral() {
		return true
	}
	if !t.IsUnion() {
		return false
	}
	for _, m := range t.Members() {
		if !m.IsLiteral() {
			return false
		}
	}
	return true
}

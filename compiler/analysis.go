package compiler

import (
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// Analysis is what the language server (stage 26b, spec/lsp.md) knows about
// one document: the program it is the entry of, loaded and checked with the
// real loader and checker, and read-only queries over the result. Nothing here
// is reachable from `tsv build` or `tsv run`; the checker has no hook for it,
// the queries read the AST and the Info it already builds.
//
// The checker stops at its first error, so a document with a type error has
// one diagnostic and types only for what was checked before it.
type Analysis struct {
	// Path is the absolute path of the entry document.
	Path string
	// Err is the first error of the program, in any of its files; nil when clean.
	Err *Error
	// File is the parsed entry, nil after a syntax error; Info the checker's
	// output, partial after a type error, nil when loading failed.
	File *File
	Info *Info

	mods  []*Module
	entry *Module
	toks  []Token
	idx   *docIndex
	src   string
	opts  BuildOptions
	read  ReadFunc
}

func asError(err error, file string) *Error {
	if e, ok := err.(*Error); ok {
		return e
	}
	return newError(file, 1, 1, "%s", err)
}

// Analyze loads and checks the program whose entry is the document at path
// with the given text; every other file is read through read. It never
// panics: an internal failure becomes the analysis's error.
func Analyze(path, source string, read ReadFunc, opts BuildOptions) (a *Analysis) {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	base := filepath.Base(abs)
	a = &Analysis{Path: abs, src: source, opts: opts, read: read}
	defer func() {
		if r := recover(); r != nil && a.Err == nil {
			a.Err = newError(base, 1, 1, "internal error: %v", r)
		}
	}()
	a.toks, _ = Tokenize(source, base)
	opts.Offline = true
	mods, err := loadFrom(abs, source, read, opts)
	if err != nil {
		a.Err = asError(err, base)
		a.File, _ = Parse(source, base)
		return a
	}
	a.mods, a.entry, a.File = mods, mods[len(mods)-1], mods[len(mods)-1].File
	a.Info, err = checkAll(mods, checkOpts{})
	if err != nil {
		a.Err = asError(err, base)
	}
	return a
}

// Deps lists the absolute paths of the source files the program is made of.
func (a *Analysis) Deps() []string {
	var out []string
	for _, m := range a.mods {
		if filepath.IsAbs(m.Key) {
			out = append(out, m.Key)
		}
	}
	return out
}

// pathOf maps the display name of a file in a diagnostic to its path, or "".
func (a *Analysis) pathOf(name string) string {
	for _, m := range a.mods {
		if m.Name == name && filepath.IsAbs(m.Key) {
			return m.Key
		}
	}
	if name == filepath.Base(a.Path) {
		return a.Path
	}
	return ""
}

// Diagnostic is an error with the range of the token it points at, in 1-based
// lines and columns counted in characters.
type Diagnostic struct {
	Line, Col, EndCol int
	Message           string
}

// Diagnostic is the error of the document, if any. An error in another file
// the program imports is shown at the import that leads to it.
func (a *Analysis) Diagnostic() (Diagnostic, bool) {
	e := a.Err
	if e == nil {
		return Diagnostic{}, false
	}
	line, col, msg := e.Line, e.Col, e.Detail
	if e.File != filepath.Base(a.Path) && e.File != "" {
		line, col = 1, 1
		msg = fmt.Sprintf("%s:%d:%d: %s", e.File, e.Line, e.Col, e.Detail)
		if a.File != nil {
			for _, d := range a.File.Imports {
				if d.Ref != nil && (path.Clean(d.Ref.Path) == e.File || line == 1 && col == 1) {
					line, col = d.Ref.Pos.Line, d.Ref.Pos.Col
					if path.Clean(d.Ref.Path) == e.File {
						break
					}
				}
			}
		}
	}
	return Diagnostic{Line: line, Col: col, EndCol: a.tokenEnd(line, col), Message: msg}, true
}

// tokenEnd is the column after the token that starts at line:col, or col+1.
func (a *Analysis) tokenEnd(line, col int) int {
	for _, t := range a.toks {
		if t.Line == line && t.Col == col && t.Kind != TokEOF {
			if n := utf8.RuneCountInString(t.Text); n > 0 && !strings.Contains(t.Text, "\n") {
				return col + n
			}
		}
	}
	return col + 1
}

// --- the position index ---

// declInfo is a declaration found by name.
type declInfo struct {
	Name, Kind string
	Pos        Pos // of the name
	Node       any // *FuncDecl, *ClassDecl, *InterfaceDecl, *AliasDecl, *EnumDecl, *VarDecl, *Param...
	Mod        *Module
	sym        *symbol
	// blk is the block a local or parameter is visible in; nil for a name of
	// the module's top level.
	blk *Block
}

type docIndex struct {
	exprs map[[2]int][]Expr    // by line, col of Pos
	types []*TypeNode          // every written type name of the entry
	decls []declInfo           // declaration names of the entry (variables, parameters, members...)
	byPos map[[2]int]*declInfo // decl names by position
	news  []*NewExpr
	mems  []*Member
}

func key(p Pos) [2]int { return [2]int{p.Line, p.Col} }

func (a *Analysis) index() *docIndex {
	if a.idx != nil {
		return a.idx
	}
	ix := &docIndex{exprs: map[[2]int][]Expr{}, byPos: map[[2]int]*declInfo{}}
	a.idx = ix
	if a.File == nil {
		return ix
	}
	w := &walker{a: a, ix: ix}
	f := a.File
	for _, fn := range f.Funcs {
		w.fn(fn, "function")
	}
	for _, c := range f.Classes {
		w.class(c)
	}
	for _, d := range f.Interfaces {
		w.add(declInfo{Name: d.Name, Kind: "interface", Pos: d.NamePos, Node: d, Mod: a.entry})
		for _, p := range d.Props {
			w.typ(p.Type)
		}
		for _, e := range d.Extends {
			w.typ(e)
		}
	}
	for _, d := range f.Aliases {
		w.add(declInfo{Name: d.Name, Kind: "type", Pos: d.NamePos, Node: d, Mod: a.entry})
		w.typ(d.Type)
	}
	for _, d := range f.Enums {
		w.add(declInfo{Name: d.Name, Kind: "enum", Pos: d.NamePos, Node: d, Mod: a.entry})
		for _, m := range d.Members {
			if m.Value != nil {
				w.node(m.Value)
			}
		}
	}
	for _, e := range f.Extensions {
		w.typ(e.Target)
		for _, fn := range e.Funcs {
			w.fn(fn, "function")
		}
	}
	for _, im := range f.Impls {
		w.typ(im.Trait)
		for _, m := range im.Members {
			w.member(m)
		}
	}
	for _, s := range f.Stmts {
		w.node(s)
	}
	return ix
}

type walker struct {
	a      *Analysis
	ix     *docIndex
	blocks []*Block
}

func (w *walker) add(d declInfo) {
	if d.Pos.Line == 0 || isHidden(d.Name) {
		return
	}
	if len(w.blocks) > 0 {
		d.blk = w.blocks[len(w.blocks)-1]
	}
	w.ix.decls = append(w.ix.decls, d)
}

func (w *walker) typ(t *TypeNode) {
	if t == nil || t.Known != 0 {
		return
	}
	if t.Name != "" && t.Pos.Line > 0 {
		w.ix.types = append(w.ix.types, t)
	}
	for _, c := range [](*TypeNode){t.Elem, t.Result, t.Keyof, t.IndexObj, t.IndexKey} {
		w.typ(c)
	}
	for _, l := range [][]*TypeNode{t.Members, t.Params, t.Tuple, t.Args} {
		for _, c := range l {
			w.typ(c)
		}
	}
	for _, p := range t.Props {
		w.typ(p.Type)
	}
}

func (w *walker) fn(fn *FuncDecl, kind string) {
	if fn == nil {
		return
	}
	if fn.Name != "" && fn.Name != anonymous && fn.NamePos.Line > 0 && !fn.Arrow {
		w.add(declInfo{Name: fn.Name, Kind: kind, Pos: fn.NamePos, Node: fn, Mod: w.a.entry})
	}
	if fn.Body != nil {
		w.blocks = append(w.blocks, fn.Body)
		defer func() { w.blocks = w.blocks[:len(w.blocks)-1] }()
	}
	for i := range fn.Params {
		p := &fn.Params[i]
		if p.Name == "this" || p.Pos.Line == 0 {
			continue
		}
		var sym *symbol
		if r, ok := w.a.Info.refs()[p]; ok {
			sym = r.sym
		}
		w.add(declInfo{Name: p.Name, Kind: "parameter", Pos: p.Pos, Node: p, Mod: w.a.entry, sym: sym})
		w.typ(p.Type)
		if p.Default != nil {
			w.node(p.Default)
		}
	}
	w.typ(fn.Result)
	if fn.Body != nil {
		w.node(fn.Body)
	}
	if fn.ExprBody != nil {
		w.node(fn.ExprBody)
	}
}

func (w *walker) class(c *ClassDecl) {
	w.add(declInfo{Name: c.Name, Kind: "class", Pos: c.NamePos, Node: c, Mod: w.a.entry})
	w.typ(c.Extends)
	for _, i := range c.Implements {
		w.typ(i)
	}
	if c.Ctor != nil {
		w.fn(c.Ctor, "constructor")
	}
	for _, m := range c.Members {
		w.member(m)
	}
}

func (w *walker) member(m *ClassMember) {
	if m.Fn != nil {
		kind := "method"
		if m.Accessor != "" {
			kind = "property"
		}
		w.add(declInfo{Name: m.shown(), Kind: kind, Pos: m.NamePos, Node: m, Mod: w.a.entry})
		w.fn(m.Fn, kind)
		return
	}
	w.add(declInfo{Name: m.Name, Kind: "property", Pos: m.NamePos, Node: m, Mod: w.a.entry})
	w.typ(m.Type)
	if m.Value != nil {
		w.node(m.Value)
	}
}

// node indexes n and everything under it.
func (w *walker) node(n Node) {
	if n == nil {
		return
	}
	switch x := n.(type) {
	case Expr:
		if x.Position().Line > 0 {
			k := key(x.Position())
			w.ix.exprs[k] = append(w.ix.exprs[k], x)
		}
	}
	switch x := n.(type) {
	case *VarDecl:
		var sym *symbol
		if r, ok := w.a.Info.refs()[x]; ok {
			sym = r.sym
		}
		w.add(declInfo{Name: x.Name, Kind: map[bool]string{true: "const", false: "let"}[x.IsConst], Pos: x.NamePos, Node: x, Mod: w.a.entry, sym: sym})
		w.typ(x.Declared)
	case *FuncLit:
		w.fn(x.Fn, "function")
		return
	case *FuncStmt:
		w.fn(x.Fn, "function")
		return
	case *ForOf:
		var sym *symbol
		if r, ok := w.a.Info.refs()[x]; ok {
			sym = r.sym
		}
		w.add(declInfo{Name: x.Name, Kind: "const", Pos: x.NamePos, Node: x, Mod: w.a.entry, sym: sym})
	case *Try:
		if x.Name != "" {
			var sym *symbol
			if r, ok := w.a.Info.refs()[x]; ok {
				sym = r.sym
			}
			w.add(declInfo{Name: x.Name, Kind: "const", Pos: x.NamePos, Node: x, Mod: w.a.entry, sym: sym})
		}
		w.typ(x.Declared)
	case *CatchClause:
		if x.Name != "" {
			var sym *symbol
			if r, ok := w.a.Info.refs()[x]; ok {
				sym = r.sym
			}
			w.add(declInfo{Name: x.Name, Kind: "const", Pos: x.NamePos, Node: x, Mod: w.a.entry, sym: sym})
		}
		w.typ(x.Declared)
	case *Call:
		for _, t := range x.TypeArgs {
			w.typ(t)
		}
	case *NewExpr:
		w.ix.news = append(w.ix.news, x)
		for _, t := range x.TypeArgs {
			w.typ(t)
		}
	case *AsExpr:
		w.typ(x.Type)
	case *Member:
		w.ix.mems = append(w.ix.mems, x)
	case *ClassStmt:
		// the class is indexed from File.Classes
		return
	case *Block:
		w.blocks = append(w.blocks, x)
		for _, c := range children(n) {
			w.node(c)
		}
		w.blocks = w.blocks[:len(w.blocks)-1]
		return
	}
	for _, c := range children(n) {
		w.node(c)
	}
}

// refs is the checker's Refs map, empty when there was no check.
func (i *Info) refs() map[Node]Ref {
	if i == nil {
		return nil
	}
	return i.Refs
}

func (i *Info) typeOf(e Expr) (Type, bool) {
	if i == nil {
		return TypeInvalid, false
	}
	t, ok := i.Types[e]
	return t, ok && t != TypeInvalid
}

// --- what is under the cursor ---

// wordAt is the identifier-like token at line:col (1-based), if any.
func (a *Analysis) tokenAt(line, col int) (Token, bool) {
	for _, t := range a.toks {
		if t.Line != line || t.Kind == TokEOF {
			continue
		}
		n := utf8.RuneCountInString(t.Text)
		if col >= t.Col && col <= t.Col+n && (col < t.Col+n || n > 0) && !strings.Contains(t.Text, "\n") {
			if col == t.Col+n { // the cursor right after a token belongs to it only if no token starts here
				if _, next := a.startsAt(line, col); next {
					continue
				}
			}
			return t, true
		}
	}
	return Token{}, false
}

func (a *Analysis) startsAt(line, col int) (Token, bool) {
	for _, t := range a.toks {
		if t.Line == line && t.Col == col && t.Kind != TokEOF {
			return t, true
		}
	}
	return Token{}, false
}

// Hover is the text to show for the position, as markdown, and the token's range.
type Hover struct {
	Text string
	// Doc is the markdown of the declaration's `/** */` comment, if any.
	Doc               string
	Line, Col, EndCol int
}

// Hover describes the identifier or expression at line:col.
func (a *Analysis) Hover(line, col int) (h Hover, ok bool) {
	if a.File == nil {
		return h, false
	}
	t, ok := a.tokenAt(line, col)
	if !ok {
		return h, false
	}
	h = Hover{Line: t.Line, Col: t.Col, EndCol: t.Col + utf8.RuneCountInString(t.Text)}
	if d, found := a.declAt(t); found {
		h.Text = a.signature(d, false)
		h.Doc, _ = a.docText(d)
		if m, ok := d.Node.(*Module); ok && (d.Kind == "module" || d.Kind == "namespace") {
			h.Doc = a.moduleDoc(m)
		}
		return h, h.Text != ""
	}
	if text := a.exprText(t); text != "" {
		h.Text = text
		return h, true
	}
	return h, false
}

// declAt resolves the token to the declaration it names (a declaration name, a
// use of a name, a written type, a member, an import).
func (a *Analysis) declAt(t Token) (declInfo, bool) {
	ix := a.index()
	k := [2]int{t.Line, t.Col}
	for i := range ix.decls {
		if key(ix.decls[i].Pos) == k {
			return ix.decls[i], true
		}
	}
	if t.Kind != TokIdent && t.Kind != KwThis {
		// an import path: the module it names
		if t.Kind == TokString {
			for _, d := range a.File.Imports {
				if d.Ref != nil && key(d.Ref.Pos) == k {
					if m := a.importTarget(d); m != nil {
						return declInfo{Name: d.Ref.Path, Kind: "module", Pos: Pos{Line: 1, Col: 1, File: fileID(m.Name)}, Node: m, Mod: m}, true
					}
				}
			}
		}
		return declInfo{}, false
	}
	for _, tn := range ix.types {
		if key(tn.Pos) == k {
			if d, ok := a.resolveName(a.entry, baseName(tn.Name), 0); ok {
				return d, true
			}
		}
	}
	for _, n := range ix.news {
		if key(n.ClassPos) == k {
			if d, ok := a.resolveName(a.entry, n.Class, 0); ok {
				return d, true
			}
		}
	}
	for _, d := range a.File.Imports {
		// the default import name: the token after `import` (and `type`)
		if d.Default != "" && t.Text == d.Default && key(d.Pos) != k && a.afterImport(d, t) {
			return a.resolveName(a.entry, d.Default, 0)
		}
		for _, s := range d.Names {
			if key(s.Pos) == k {
				if m := a.importTarget(d); m != nil {
					if e := m.exports[s.Name]; e != nil {
						return a.resolveName(e.mod, e.name, 0)
					}
				}
			}
		}
	}
	for _, m := range ix.mems {
		if key(m.NamePos) == k {
			return a.memberDecl(m)
		}
	}
	for _, e := range ix.exprs[k] {
		switch x := e.(type) {
		case *Ident:
			if d, ok := a.identDecl(x); ok {
				return d, true
			}
		case *ClassRef:
			return a.resolveName(a.entry, x.Name, 0)
		}
	}
	return declInfo{}, false
}

// afterImport reports whether t is the name an import declaration binds by
// default: the token right after `import`, or after `import type`.
func (a *Analysis) afterImport(d *ImportDecl, t Token) bool {
	for i, x := range a.toks {
		if x.Line == d.Pos.Line && x.Col == d.Pos.Col && i+1 < len(a.toks) {
			j := i + 1
			if a.toks[j].Text == "type" && j+1 < len(a.toks) && a.toks[j+1].Kind == TokIdent && a.toks[j+1].Text == d.Default {
				j++
			}
			return a.toks[j].Line == t.Line && a.toks[j].Col == t.Col
		}
	}
	return false
}

// baseName strips a namespace qualifier: `ns.Type` names Type.
func baseName(n string) string {
	if i := strings.LastIndexByte(n, '.'); i >= 0 {
		return n[i+1:]
	}
	return n
}

func (a *Analysis) importTarget(d *ImportDecl) *Module {
	if a.entry == nil { // the program did not load
		return nil
	}
	for _, m := range a.entry.imports {
		if m.decl == d {
			return m.target
		}
	}
	return nil
}

func (a *Analysis) identDecl(x *Ident) (declInfo, bool) {
	if r, ok := a.Info.refs()[x]; ok && r.sym != nil {
		s := r.sym
		if !s.imported {
			for _, d := range a.index().decls {
				if d.sym == s {
					return d, true
				}
			}
			if s.mod != nil && s.mod != a.entry {
				return a.resolveName(s.mod, s.Name, 0)
			}
		}
		return a.resolveName(a.entry, s.Name, 0)
	}
	if a.Info != nil {
		if i, ok := a.Info.FuncValues[x]; ok && i < len(a.Info.Funcs) {
			fn := a.Info.Funcs[i]
			return declInfo{Name: fn.Name, Kind: "function", Pos: fn.NamePos, Node: fn, Mod: a.moduleOf(fn.Pos)}, true
		}
	}
	return a.resolveName(a.entry, x.Name, 0)
}

func (a *Analysis) moduleOf(p Pos) *Module {
	name := fileName(p.File)
	for _, m := range a.mods {
		if m.Name == name {
			return m
		}
	}
	return a.entry
}

// resolveName finds the declaration of a top-level name of module m: its own,
// or what it imports or sees implicitly.
func (a *Analysis) resolveName(m *Module, name string, depth int) (declInfo, bool) {
	if m == nil || depth > 8 {
		return declInfo{}, false
	}
	if d, ok := declByName(m, name); ok {
		return d, true
	}
	for _, ri := range m.imports {
		d := ri.decl
		for _, s := range d.Names {
			if s.Alias == name {
				if e := ri.target.exports[s.Name]; e != nil {
					return a.resolveName(e.mod, e.name, depth+1)
				}
			}
		}
		if d.Default == name && ri.target.nsDefault() && ri.target.exports["default"] == nil {
			return declInfo{Name: name, Kind: "namespace", Pos: Pos{Line: 1, Col: 1, File: fileID(ri.target.Name)}, Node: ri.target, Mod: ri.target}, true
		}
		if d.Default == name {
			if e := ri.target.exports["default"]; e != nil {
				return a.resolveName(e.mod, e.name, depth+1)
			}
		}
		if d.Namespace == name {
			return declInfo{Name: name, Kind: "namespace", Pos: Pos{Line: 1, Col: 1, File: fileID(ri.target.Name)}, Node: ri.target, Mod: ri.target}, true
		}
	}
	for _, im := range m.implicit {
		if d, ok := a.resolveName(im, name, depth+1); ok {
			return d, true
		}
	}
	return declInfo{}, false
}

// declByName finds a top-level declaration of m's own file.
func declByName(m *Module, name string) (declInfo, bool) {
	f := m.File
	if f == nil {
		return declInfo{}, false
	}
	for _, d := range f.Funcs {
		if d.Name == name {
			return declInfo{Name: name, Kind: "function", Pos: d.NamePos, Node: d, Mod: m}, true
		}
	}
	for _, d := range f.Classes {
		if d.Name == name {
			return declInfo{Name: name, Kind: "class", Pos: d.NamePos, Node: d, Mod: m}, true
		}
	}
	for _, d := range f.Interfaces {
		if d.Name == name {
			return declInfo{Name: name, Kind: "interface", Pos: d.NamePos, Node: d, Mod: m}, true
		}
	}
	for _, d := range f.Aliases {
		if d.Name == name {
			return declInfo{Name: name, Kind: "type", Pos: d.NamePos, Node: d, Mod: m}, true
		}
	}
	for _, d := range f.Enums {
		if d.Name == name {
			return declInfo{Name: name, Kind: "enum", Pos: d.NamePos, Node: d, Mod: m}, true
		}
	}
	for _, s := range f.Stmts {
		if v, ok := s.(*VarDecl); ok && v.Name == name {
			return declInfo{Name: name, Kind: map[bool]string{true: "const", false: "let"}[v.IsConst], Pos: v.NamePos, Node: v, Mod: m}, true
		}
	}
	return declInfo{}, false
}

// memberDecl finds what `obj.name` refers to.
func (a *Analysis) memberDecl(m *Member) (declInfo, bool) {
	if r, ok := a.Info.refs()[m]; ok && r.sym != nil { // ns.name
		return a.resolveName(a.entry, m.Object.(*Ident).Name+"."+m.Name, 0)
	}
	t, ok := a.Info.typeOf(m.Object)
	if !ok {
		return declInfo{}, false
	}
	return a.typeMember(t, m.Name)
}

func (a *Analysis) typeMember(t Type, name string) (declInfo, bool) {
	t = t.NonNull()
	if !t.IsClass() && !t.IsObject() {
		return declInfo{}, false
	}
	o := t.obj()
	if k := o.class; k != nil {
		if f := k.field(name); f != nil && f.pos.Line > 0 {
			return declInfo{Name: name, Kind: "property", Pos: f.pos, Node: &ClassMember{Name: name, Type: &TypeNode{Known: f.typ}}, Mod: a.moduleOf(f.pos), sym: nil}, true
		}
		if g, st := k.accessors(name); g != nil || st != nil {
			mi := g
			if mi == nil {
				mi = st
			}
			if mi.fn != nil {
				return declInfo{Name: name, Kind: "property", Pos: mi.fn.NamePos, Node: &ClassMember{Name: name, Type: &TypeNode{Known: accessorType(mi)}}, Mod: a.moduleOf(mi.fn.Pos)}, true
			}
		}
		if mi := k.method(name); mi != nil && mi.fn != nil {
			return declInfo{Name: name, Kind: "method", Pos: mi.fn.NamePos, Node: mi.fn, Mod: a.moduleOf(mi.fn.Pos)}, true
		}
		// a generic method is instantiated on use, so it is not in the vtable
		for c := k; c != nil; c = c.base {
			if gm := c.gmethods[name]; gm != nil && gm.Fn != nil {
				return declInfo{Name: name, Kind: "method", Pos: gm.NamePos, Node: gm, Mod: a.moduleOf(gm.NamePos)}, true
			}
		}
	}
	if o.name != "" {
		if d, ok := a.resolveName(a.entry, o.name, 0); ok {
			if i, ok := d.Node.(*InterfaceDecl); ok {
				for _, p := range i.Props {
					if p.Name == name {
						return declInfo{Name: name, Kind: map[bool]string{true: "method", false: "property"}[p.Method], Pos: p.Pos, Node: p, Mod: d.Mod}, true
					}
				}
			}
		}
	}
	return declInfo{}, false
}

// exprText describes the expression whose Pos is the token: a type.
func (a *Analysis) exprText(t Token) string {
	if a.Info == nil {
		return ""
	}
	ix := a.index()
	k := [2]int{t.Line, t.Col}
	for _, e := range ix.exprs[k] {
		if ty, ok := a.Info.typeOf(e); ok {
			return ty.String()
		}
	}
	for _, m := range ix.mems {
		if key(m.NamePos) == k {
			if ty, ok := a.Info.typeOf(m); ok {
				return ty.String()
			}
		}
	}
	return ""
}

// signature is the declaration as source text. use says the cursor is on a
// use: the type at the use site wins over the declared one.
func (a *Analysis) signature(d declInfo, use bool) string {
	typeOfSym := func(s *symbol) string {
		if s != nil && s.Type != TypeInvalid {
			return s.Type.String()
		}
		return ""
	}
	switch n := d.Node.(type) {
	case *FuncDecl:
		return a.funcSig("function ", n)
	case *ClassMember:
		if n.Accessor != "" {
			return "(property) " + n.Prop + ": " + a.accessorText(n)
		}
		if n.Fn != nil {
			return a.funcSig("(method) ", n.Fn)
		}
		ty := ""
		if n.Type != nil {
			ty = n.Type.String()
			if n.Type.Known != 0 {
				ty = n.Type.Known.String()
			}
		}
		return "(property) " + n.Name + ": " + ty
	case *PropSig:
		if n.Method {
			return "(method) " + n.Name + n.Type.String()
		}
		return "(property) " + n.Name + ": " + n.Type.String()
	case *Param:
		ty := ""
		if n.Type != nil {
			ty = n.Type.String()
		} else if d.sym != nil {
			ty = typeOfSym(d.sym)
		}
		return typed("(parameter) "+n.Name, ty)
	case *VarDecl:
		ty := typeOfSym(d.sym)
		if ty == "" && a.Info != nil {
			if r, ok := a.Info.Refs[n]; ok && r.sym != nil {
				ty = typeOfSym(r.sym)
			}
		}
		if ty == "" && n.Declared != nil {
			ty = n.Declared.String()
		}
		return typed(d.Kind+" "+n.Name, ty)
	case *ForOf:
		return typed("const "+n.Name, typeOfSym(d.sym))
	case *Try:
		return typed("const "+n.Name, typeOfSym(d.sym))
	case *CatchClause:
		return typed("const "+n.Name, typeOfSym(d.sym))
	case *ClassDecl:
		return a.classSig(n)
	case *InterfaceDecl:
		var b strings.Builder
		kw := "interface"
		if n.Trait {
			kw = "trait"
		}
		b.WriteString(kw + " " + n.Name + typeParams(n.TypeParams))
		if len(n.Extends) > 0 {
			b.WriteString(" extends " + joinTypes(n.Extends))
		}
		b.WriteString(" {\n")
		for _, p := range n.Props {
			b.WriteString("  " + propText(p) + "\n")
		}
		b.WriteString("}")
		return b.String()
	case *AliasDecl:
		return "type " + n.Name + typeParams(n.TypeParams) + " = " + n.Type.String()
	case *EnumDecl:
		var names []string
		for _, m := range n.Members {
			names = append(names, m.Name)
		}
		return "enum " + n.Name + " { " + strings.Join(names, ", ") + " }"
	case *Module:
		return "module " + d.Name
	}
	return ""
}

// typed is `head: ty`, or just head when the type is unknown (the checker
// stops at its first error, so what follows it is untyped).
func typed(head, ty string) string {
	if ty == "" {
		return head
	}
	return head + ": " + ty
}

func typeParams(ps []TypeParam) string {
	if len(ps) == 0 {
		return ""
	}
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name
		if p.Extends != nil {
			names[i] += " extends " + p.Extends.String()
		}
	}
	return "<" + strings.Join(names, ", ") + ">"
}

func joinTypes(ts []*TypeNode) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = t.String()
	}
	return strings.Join(parts, ", ")
}

func propText(p *PropSig) string {
	ro := ""
	if p.Readonly {
		ro = "readonly "
	}
	if p.Method {
		s := p.Type.String() // ((a: A) => R)
		return ro + p.Name + strings.TrimSuffix(strings.TrimPrefix(s, "("), ")")
	}
	opt := ""
	if p.Optional {
		opt = "?"
	}
	return ro + p.Name + opt + ": " + p.Type.String()
}

// funcSig prints `prefix name<T>(a: A, b?: B): R`, with the checked types when known.
func (a *Analysis) funcSig(prefix string, fn *FuncDecl) string {
	ps, res := a.funcParts(fn)
	out := prefix
	if fn.Async {
		out += "async "
	}
	out += fn.Name + typeParams(fn.TypeParams) + "(" + strings.Join(ps, ", ") + ")"
	if res != "" {
		out += ": " + res
	}
	return out
}

// funcParts is the written parameters of fn (no receiver) and its result, with
// the checked types when known.
func (a *Analysis) funcParts(fn *FuncDecl) (ps []string, res string) {
	var sig *Signature
	if a.Info != nil {
		if i, ok := a.Info.FuncOf[fn]; ok && i < len(a.Info.Sigs) {
			sig = &a.Info.Sigs[i]
		}
	}
	// A method of a generic instance (`Box<string>.get`) is written with the
	// type parameters; the checker's signature has them substituted.
	instance := strings.Contains(fn.Name, "<")
	for i, p := range fn.Params {
		if p.Name == "this" {
			continue
		}
		ty := ""
		switch {
		case sig != nil && i < len(sig.Params) && instance:
			ty = sig.Params[i].String()
		case p.Type != nil:
			ty = p.Type.String()
		case sig != nil && i < len(sig.Params):
			ty = sig.Params[i].String()
		}
		opt := ""
		if p.Optional {
			opt = "?"
		}
		s := p.Name + opt
		if p.Text != "" {
			s = p.Text
		}
		if p.Rest {
			s = "..." + s
		}
		if ty != "" {
			s += ": " + ty
		}
		ps = append(ps, s)
	}
	switch {
	case instance && sig != nil && sig.Result != TypeInvalid:
		res = sig.Result.String()
	case fn.Result != nil:
		res = fn.Result.String()
	case sig != nil && sig.Result != TypeInvalid:
		res = sig.Result.String()
	}
	if fn.Async && res != "" && !strings.HasPrefix(res, "Promise<") && sig != nil && sig.Result.IsPromise() {
		res = sig.Result.String()
	}
	return ps, res
}

func (a *Analysis) classSig(c *ClassDecl) string {
	var b strings.Builder
	if c.Abstract {
		b.WriteString("abstract ")
	}
	b.WriteString("class " + c.Name + typeParams(c.TypeParams))
	if c.Extends != nil {
		b.WriteString(" extends " + c.Extends.String())
	}
	if len(c.Implements) > 0 {
		b.WriteString(" implements " + joinTypes(c.Implements))
	}
	b.WriteString(" {\n")
	for _, m := range c.Members {
		if m.Access == "private" {
			continue
		}
		if m.Accessor != "" {
			b.WriteString("  " + m.Accessor + " " + m.Prop + ": " + a.accessorText(m) + "\n")
			continue
		}
		if m.Fn != nil {
			b.WriteString("  " + strings.TrimPrefix(a.funcSig("", m.Fn), "") + "\n")
			continue
		}
		ty := ""
		if m.Type != nil {
			ty = ": " + m.Type.String()
		}
		b.WriteString("  " + m.Name + ty + "\n")
	}
	b.WriteString("}")
	return b.String()
}

// Location is a place in a source file.
type Location struct {
	Path      string
	Line, Col int
	Len       int
}

// Definition is where the name at line:col is declared. A declaration in the
// standard library has no file, so it gives no location.
func (a *Analysis) Definition(line, col int) (Location, bool) {
	if a.File == nil {
		return Location{}, false
	}
	t, ok := a.tokenAt(line, col)
	if !ok {
		return Location{}, false
	}
	d, ok := a.declAt(t)
	if !ok {
		return Location{}, false
	}
	p := a.pathOf(fileName(d.Pos.File))
	if p == "" && d.Pos.File == 0 {
		p = a.Path
	}
	if p == "" {
		return Location{}, false
	}
	return Location{Path: p, Line: d.Pos.Line, Col: d.Pos.Col, Len: utf8.RuneCountInString(d.Name)}, true
}

// --- symbols ---

// Symbol is an entry of the outline of a document.
type Symbol struct {
	Name, Kind, Detail string
	Line, Col, Len     int
	Children           []Symbol
}

// Symbols is the outline of the document: its declarations, with the members
// of classes. It needs only a syntax tree.
func (a *Analysis) Symbols() []Symbol {
	f := a.File
	if f == nil {
		return nil
	}
	var out []Symbol
	sym := func(name, kind, detail string, p Pos) Symbol {
		return Symbol{Name: name, Kind: kind, Detail: detail, Line: p.Line, Col: p.Col, Len: utf8.RuneCountInString(name)}
	}
	for _, fn := range f.Funcs {
		out = append(out, sym(fn.Name, "function", a.funcSig("", fn), fn.NamePos))
	}
	for _, c := range f.Classes {
		s := sym(c.Name, "class", "", c.NamePos)
		if c.Ctor != nil {
			s.Children = append(s.Children, sym("constructor", "constructor", "", c.Ctor.NamePos))
		}
		for _, m := range c.Members {
			kind := "property"
			if m.Fn != nil && m.Accessor == "" {
				kind = "method"
			}
			s.Children = append(s.Children, sym(m.shown(), kind, "", m.NamePos))
		}
		out = append(out, s)
	}
	for _, d := range f.Interfaces {
		s := sym(d.Name, "interface", "", d.NamePos)
		for _, p := range d.Props {
			kind := "property"
			if p.Method {
				kind = "method"
			}
			s.Children = append(s.Children, sym(p.Name, kind, "", p.Pos))
		}
		out = append(out, s)
	}
	for _, d := range f.Enums {
		s := sym(d.Name, "enum", "", d.NamePos)
		for _, m := range d.Members {
			s.Children = append(s.Children, sym(m.Name, "enumMember", "", m.Pos))
		}
		out = append(out, s)
	}
	for _, d := range f.Aliases {
		out = append(out, sym(d.Name, "type", "", d.NamePos))
	}
	for _, s := range f.Stmts {
		if v, ok := s.(*VarDecl); ok && !isHidden(v.Name) {
			kind := "variable"
			if v.IsConst {
				kind = "constant"
			}
			out = append(out, sym(v.Name, kind, "", v.NamePos))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Col < out[j].Col
	})
	return out
}

// --- completion ---

// Completion is one suggestion.
type Completion struct {
	Label, Kind, Detail string
	// Doc is the markdown of the declaration's `/** */` comment.
	Doc        string
	Deprecated bool
}

// described is a completion for the declaration d.
func (a *Analysis) described(label, kind string, d declInfo, detail string) Completion {
	doc, dep := a.docText(d)
	return Completion{Label: label, Kind: kind, Detail: detail, Doc: doc, Deprecated: dep}
}

// resolved is a completion for a name of module m, with what its declaration says.
func (a *Analysis) resolved(label, kind string, m *Module, name string) Completion {
	if d, ok := a.resolveName(m, name, 0); ok {
		return a.described(label, kind, d, a.shortSig(d))
	}
	return Completion{Label: label, Kind: kind}
}

// keywordList is every keyword the lexer knows, for completion.
func keywordList() []string {
	out := make([]string, 0, len(Keywords))
	for k := range Keywords {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Complete suggests names at line:col (1-based, columns in characters) of
// source, the document's current text. After a `.` it lists the members of the
// type to its left, found by checking the document with the cursor's member
// access completed to a valid one; elsewhere, the names in scope and keywords.
// It works on a document that does not check.
func Complete(path, source string, line, col int, read ReadFunc, opts BuildOptions) (items []Completion) {
	defer func() {
		if r := recover(); r != nil {
			items = nil
		}
	}()
	text := lineText(source, line)
	runes := []rune(text)
	if col-1 > len(runes) {
		col = len(runes) + 1
	}
	i := col - 1
	for i > 0 && isIdentPart(runes[i-1]) {
		i--
	}
	prefix := string(runes[i:min(col-1, len(runes))])
	if items, ok := completeImportSpec(path, string(runes[:min(col-1, len(runes))])); ok {
		return items
	}
	if i > 0 && (runes[i-1] == '.') {
		return completeMembers(path, source, line, i-1, prefix, read, opts)
	}
	return completeScope(path, source, line, col, prefix, read, opts)
}

func lineText(source string, line int) string {
	for n, l := range strings.Split(source, "\n") {
		if n+1 == line {
			return strings.TrimRight(l, "\r")
		}
	}
	return ""
}

// replaceLine returns source with the given line replaced.
func replaceLine(source string, line int, text string) string {
	ls := strings.Split(source, "\n")
	if line >= 1 && line <= len(ls) {
		ls[line-1] = text
	}
	return strings.Join(ls, "\n")
}

func withPrefix(items []Completion, prefix string) []Completion {
	var out []Completion
	for _, c := range items {
		if strings.HasPrefix(c.Label, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// completeMembers lists the members of the expression that ends at the dot at
// rune index dot of the line.
func completeMembers(path, source string, line, dot int, prefix string, read ReadFunc, opts BuildOptions) []Completion {
	runes := []rune(lineText(source, line))
	// The member name is replaced by `length`-free probe `__m`, so the text is
	// a complete member access, and the object's type is read from the checker.
	probeLine := string(runes[:dot+1]) + "__probe" + string(runes[dot+1+len([]rune(prefix)):])
	// A statement on its own line that is only `x.` would be incomplete: end it.
	a := Analyze(path, replaceLine(source, line, probeLine), read, opts)
	var obj Type
	var found bool
	if a.File != nil {
		ix := a.index()
		for _, m := range ix.mems {
			if m.Name == "__probe" && m.NamePos.Line == line {
				if t, ok := a.Info.typeOf(m.Object); ok {
					obj, found = t, true
				}
				if id, ok := m.Object.(*Ident); ok && !found {
					if d, ok := a.identDecl(id); ok && d.Kind == "namespace" {
						return withPrefix(a.moduleMembers(d.Node.(*Module)), prefix)
					}
				}
			}
		}
	}
	if !found {
		return nil
	}
	return withPrefix(a.membersOf(obj), prefix)
}

// membersOf lists what `value.` offers for a value of type t.
func (a *Analysis) membersOf(t Type) []Completion {
	var out []Completion
	add := func(label, kind, detail string) {
		out = append(out, Completion{Label: label, Kind: kind, Detail: detail})
	}
	addDoc := func(label, kind, detail string, pos Pos, mod *Module) {
		out = append(out, a.described(label, kind, declInfo{Name: label, Kind: kind, Pos: pos, Mod: mod}, detail))
	}
	nn := t.NonNull()
	switch {
	case nn.IsClass() || nn.IsObject():
		o := nn.obj()
		seen := map[string]bool{}
		if k := o.class; k != nil {
			for _, f := range k.fields {
				if f.access == "private" || seen[f.name] {
					continue
				}
				seen[f.name] = true
				addDoc(f.name, "property", f.typ.String(), f.pos, a.moduleOf(f.pos))
			}
			for _, m := range k.vtable {
				if m.accessor != "" {
					if m.access != "private" && !seen[m.prop] {
						seen[m.prop] = true
						if m.fn != nil {
							addDoc(m.prop, "property", accessorType(m).String(), m.fn.NamePos, a.moduleOf(m.fn.NamePos))
						} else {
							add(m.prop, "property", accessorType(m).String())
						}
					}
					continue
				}
				if m.access == "private" || seen[m.name] || m.name == "constructor" {
					continue
				}
				seen[m.name] = true
				if m.fn != nil {
					addDoc(m.name, "method", m.typ.String(), m.fn.NamePos, a.moduleOf(m.fn.NamePos))
				} else {
					add(m.name, "method", m.typ.String())
				}
			}
		}
		var idecl *InterfaceDecl
		var imod *Module
		if o.name != "" {
			if d, ok := a.resolveName(a.entry, o.name, 0); ok {
				idecl, _ = d.Node.(*InterfaceDecl)
				imod = d.Mod
			}
		}
		for _, m := range o.members {
			if seen[m.Name] {
				continue
			}
			seen[m.Name] = true
			kind := "property"
			if m.Method {
				kind = "method"
			}
			add(m.Name, kind, m.Type.String())
			if idecl != nil {
				if doc := a.ifaceDoc(imod, idecl, m.Name, 0); doc != nil {
					out[len(out)-1].Doc, out[len(out)-1].Deprecated = a.render(doc, imod), doc.Deprecated
				}
			}
		}
	case nn == TypeString:
		add("length", "property", "number")
		for _, n := range sortedKeys(stringMethods) {
			add(n, "method", "")
		}
	case nn.IsArray() || nn.IsTuple():
		add("length", "property", "number")
		for _, n := range sortedKeys(arrayMethods) {
			add(n, "method", "")
		}
		for _, n := range sortedKeys(callbackMethods) {
			add(n, "method", "")
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (a *Analysis) moduleMembers(m *Module) []Completion {
	var out []Completion
	for _, n := range sortedKeys(m.exports) {
		kind := "variable"
		if d, ok := a.resolveName(m.exports[n].mod, m.exports[n].name, 0); ok {
			kind = d.Kind
		}
		out = append(out, a.resolved(n, kind, m.exports[n].mod, m.exports[n].name))
		out[len(out)-1].Kind = kind
	}
	return out
}

// completeScope lists the names visible at line:col and the keywords. The
// document is analyzed as it is, or, when it does not check, by what its
// syntax tree declares.
func completeScope(path, source string, line, col int, prefix string, read ReadFunc, opts BuildOptions) []Completion {
	a := Analyze(path, source, read, opts)
	if a.File == nil {
		// Unparseable: try again without the line being typed.
		a = Analyze(path, replaceLine(source, line, ""), read, opts)
	}
	seen := map[string]bool{}
	var out []Completion
	add := func(c Completion) {
		if !seen[c.Label] && strings.HasPrefix(c.Label, prefix) && c.Label != "" && c.Label[0] != '<' && c.Label[0] != '$' {
			seen[c.Label] = true
			out = append(out, c)
		}
	}
	if a.File != nil {
		for _, d := range a.index().decls {
			if d.blk != nil && !blockHolds(d.blk, line, col) {
				continue
			}
			if d.Kind == "property" || d.Kind == "method" || d.Kind == "constructor" {
				continue
			}
			add(a.described(d.Name, d.Kind, d, a.signature(d, false)))
		}
		for _, im := range a.File.Imports {
			for _, s := range im.Names {
				add(a.resolved(s.Alias, "import", a.entry, s.Alias))
			}
			if im.Namespace != "" {
				add(Completion{Label: im.Namespace, Kind: "namespace"})
			}
			if im.Default != "" {
				add(a.resolved(im.Default, "import", a.entry, im.Default))
			}
		}
		if a.entry != nil {
			for _, m := range a.entry.implicit {
				for _, n := range sortedKeys(m.exports) {
					add(a.resolved(n, "std", m.exports[n].mod, m.exports[n].name))
				}
			}
		}
	}
	for _, n := range sortedKeys(namespaces) {
		add(Completion{Label: n, Kind: "namespace"})
	}
	for _, n := range sortedKeys(globalFuncs) {
		add(Completion{Label: n, Kind: "function"})
	}
	for _, n := range sortedKeys(timerFuncs) {
		add(Completion{Label: n, Kind: "function"})
	}
	for _, k := range keywordList() {
		add(Completion{Label: k, Kind: "keyword"})
	}
	return out
}

// blockHolds reports whether line:col lies inside block b.
func blockHolds(b *Block, line, col int) bool {
	after := line > b.Pos.Line || line == b.Pos.Line && col > b.Pos.Col
	before := b.End.Line == 0 || line < b.End.Line || line == b.End.Line && col <= b.End.Col
	return after && before
}

// accessorType is the type of the property a getter or a setter serves.
func accessorType(m *methodInfo) Type {
	if m.accessor == "get" {
		return m.typ.Result()
	}
	return m.typ.Params()[0]
}

// accessorText is the type of the property a getter or a setter declares.
func (a *Analysis) accessorText(m *ClassMember) string {
	if a.Info == nil {
		return ""
	}
	if i, ok := a.Info.FuncOf[m.Fn]; ok && i < len(a.Info.Sigs) {
		sig := a.Info.Sigs[i]
		if m.Accessor == "get" {
			return sig.Result.String()
		}
		return sig.Params[len(sig.Params)-1].String()
	}
	return ""
}

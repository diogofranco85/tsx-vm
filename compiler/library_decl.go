package compiler

import (
	"fmt"
	"sort"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// The declarations of a compiled library (stage 39b): `tsv build --lib` writes
// them as a .d.tsv, the language's own syntax with `declare` and no bodies,
// each declaration preceded by its `/** */` comment, and the bodies of the
// generic exports as the intermediate text (IR) the consumer's compiler
// monomorphizes. Both are cut from the library's own source, token by token,
// so the checker and the formatter need no printer of their own.

// topItem is one top-level item of a file: the tokens it spans and, when it
// declares exactly one thing, the declaration.
type topItem struct {
	start, end int // token indices, end exclusive
	decl       Node
	exported   bool
}

type declCounts [9]int

func countDecls(f *File) declCounts {
	return declCounts{len(f.Funcs), len(f.Aliases), len(f.Interfaces), len(f.Classes), len(f.Enums), len(f.Imports), len(f.Stmts), len(f.Impls), len(f.Extensions)}
}

func newTopItem(f *File, before declCounts, start, end int) *topItem {
	it := &topItem{start: start, end: end}
	after := countDecls(f)
	switch {
	case after[8] == before[8]+1:
		it.decl = f.Extensions[before[8]]
		return it
	case after[7] == before[7]+1:
		it.decl = f.Impls[before[7]]
		return it
	}
	grew, which := 0, -1
	for i := range after[:6] { // a class also adds its statement
		if after[i] > before[i] {
			grew += after[i] - before[i]
			which = i
		}
	}
	if grew == 0 && after[6] == before[6]+1 {
		if v, ok := f.Stmts[before[6]].(*VarDecl); ok && !isHidden(v.Name) && v.Shape == nil {
			it.decl = v
		}
	}
	if grew != 1 {
		return it
	}
	switch which {
	case 0:
		it.decl = f.Funcs[before[0]]
	case 1:
		it.decl = f.Aliases[before[1]]
	case 2:
		it.decl = f.Interfaces[before[2]]
	case 3:
		it.decl = f.Classes[before[3]]
	case 4:
		it.decl = f.Enums[before[4]]
	case 5:
		it.decl = f.Imports[before[5]]
	}
	return it
}

func declNameOf(n Node) string {
	switch d := n.(type) {
	case *FuncDecl:
		return d.Name
	case *AliasDecl:
		return d.Name
	case *InterfaceDecl:
		return d.Name
	case *ClassDecl:
		return d.Name
	case *EnumDecl:
		return d.Name
	case *VarDecl:
		return d.Name
	}
	return ""
}

// libSource is one library file with what slicing it needs.
type libSource struct {
	m      *Module
	src    []rune
	toks   []Token
	comms  []Comment
	starts []int
	// before maps a token index to the comments written right before it.
	before map[int][]Comment
	// unit: the declarations of a unit of the per-module cache (stage 55b):
	// no documentation, comments blanked instead of cut, so a line stays
	// where the source has it.
	unit bool
}

func newLibSource(m *Module, text string) (*libSource, error) {
	toks, comms, err := tokenize(text, m.Name)
	if err != nil {
		return nil, err
	}
	s := &libSource{m: m, src: []rune(text), toks: toks, comms: comms, before: map[int][]Comment{}}
	s.starts = []int{0}
	for i, r := range s.src {
		if r == '\n' {
			s.starts = append(s.starts, i+1)
		}
	}
	for _, c := range comms {
		s.before[c.Before] = append(s.before[c.Before], c)
	}
	return s, nil
}

func (s *libSource) off(p Pos) int {
	if p.Line < 1 || p.Line > len(s.starts) {
		return len(s.src)
	}
	return min(s.starts[p.Line-1]+p.Col-1, len(s.src))
}

func (s *libSource) tokOff(i int) int {
	if i >= len(s.toks) {
		return len(s.src)
	}
	return s.off(Pos{Line: s.toks[i].Line, Col: s.toks[i].Col})
}

func (s *libSource) slice(a, b int) string {
	if b < a {
		return ""
	}
	return string(s.src[a:b])
}

// limit is where what precedes token i ends: the start of the first comment
// written before it, else the token itself.
func (s *libSource) limit(i int) int {
	end := s.tokOff(i)
	for _, c := range s.before[i] {
		end = min(end, s.off(Pos{Line: c.Line, Col: c.Col}))
	}
	return end
}

// doc is the `/** */` comment written right before token i, with a newline.
func (s *libSource) doc(i int) string {
	if s.unit {
		return ""
	}
	var text string
	for _, c := range s.before[i] {
		if isDocComment(c) {
			text = c.Text
		}
	}
	if text == "" {
		return ""
	}
	return text + "\n"
}

// itemEnd is the end offset of an item's text: before the comments that
// belong to what follows, without trailing blanks.
func (s *libSource) itemEnd(it *topItem) int { return s.limit(it.end) }

// headIndex is the index of the first token of the declaration proper: past
// `export` and `internal`. exported says whether other files may import it.
func (s *libSource) headIndex(it *topItem) (idx int, public bool) {
	idx = it.start
	if s.toks[idx].Kind == KwExport {
		idx++
		public = true
		if t := s.toks[idx]; t.Kind == TokIdent && t.Text == "internal" {
			idx++
			public = false
		}
		if s.unit && s.toks[idx].Kind == KwDefault {
			idx++
		}
	}
	return idx, public
}

// libItem is a top-level declaration of the library, found by name.
type libItem struct {
	src      *libSource
	it       *topItem
	name     string
	exported bool // listed by the entry file's `export`
	internal bool // ... as `export internal`
	def      bool // ... as `export default`
}

// declGen produces the .d.tsv and the IR.
type declGen struct {
	srcs    []*libSource // library files, dependencies first, the entry last
	items   map[string][]*libItem
	impls   map[string][]*libItem // by class name
	emitted map[*libItem]bool
	queue   []*libItem
	imports []string
	seen    map[string]bool
	decls   []emittedDecl
	ir      []string
	// unit is the declaration mode of the per-module cache (stage 55b): one
	// source, every import kept as written, internal exports kept, no
	// renaming, the text of each item placed on the line the source has it
	// and the generic bodies kept as irItems that remember their position.
	unit    bool
	irItems []vm.IRItem
	// placed are the pieces of a unit's declarations that are not emitted
	// items (imports, export clauses), each with the position it had.
	placed []placedText
	// fieldType is the type the checker inferred for a field written without
	// one.
	fieldType func(*ClassDecl, string) string
	// classes and funcs list what the declarations stub: the keys the
	// linker finds the bytecode by.
	classes []*ClassDecl
	funcs   []*FuncDecl
	vars    []*VarDecl
	// stdExports and aliasClause are the export clauses the declarations
	// need besides `export` written before a declaration: re-exports of
	// the standard library, and renamed or re-exported names.
	generics    []string
	stdExports  []string
	aliasClause []string
	// varType is the type the checker gave a variable.
	varType func(*VarDecl) string
}

func asName(local, export string) string {
	if local == export {
		return ""
	}
	return " as " + export
}

type emittedDecl struct {
	item *libItem
	text string
}

// generate returns the text of the .d.tsv and of the IR for the exports of the
// entry (the last source).
func generateDecls(srcs []*libSource, name string, fieldType func(*ClassDecl, string) string, varType func(*VarDecl) string) (g *declGen, decl, ir string, err error) {
	return generate(srcs, name, fieldType, varType, false)
}

// generateUnitDecls is the declarations of one module for the per-module cache
// (stage 55b): the text of the declarations, written so every item sits on
// the line and column of the source, and the generic bodies as items with
// the position they have in the source.
func generateUnitDecls(src *libSource, fieldType func(*ClassDecl, string) string, varType func(*VarDecl) string) (decl string, items []vm.IRItem, err error) {
	src.unit = true
	g, decl, _, err := generate([]*libSource{src}, src.m.Name, fieldType, varType, true)
	if err != nil {
		return "", nil, err
	}
	return decl, g.irItems, nil
}

func generate(srcs []*libSource, name string, fieldType func(*ClassDecl, string) string, varType func(*VarDecl) string, unit bool) (g *declGen, decl, ir string, err error) {
	g = &declGen{srcs: srcs, items: map[string][]*libItem{}, impls: map[string][]*libItem{}, emitted: map[*libItem]bool{}, seen: map[string]bool{}, fieldType: fieldType, varType: varType, unit: unit}
	entry := srcs[len(srcs)-1]
	byMod := map[*Module]*libSource{}
	for _, s := range srcs {
		byMod[s.m] = s
		for _, it := range s.m.File.items {
			switch d := it.decl.(type) {
			case *ImplDecl:
				g.impls[d.Class] = append(g.impls[d.Class], &libItem{src: s, it: it, name: d.Class})
				continue
			case *ExtDecl:
				li := &libItem{src: s, it: it, name: "extension:" + d.Funcs[0].Name}
				for _, fn := range d.Funcs {
					g.items[fn.Name] = append(g.items[fn.Name], li)
				}
				continue
			}
			n := declNameOf(it.decl)
			if n == "" {
				continue
			}
			g.items[n] = append(g.items[n], &libItem{src: s, it: it, name: n})
		}
	}
	if err := g.imports_(); err != nil {
		return nil, "", "", err
	}
	var names []string
	for n, e := range entry.m.exports {
		if e.internal == "" || unit {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var clause []string
	for _, n := range names {
		e := entry.m.exports[n]
		src := byMod[e.mod]
		if src == nil { // a re-export of a standard module: repeat the clause
			for _, x := range entry.m.File.Exports {
				switch {
				case x.From != nil && x.Export == n:
					g.stdExports = append(g.stdExports, fmt.Sprintf("export { %s%s } from %q;", x.Local, asName(x.Local, n), x.From.Path))
				case unit && x.Export == n: // an imported name, exported again
					g.stdExports = append(g.stdExports, fmt.Sprintf("export { %s%s };", x.Local, asName(x.Local, n)))
				}
			}
			continue
		}
		li := g.find(src, e.name)
		if li == nil {
			return nil, "", "", g.errAt(entry, e.pos, "export %q is not a function, class, interface, type, enum or variable declared on its own (one variable per statement, no destructuring)", n)
		}
		if unit && n == "default" && src == entry && li.it.start+1 < len(src.toks) && src.toks[li.it.start+1].Kind == KwDefault {
			li.exported, li.def = true, true
		} else if src == entry && e.name == n {
			li.exported, li.internal = true, e.internal != ""
		} else if e.internal != "" {
			return nil, "", "", g.errAt(entry, e.pos, "export %q is internal under another name; a unit cannot declare it", n)
		} else {
			clause = append(clause, e.name+asName(e.name, n))
		}
		g.queue = append(g.queue, li)
	}
	g.aliasClause = clause
	sort.Slice(g.queue, func(i, j int) bool { return g.queue[i].it.start < g.queue[j].it.start })
	for len(g.queue) > 0 {
		li := g.queue[0]
		g.queue = g.queue[1:]
		if g.emitted[li] {
			continue
		}
		g.emitted[li] = true
		if err := g.emit(li); err != nil {
			return nil, "", "", err
		}
	}
	order := map[*libSource]int{}
	for i, s := range srcs {
		order[s] = i
	}
	sort.SliceStable(g.decls, func(i, j int) bool {
		a, b := g.decls[i].item, g.decls[j].item
		if a.src != b.src {
			return order[a.src] < order[b.src]
		}
		return a.it.start < b.it.start
	})
	seen := map[string]bool{}
	for _, d := range g.decls {
		if n := d.item.name; seen[n] {
			return nil, "", "", g.errAt(d.item.src, Pos{Line: 1, Col: 1}, "two declarations named %q are part of the library's declarations; rename one", n)
		} else {
			seen[n] = true
		}
	}
	if unit {
		return g, g.unitText(entry), "", nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "// Declarations of the compiled library %s, written by `tsv build --lib`.\n// Do not edit: the bytecode in the .tsvl is checked against them.\n\n", name)
	for _, imp := range g.imports {
		sb.WriteString(imp + "\n")
	}
	if len(g.imports) > 0 {
		sb.WriteString("\n")
	}
	for _, d := range g.decls {
		sb.WriteString(d.text + "\n\n")
	}
	if len(g.aliasClause) > 0 {
		sb.WriteString("export { " + strings.Join(g.aliasClause, ", ") + " };\n\n")
	}
	for _, x := range g.stdExports {
		sb.WriteString(x + "\n\n")
	}
	text := strings.TrimRight(sb.String(), "\n") + "\n"
	return g, text, strings.Join(g.ir, "\n\n"), nil
}

func (g *declGen) errAt(s *libSource, p Pos, format string, args ...any) error {
	return newError(s.m.Name, p.Line, p.Col, format, args...)
}

// find is the declaration called name, preferring the file asked for.
func (g *declGen) find(from *libSource, name string) *libItem {
	var hit *libItem
	for _, li := range g.items[name] {
		if li.src == from {
			return li
		}
		hit = li
	}
	return hit
}

// imports_ collects the standard-library imports of every file, and refuses
// any other import that is not one of the library's own files.
// Named imports are merged per module, so two files importing the same name
// declare it once.
func (g *declGen) imports_() error {
	if g.unit { // a unit's names must resolve as in the source: keep every import as written
		s := g.srcs[0]
		for _, it := range s.m.File.items {
			if _, ok := it.decl.(*ImportDecl); ok && s.toks[it.start].Kind == KwImport {
				g.place(s, it.start, strings.TrimSpace(s.slice(s.tokOff(it.start), s.itemEnd(it))))
			}
		}
		return nil
	}
	var paths []string
	named := map[string][]ImportSpec{}
	for _, s := range g.srcs {
		for _, it := range s.m.File.items {
			imp, ok := it.decl.(*ImportDecl)
			if !ok {
				continue
			}
			path := imp.Ref.Path
			if _, std, _ := stdSpec(path); std && imp.Default == "" && imp.Namespace == "" && len(imp.Names) > 0 {
				if _, ok := named[path]; !ok {
					paths = append(paths, path)
				}
				named[path] = mergeImportSpecs(named[path], imp)
				continue
			}
			if _, std, _ := stdSpec(path); std {
				text := strings.TrimSpace(s.slice(s.tokOff(it.start), s.itemEnd(it)))
				if !g.seen[text] {
					g.seen[text] = true
					g.imports = append(g.imports, text)
				}
				continue
			}
			if !strings.HasPrefix(path, "./") && !strings.HasPrefix(path, "../") {
				return g.errAt(s, imp.Ref.Pos, "a compiled library may import only its own files and the standard library, not %q", path)
			}
			if imp.Namespace != "" || imp.Default != "" {
				return g.errAt(s, imp.Pos, "a compiled library cannot use a default import of its own files")
			}
			for _, n := range imp.Names {
				if n.Alias != n.Name {
					return g.errAt(s, n.Pos, "a compiled library cannot rename an import of its own files (%s as %s)", n.Name, n.Alias)
				}
			}
		}
	}
	for _, path := range paths {
		var parts []string
		for _, n := range named[path] {
			p := n.Name
			if n.Alias != n.Name {
				p += " as " + n.Alias
			}
			if n.TypeOnly {
				p = "type " + p
			}
			parts = append(parts, p)
		}
		g.imports = append(g.imports, fmt.Sprintf("import { %s } from %q", strings.Join(parts, ", "), path))
	}
	return nil
}

// mergeImportSpecs adds the names of imp to specs, once per local name; a
// name stays type-only only if every import of it is.
func mergeImportSpecs(specs []ImportSpec, imp *ImportDecl) []ImportSpec {
next:
	for _, n := range imp.Names {
		n.TypeOnly = n.TypeOnly || imp.TypeOnly
		for i := range specs {
			if specs[i].Alias == n.Alias {
				specs[i].TypeOnly = specs[i].TypeOnly && n.TypeOnly
				continue next
			}
		}
		specs = append(specs, n)
	}
	return specs
}

// refs queues the declarations the identifiers of tokens [a, b) name:
// types always, functions only when the tokens are generic code that will
// be compiled by the consumer.
func (g *declGen) refs(s *libSource, ranges [][2]int, code bool) {
	for _, r := range ranges {
		for i := r[0]; i < r[1] && i < len(s.toks); i++ {
			if s.toks[i].Kind != TokIdent {
				continue
			}
			for _, li := range g.items[s.toks[i].Text] {
				switch li.it.decl.(type) {
				case *FuncDecl, *VarDecl:
					if !code {
						continue
					}
				}
				if !g.emitted[li] {
					g.queue = append(g.queue, li)
				}
			}
		}
	}
}

// bodyRange is the token range of a block, both braces included.
func (s *libSource) bodyRange(b *Block) [2]int {
	if b == nil || b.End.Line == 0 {
		return [2]int{0, 0}
	}
	return [2]int{s.at(b.Pos.Line, b.Pos.Col), s.at(b.End.Line, b.End.Col) + 1}
}

// outside is [a, b) without the given ranges.
func outside(a, b int, cut [][2]int) [][2]int {
	sort.Slice(cut, func(i, j int) bool { return cut[i][0] < cut[j][0] })
	var out [][2]int
	at := a
	for _, c := range cut {
		if c[1] <= c[0] {
			continue
		}
		out = append(out, [2]int{at, c[0]})
		at = c[1]
	}
	return append(out, [2]int{at, b})
}

func (g *declGen) emit(li *libItem) error {
	s, it := li.src, li.it
	idx, _ := s.headIndex(it)
	head := ""
	if li.exported {
		head = "export "
		if li.internal {
			head = "export internal "
		}
		if li.def {
			head = "export default "
		}
	}
	text := ""
	switch d := it.decl.(type) {
	case *FuncDecl:
		if d.Native != "" || (d.Arrow && len(d.TypeParams) == 0) || (!d.Arrow && d.Body == nil) {
			return g.errAt(s, d.NamePos, "a function of a compiled library must be declared with `function` and a body")
		}
		var sig string
		if d.Arrow { // `const f = <T>(x: T): T => x` is declared as the function it is
			a := idx + 3
			for depth := 0; ; a++ {
				k := s.toks[a].Kind
				if k == PuncArrow && depth == 0 {
					break
				}
				switch k {
				case PuncLt, PuncLParen, PuncLBracket, PuncLBrace:
					depth++
				case PuncGt, PuncRParen, PuncRBracket, PuncRBrace:
					depth--
				}
			}
			sig = "function " + d.Name + strings.TrimRight(s.slice(s.tokOff(idx+3), s.tokOff(a)), " \t\r\n")
		} else {
			sig = strings.TrimRight(s.slice(s.tokOff(idx), s.off(d.Body.Pos)), " \t\r\n")
		}
		text = s.doc(it.start) + head + "declare " + sig + ";"
		g.funcs = append(g.funcs, d)
		if len(d.TypeParams) > 0 {
			g.refs(s, [][2]int{{idx, it.end}}, true)
			edits, err := s.renameLocals(d, idx, it.end)
			if err != nil {
				return err
			}
			g.addIR(s, idx, head, strings.TrimSpace(s.rewrite(s.tokOff(idx), s.itemEnd(it), edits)))
		} else {
			body := s.bodyRange(d.Body)
			g.refs(s, [][2]int{{idx, body[0]}}, false)
		}
	case *VarDecl:
		kw := "let"
		if d.IsConst {
			kw = "const"
		}
		typ := g.varType(d)
		if d.Declared != nil {
			c := s.at(d.NamePos.Line, d.NamePos.Col)
			if s.toks[c+1].Kind == PuncColon { // `x: T = ...`: the type as written
				e := c + 2
				for s.toks[e].Kind != PuncAssign {
					e++
				}
				typ = strings.TrimSpace(s.slice(s.tokOff(c+2), s.tokOff(e)))
				g.refs(s, [][2]int{{c + 2, e}}, false)
			}
		} else {
			g.refWords(typ)
		}
		text = s.doc(it.start) + head + "declare " + kw + " " + d.Name + ": " + typ + ";"
		g.vars = append(g.vars, d)
	case *ClassDecl:
		t, err := g.classText(li, d, idx, head)
		if err != nil {
			return err
		}
		text = t
		g.classes = append(g.classes, d)
		for _, im := range g.impls[d.Name] {
			if im.src == s {
				t, err := g.implText(im)
				if err != nil {
					return err
				}
				text += "\n\n" + t
			}
		}
	case *ExtDecl:
		// An extension ships as source: it is monomorphized (generic) or a
		// plain function the consumer compiles from the same text.
		edits, err := s.renameFuncs(d.Funcs, nil, idx, it.end)
		if err != nil {
			return err
		}
		g.refs(s, [][2]int{{idx, it.end}}, true)
		if g.unit {
			head = s.slice(s.tokOff(it.start), s.tokOff(idx))
		}
		text = s.doc(it.start) + head + strings.TrimSpace(s.rewrite(s.tokOff(idx), s.itemEnd(it), edits))
	case *InterfaceDecl:
		src := strings.TrimRight(s.slice(s.tokOff(idx), s.itemEnd(it)), " \t\r\n")
		if d.Trait && len(d.Defaults) > 0 { // the defaults are source, copied into each implementing class
			var ms []*ClassMember
			for _, def := range d.Defaults {
				m, err := parseDefault(def)
				if err != nil {
					return err
				}
				ms = append(ms, m)
			}
			edits, err := s.renameFuncs(nil, ms, idx, it.end)
			if err != nil {
				return err
			}
			src = strings.TrimSpace(s.rewrite(s.tokOff(idx), s.itemEnd(it), edits))
			g.refs(s, [][2]int{{idx, it.end}}, true)
		} else {
			g.refs(s, [][2]int{{idx, it.end}}, false)
		}
		text = s.doc(it.start) + head + src
	case *AliasDecl, *EnumDecl:
		text = s.doc(it.start) + head + strings.TrimRight(s.slice(s.tokOff(idx), s.itemEnd(it)), " \t\r\n")
		g.refs(s, [][2]int{{idx, it.end}}, false)
	}
	g.decls = append(g.decls, emittedDecl{li, text})
	return nil
}

type libMember struct {
	start int // token index
	body  *Block
	field *ClassMember
	pos   Pos
}

func (g *declGen) classText(li *libItem, d *ClassDecl, idx int, head string) (string, error) {
	s, it := li.src, li.it
	implicit := d.Ctor == nil || d.Ctor.Body.End.Line == 0 // the checker writes one for a class without
	// A record's header is its constructor and its generated members are
	// written again when the declaration is read: only the body's methods
	// are text of the source.
	written := func(m *ClassMember) bool {
		// Members of `impl` blocks and copies of trait defaults are not written in the class.
		ti, in := s.lookup(m.Pos.Line, m.Pos.Col)
		if m.Pos.File != d.Pos.File || !in || ti < li.it.start || ti >= li.it.end {
			return false
		}
		return !d.Record || m.Pos != d.NamePos && m.Pos != d.Pos
	}
	generic := len(d.TypeParams) > 0
	// Decorators stay in the declaration: the consumer's checker needs them
	// (injectable classes, metadata, @OnEvent) and never runs them.
	decText, decFrom := "", -1
	if s.toks[idx].Kind == PuncAt {
		decFrom = idx
		j := idx
		for depth := 0; ; j++ {
			k := s.toks[j].Kind
			if depth == 0 && (k == KwExport || k == KwClass || k == TokIdent && (s.toks[j].Str == "abstract" || s.toks[j].Str == "final" || s.toks[j].Str == "record")) {
				break
			}
			switch k {
			case PuncLParen, PuncLBracket, PuncLBrace:
				depth++
			case PuncRParen, PuncRBracket, PuncRBrace:
				depth--
			}
		}
		decText = strings.TrimRight(s.slice(s.tokOff(idx), s.tokOff(j)), " \t\r\n") + "\n"
		if g.unit { // the class keeps the line it has in the source
			decText = strings.TrimRight(decText, "\n") + strings.Repeat("\n", max(s.toks[j].Line-s.toks[j-1].Line, 0))
			if s.toks[j].Line == s.toks[j-1].Line {
				decText += " "
			}
		}
		if s.toks[j].Kind == KwExport {
			j++
		}
		idx = j
	}
	decorated := decFrom >= 0
	if generic && implicit && d.Extends != nil {
		return "", g.errAt(s, d.NamePos, "generic class %s extends another class: write its constructor so the library's declarations can carry it", d.Name)
	}
	// A subclass without a constructor takes its base's parameters.
	implicitCtor := "constructor();"
	if implicit && d.Extends != nil && d.Ctor != nil {
		var ps []string
		for i, p := range d.Ctor.Params {
			if i == 0 && p.Name == "this" {
				continue
			}
			if p.Optional || p.Rest || p.Default != nil || p.Type == nil || p.Type.Known == 0 {
				return "", g.errAt(s, d.NamePos, "class %s extends a class whose constructor has optional or rest parameters: write its constructor so the library's declarations can carry it", d.Name)
			}
			ps = append(ps, fmt.Sprintf("a%d: %s", len(ps), p.Type.Known.String()))
			g.refWords(p.Type.Known.String())
		}
		implicitCtor = "constructor(" + strings.Join(ps, ", ") + ");"
	}
	open := idx
	for s.toks[open].Kind != PuncLBrace {
		open++
	}
	closing := it.end - 1
	var mems []libMember
	for _, m := range d.Members {
		if !written(m) {
			continue
		}
		start := s.at(m.Pos.Line, m.Pos.Col)
		if len(m.Decorators) > 0 {
			start = s.at(m.Decorators[0].Pos.Line, m.Decorators[0].Pos.Col)
			decorated = true
		}
		if generic && m.Fn == nil && m.Type == nil && !m.Static {
			return "", g.errAt(s, m.NamePos, "field %q of a generic class needs a type annotation in a compiled library", m.Name)
		}
		mems = append(mems, libMember{start: start, field: m, pos: m.NamePos})
		if m.Fn != nil {
			mems[len(mems)-1].body = m.Fn.Body
		}
	}
	var cut [][2]int
	if !implicit && !d.Record {
		mems = append(mems, libMember{start: s.at(d.Ctor.Pos.Line, d.Ctor.Pos.Col), body: d.Ctor.Body})
	}
	sort.Slice(mems, func(i, j int) bool { return mems[i].start < mems[j].start })
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s%s%sdeclare %s {%s", s.doc(it.start), decText, head, strings.TrimRight(s.slice(s.tokOff(idx), s.tokOff(open)), " \t\r\n"), g.eol(""))
	if implicit && !d.Record {
		sb.WriteString("  " + implicitCtor + g.eol(implicitCtor))
	}
	for i, m := range mems {
		limit := s.limit(closing)
		if i+1 < len(mems) {
			limit = s.limit(mems[i+1].start)
		}
		from := s.tokOff(m.start)
		var line string
		switch {
		case m.body != nil && m.body.End.Line > 0:
			line = strings.TrimRight(s.slice(from, s.off(m.body.Pos)), " \t\r\n") + ";"
			cut = append(cut, s.bodyRange(m.body))
		case m.field != nil && m.field.Fn == nil && m.field.Value != nil:
			eq := s.at(m.pos.Line, m.pos.Col)
			for s.toks[eq].Kind != PuncAssign {
				eq++
			}
			line = strings.TrimRight(s.slice(from, s.tokOff(eq)), " \t\r\n")
			if m.field.Type == nil {
				line += ": " + g.fieldType(d, m.field.Name)
			}
			line += ";"
		default:
			line = strings.TrimRight(strings.TrimRight(s.slice(from, limit), " \t\r\n"), ";") + ";"
		}
		for _, l := range strings.Split(strings.TrimRight(s.doc(m.start), "\n"), "\n") {
			if l != "" {
				sb.WriteString("  " + l + "\n")
			}
		}
		sb.WriteString("  " + line + g.eol(line))
	}
	sb.WriteString("}")
	g.refs(s, outside(idx, it.end, cut), decorated)
	if decFrom >= 0 {
		g.refs(s, [][2]int{{decFrom, idx}}, true)
	}
	if err := g.classIR(li, d, idx, head, mems); err != nil {
		return "", err
	}
	return sb.String(), nil
}

// classIR ships the text of a generic class, or of the generic methods of
// another one, as source the consumer's compiler instantiates; its locals are
// renamed like a generic function's.
func (g *declGen) classIR(li *libItem, d *ClassDecl, idx int, head string, mems []libMember) error {
	s, it := li.src, li.it
	if len(d.TypeParams) > 0 {
		edits, err := s.renameMembers(d.Members, writtenCtor(d), idx, it.end)
		if err != nil {
			return err
		}
		g.refs(s, [][2]int{{idx, it.end}}, true)
		g.addIR(s, idx, head, strings.TrimSpace(s.rewrite(s.tokOff(idx), s.itemEnd(it), edits)))
		g.generics = append(g.generics, d.Name)
		return nil
	}
	var gen []*ClassMember
	for _, m := range d.Members {
		if m.Fn != nil && len(m.Fn.TypeParams) > 0 {
			gen = append(gen, m)
		}
	}
	if len(gen) == 0 {
		return nil
	}
	edits, err := s.renameMembers(gen, nil, idx, it.end)
	if err != nil {
		return err
	}
	if g.unit { // one item per method, each at its own position
		for i, m := range mems {
			if m.field == nil || m.field.Fn == nil || len(m.field.Fn.TypeParams) == 0 {
				continue
			}
			limit, end := s.limit(it.end-1), it.end
			if i+1 < len(mems) {
				limit, end = s.limit(mems[i+1].start), mems[i+1].start
			}
			g.refs(s, [][2]int{{m.start, end}}, true)
			t := s.toks[m.start]
			if t.Line < 2 {
				return g.errAt(s, Pos{Line: t.Line, Col: t.Col}, "a generic method on the first line of a file cannot be part of a unit")
			}
			g.irItems = append(g.irItems, vm.IRItem{Line: uint32(t.Line - 1), Col: 1,
				Text: "class " + d.Name + " {\n" + strings.Repeat(" ", t.Col-1) + strings.TrimSpace(s.rewrite(s.tokOff(m.start), limit, edits)) + "\n}"})
		}
		return nil
	}
	var sb strings.Builder
	sb.WriteString("class " + d.Name + " {\n")
	for i, m := range mems {
		if m.field == nil || m.field.Fn == nil || len(m.field.Fn.TypeParams) == 0 {
			continue
		}
		limit, end := s.limit(it.end-1), it.end
		if i+1 < len(mems) {
			limit, end = s.limit(mems[i+1].start), mems[i+1].start
		}
		g.refs(s, [][2]int{{m.start, end}}, true)
		sb.WriteString("  " + strings.TrimSpace(s.rewrite(s.tokOff(m.start), limit, edits)) + "\n")
	}
	sb.WriteString("}")
	g.ir = append(g.ir, sb.String())
	return nil
}

func writtenCtor(d *ClassDecl) *FuncDecl {
	if d.Ctor == nil || d.Ctor.Body == nil || d.Ctor.Body.End.Line == 0 {
		return nil
	}
	return d.Ctor
}

// refWords queues the declarations a type written by the checker names.
func (g *declGen) refWords(typ string) {
	for _, w := range strings.FieldsFunc(typ, func(r rune) bool {
		return !(r == '_' || r == '$' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}) {
		for _, li := range g.items[w] {
			switch li.it.decl.(type) {
			case *AliasDecl, *InterfaceDecl, *ClassDecl, *EnumDecl:
				if !g.emitted[li] {
					g.queue = append(g.queue, li)
				}
			}
		}
	}
}

// implText declares an `impl Trait for Class` block: its methods stay
// bytecode, as the methods of the class do.
func (g *declGen) implText(li *libItem) (string, error) {
	s, it := li.src, li.it
	d := li.it.decl.(*ImplDecl)
	var sb strings.Builder
	sb.WriteString(s.doc(it.start))
	idx := it.start
	if s.toks[idx].Kind == KwExport {
		idx++
	}
	var open int
	for open = idx; s.toks[open].Kind != PuncLBrace; open++ {
	}
	sb.WriteString(strings.TrimRight(s.slice(s.tokOff(idx), s.tokOff(open)), " \t\r\n") + " {\n")
	var cut [][2]int
	for _, m := range d.Members {
		if m.Fn == nil || m.Fn.Body == nil || len(m.Fn.TypeParams) > 0 {
			return "", g.errAt(s, m.NamePos, "a generic method of an impl block cannot be part of a compiled library yet")
		}
		start := s.at(m.Pos.Line, m.Pos.Col)
		sb.WriteString("  " + strings.TrimRight(s.slice(s.tokOff(start), s.off(m.Fn.Body.Pos)), " \t\r\n") + ";\n")
		cut = append(cut, s.bodyRange(m.Fn.Body))
	}
	sb.WriteString("}")
	g.refs(s, outside(idx, it.end, cut), false)
	return sb.String(), nil
}

// placedText is a piece of a unit's declarations and the source position of
// its first token.
type placedText struct {
	line, col int
	text      string
}

// place keeps text to be written where token i of s is.
func (g *declGen) place(s *libSource, i int, text string) {
	g.placed = append(g.placed, placedText{s.toks[i].Line, s.toks[i].Col, text})
}

// posWriter writes text at the line and column the source has it, so a unit's
// declarations carry the same positions as the source they stand for.
type posWriter struct {
	sb        strings.Builder
	line, col int
}

func (w *posWriter) write(s string) {
	if w.line == 0 {
		w.line, w.col = 1, 1
	}
	w.sb.WriteString(s)
	for _, r := range s {
		if r == '\n' {
			w.line, w.col = w.line+1, 1
		} else {
			w.col++
		}
	}
}

// at moves to line, col with newlines and spaces; when the writer is already
// past it (text of a declaration longer than the source's), a space separates.
func (w *posWriter) at(line, col int) {
	w.write("")
	if line > w.line {
		w.write(strings.Repeat("\n", line-w.line))
	}
	if line == w.line && col > w.col {
		w.write(strings.Repeat(" ", col-w.col))
	} else if w.col > 1 {
		w.write(" ")
	}
}

// unitText writes the declarations of a unit: every piece at its position.
func (g *declGen) unitText(s *libSource) string {
	pieces := append([]placedText(nil), g.placed...)
	for _, d := range g.decls {
		t := s.toks[d.item.it.start]
		pieces = append(pieces, placedText{t.Line, t.Col, d.text})
	}
	sort.SliceStable(pieces, func(i, j int) bool {
		if pieces[i].line != pieces[j].line {
			return pieces[i].line < pieces[j].line
		}
		return pieces[i].col < pieces[j].col
	})
	var w posWriter
	for _, p := range pieces {
		w.at(p.line, p.col)
		w.write(p.text)
	}
	if len(g.aliasClause) > 0 {
		w.write("\nexport { " + strings.Join(g.aliasClause, ", ") + " };")
	}
	for _, x := range g.stdExports {
		w.write("\n" + x)
	}
	return w.sb.String() + "\n"
}

// addIR keeps the text of a generic body: the library's IR, or, for a unit, an
// item with the source position of its first token.
func (g *declGen) addIR(s *libSource, idx int, head, text string) {
	if !g.unit {
		g.ir = append(g.ir, head+text)
		return
	}
	g.irItems = append(g.irItems, vm.IRItem{Line: uint32(s.toks[idx].Line), Col: uint32(s.toks[idx].Col), Text: text})
}

// eol ends a line of a class declaration: a newline, except in a unit, whose
// declarations must not take more lines than the source (a `//` comment still
// ends its line).
func (g *declGen) eol(line string) string {
	if g.unit && !strings.Contains(line, "//") {
		return " "
	}
	return "\n"
}

// lookup is the index of the token that starts at line, col.
func (s *libSource) lookup(line, col int) (int, bool) {
	i := sort.Search(len(s.toks), func(i int) bool {
		t := s.toks[i]
		return t.Line > line || t.Line == line && t.Col >= col
	})
	if i < len(s.toks) && s.toks[i].Line == line && s.toks[i].Col == col {
		return i, true
	}
	return 0, false
}

// at is lookup for a position known to be a token's.
func (s *libSource) at(line, col int) int {
	i, _ := s.lookup(line, col)
	return i
}

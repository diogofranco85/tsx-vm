package compiler

import (
	"fmt"
	"sort"
	"strings"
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

type declCounts [7]int

func countDecls(f *File) declCounts {
	return declCounts{len(f.Funcs), len(f.Aliases), len(f.Interfaces), len(f.Classes), len(f.Enums), len(f.Imports), len(f.Stmts)}
}

func newTopItem(f *File, before declCounts, start, end int) *topItem {
	it := &topItem{start: start, end: end}
	after := countDecls(f)
	grew, which := 0, -1
	for i := range after[:6] { // a class also adds its statement
		if after[i] > before[i] {
			grew += after[i] - before[i]
			which = i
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
	tokAt  map[[2]int]int
	// before maps a token index to the comments written right before it.
	before map[int][]Comment
}

func newLibSource(m *Module, text string) (*libSource, error) {
	toks, comms, err := tokenize(text, m.Name)
	if err != nil {
		return nil, err
	}
	s := &libSource{m: m, src: []rune(text), toks: toks, comms: comms, tokAt: map[[2]int]int{}, before: map[int][]Comment{}}
	s.starts = []int{0}
	for i, r := range s.src {
		if r == '\n' {
			s.starts = append(s.starts, i+1)
		}
	}
	for i, t := range toks {
		s.tokAt[[2]int{t.Line, t.Col}] = i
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
	}
	return idx, public
}

// libItem is a top-level declaration of the library, found by name.
type libItem struct {
	src      *libSource
	it       *topItem
	name     string
	exported bool // listed by the entry file's `export`
}

// declGen produces the .d.tsv and the IR.
type declGen struct {
	srcs    []*libSource // library files, dependencies first, the entry last
	items   map[string][]*libItem
	emitted map[*libItem]bool
	queue   []*libItem
	imports []string
	seen    map[string]bool
	decls   []emittedDecl
	ir      []string
	// fieldType is the type the checker inferred for a field written without
	// one.
	fieldType func(*ClassDecl, string) string
	// classes and funcs list what the declarations stub: the keys the
	// linker finds the bytecode by.
	classes []*ClassDecl
	funcs   []*FuncDecl
}

type emittedDecl struct {
	item *libItem
	text string
}

// generate returns the text of the .d.tsv and of the IR for the exports of the
// entry (the last source).
func generateDecls(srcs []*libSource, name string, fieldType func(*ClassDecl, string) string) (g *declGen, decl, ir string, err error) {
	g = &declGen{srcs: srcs, items: map[string][]*libItem{}, emitted: map[*libItem]bool{}, seen: map[string]bool{}, fieldType: fieldType}
	entry := srcs[len(srcs)-1]
	exported := map[string]bool{}
	for _, e := range entry.m.File.Exports {
		switch {
		case e.From != nil:
			return nil, "", "", g.errAt(entry, e.Pos, "re-exports are not supported in a compiled library; export the declaration where it is written")
		case e.Internal:
		case e.Local != e.Export:
			return nil, "", "", g.errAt(entry, e.Pos, "an export renamed with `as` is not supported in a compiled library")
		default:
			exported[e.Local] = true
		}
	}
	if len(entry.m.File.Stars) > 0 {
		return nil, "", "", g.errAt(entry, entry.m.File.Imports[0].Pos, "`export * from` is not supported in a compiled library")
	}
	for _, s := range srcs {
		for _, it := range s.m.File.items {
			n := declNameOf(it.decl)
			if n == "" {
				continue
			}
			li := &libItem{src: s, it: it, name: n, exported: s == entry && exported[n]}
			g.items[n] = append(g.items[n], li)
		}
	}
	if err := g.imports_(); err != nil {
		return nil, "", "", err
	}
	for n := range exported {
		li := g.find(entry, n)
		if li == nil {
			return nil, "", "", g.errAt(entry, Pos{Line: 1, Col: 1}, "export %q is not a function, class, interface, type or enum: a compiled library cannot export a variable (export a function that returns it)", n)
		}
		li.exported = true // `export { Base }` of an imported name exports it too
		g.queue = append(g.queue, li)
	}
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
				if _, isFn := li.it.decl.(*FuncDecl); isFn && !code {
					continue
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
	return [2]int{s.tokAt[[2]int{b.Pos.Line, b.Pos.Col}], s.tokAt[[2]int{b.End.Line, b.End.Col}] + 1}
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
	}
	text := ""
	switch d := it.decl.(type) {
	case *FuncDecl:
		if d.Arrow || d.Body == nil || d.Native != "" {
			return g.errAt(s, d.NamePos, "a function of a compiled library must be declared with `function` and a body (not an arrow constant)")
		}
		body := s.bodyRange(d.Body)
		sig := strings.TrimRight(s.slice(s.tokOff(idx), s.off(d.Body.Pos)), " \t\r\n")
		text = s.doc(it.start) + head + "declare " + sig + ";"
		g.funcs = append(g.funcs, d)
		if len(d.TypeParams) > 0 {
			g.refs(s, [][2]int{{idx, it.end}}, true)
			edits, err := s.renameLocals(d, idx, it.end)
			if err != nil {
				return err
			}
			g.ir = append(g.ir, head+strings.TrimSpace(s.rewrite(s.tokOff(idx), s.itemEnd(it), edits)))
		} else {
			g.refs(s, [][2]int{{idx, body[0]}}, false)
		}
	case *ClassDecl:
		t, err := g.classText(li, d, idx, head)
		if err != nil {
			return err
		}
		text = t
		g.classes = append(g.classes, d)
	case *AliasDecl, *InterfaceDecl, *EnumDecl:
		if i, ok := d.(*InterfaceDecl); ok && i.Trait {
			return g.errAt(s, i.NamePos, "a trait cannot be part of a compiled library yet")
		}
		if e, ok := d.(*EnumDecl); ok {
			for _, m := range e.Members {
				if m.Data {
					return g.errAt(s, m.Pos, "an enum with data cannot be part of a compiled library yet")
				}
			}
		}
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
	written := func(m *ClassMember) bool { return !d.Record || m.Pos != d.NamePos && m.Pos != d.Pos }
	switch {
	case len(d.TypeParams) > 0:
		return "", g.errAt(s, d.NamePos, "a generic class cannot be part of a compiled library yet (export generic functions, or ship the source)")
	case len(d.Decorators) > 0:
		return "", g.errAt(s, d.Decorators[0].Pos, "a decorated class cannot be part of a compiled library yet")
	case implicit && d.Extends != nil:
		return "", g.errAt(s, d.NamePos, "class %s extends another class: write its constructor so the library's declarations can carry it", d.Name)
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
		switch {
		case len(m.Decorators) > 0:
			return "", g.errAt(s, m.Decorators[0].Pos, "a decorated member cannot be part of a compiled library yet")
		case m.Fn == nil && m.Static:
			return "", g.errAt(s, m.NamePos, "a static field cannot be part of a compiled library yet (use a static method)")
		case m.Fn != nil && len(m.Fn.TypeParams) > 0:
			return "", g.errAt(s, m.NamePos, "a generic method cannot be part of a compiled library yet")
		}
		mems = append(mems, libMember{start: s.tokAt[[2]int{m.Pos.Line, m.Pos.Col}], field: m, pos: m.NamePos})
		if m.Fn != nil {
			mems[len(mems)-1].body = m.Fn.Body
		}
	}
	var cut [][2]int
	if !implicit && !d.Record {
		mems = append(mems, libMember{start: s.tokAt[[2]int{d.Ctor.Pos.Line, d.Ctor.Pos.Col}], body: d.Ctor.Body})
	}
	sort.Slice(mems, func(i, j int) bool { return mems[i].start < mems[j].start })
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s%sdeclare %s {\n", s.doc(it.start), head, strings.TrimRight(s.slice(s.tokOff(idx), s.tokOff(open)), " \t\r\n"))
	if implicit && !d.Record {
		sb.WriteString("  constructor();\n")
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
			eq := s.tokAt[[2]int{m.pos.Line, m.pos.Col}]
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
		sb.WriteString("  " + line + "\n")
	}
	sb.WriteString("}")
	g.refs(s, outside(idx, it.end, cut), false)
	return sb.String(), nil
}

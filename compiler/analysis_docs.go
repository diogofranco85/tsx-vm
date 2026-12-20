package compiler

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Documentation for the language server (spec/lsp.md): the `/** */` comment
// of a declaration, its inheritance, signature help and deprecation hints. It
// reads File.Docs and the AST; nothing here is reachable from build or run.

// docIn is the parsed comment of the name at pos in module m.
func docIn(m *Module, pos Pos) *Doc {
	if m == nil || m.File == nil {
		return nil
	}
	if raw, ok := m.File.docs[key(pos)]; ok {
		return ParseDoc(raw)
	}
	return nil
}

// declDoc is the documentation of a declaration: its own comment, or, for a
// class member, the one of the member it overrides or implements.
func (a *Analysis) declDoc(d declInfo) *Doc { return a.declDocN(d, 0) }

func (a *Analysis) declDocN(d declInfo, depth int) *Doc {
	switch d.Kind {
	case "parameter", "module", "namespace", "":
		return nil
	}
	m := d.Mod
	if m == nil {
		m = a.moduleOf(d.Pos)
	}
	member := d.Kind == "method" || d.Kind == "property" || d.Kind == "constructor"
	doc := docIn(m, d.Pos)
	if doc == nil && member {
		doc = a.inheritedDoc(m, d.Pos)
	}
	if doc == nil || depth > 8 {
		return doc
	}
	// {@inheritDoc X} copies what X documents; the guard on depth ends cycles.
	for _, ref := range doc.inherit {
		if ref == "" {
			if member {
				if o := a.inheritedDoc(m, d.Pos); o != nil {
					doc.fillFrom(o)
				}
			}
		} else if td, ok := a.refDecl(m, ref); ok && key(td.Pos) != key(d.Pos) {
			if o := a.declDocN(td, depth+1); o != nil {
				doc.fillFrom(o)
			}
		}
	}
	return doc
}

// refDecl resolves a declaration reference (`Name`, `Class.member`,
// `ns.name`) as seen from module m, like go-to-definition does.
func (a *Analysis) refDecl(m *Module, ref string) (declInfo, bool) {
	parts := strings.Split(ref, ".")
	d, ok := a.resolveName(m, parts[0], 0)
	for _, p := range parts[1:] {
		if !ok {
			break
		}
		d, ok = a.subDecl(d, p)
	}
	return d, ok
}

// subDecl is the member called name of a class, interface, enum or module.
func (a *Analysis) subDecl(d declInfo, name string) (declInfo, bool) {
	switch n := d.Node.(type) {
	case *Module:
		if e := n.exports[name]; e != nil {
			return a.resolveName(e.mod, e.name, 0)
		}
	case *ClassDecl:
		for _, mem := range n.Members {
			if mem.Name == name || mem.Prop == name {
				kind := "property"
				if mem.Fn != nil && mem.Accessor == "" {
					kind = "method"
				}
				return declInfo{Name: name, Kind: kind, Pos: mem.NamePos, Node: mem, Mod: d.Mod}, true
			}
		}
	case *InterfaceDecl:
		for _, p := range n.Props {
			if p.Name == name {
				kind := "property"
				if p.Method {
					kind = "method"
				}
				return declInfo{Name: name, Kind: kind, Pos: p.Pos, Node: p, Mod: d.Mod}, true
			}
		}
	case *EnumDecl:
		for _, em := range n.Members {
			if em.Name == name {
				return declInfo{Name: name, Kind: "enumMember", Pos: em.Pos, Node: em, Mod: d.Mod}, true
			}
		}
	}
	return declInfo{}, false
}

// linkFor resolves `{@link Name}` as seen from module m to the location of
// the declaration: a file URI with #Lline, which an editor makes clickable.
func (a *Analysis) linkFor(m *Module) linkFn {
	return func(ref string) (string, bool) {
		d, ok := a.refDecl(m, ref)
		if !ok {
			return "", false
		}
		p := a.pathOf(fileName(d.Pos.File))
		if p == "" && d.Pos.File == 0 {
			p = a.Path
		}
		if p == "" {
			return "", false
		}
		u := url.URL{Scheme: "file", Path: p}
		return u.String() + "#L" + strconv.Itoa(d.Pos.Line), true
	}
}

// render is the markdown of doc, which belongs to module m.
func (a *Analysis) render(doc *Doc, m *Module) string { return doc.markdown(a.linkFor(m)) }

// inheritedDoc finds the class of m with a member named at pos and looks for
// the member of the same name in its base class and interfaces.
func (a *Analysis) inheritedDoc(m *Module, pos Pos) *Doc {
	if m == nil || m.File == nil {
		return nil
	}
	for _, c := range m.File.Classes {
		for _, mem := range c.Members {
			if key(mem.NamePos) == key(pos) {
				return a.superDoc(m, c, mem.Name, 0)
			}
		}
	}
	return nil
}

func (a *Analysis) superDoc(m *Module, c *ClassDecl, name string, depth int) *Doc {
	if depth > 8 {
		return nil
	}
	supers := append([]*TypeNode{c.Extends}, c.Implements...)
	for _, t := range supers {
		if t == nil {
			continue
		}
		d, ok := a.resolveName(m, baseName(t.Name), 0)
		if !ok {
			continue
		}
		switch n := d.Node.(type) {
		case *ClassDecl:
			for _, mem := range n.Members {
				if mem.Name == name {
					if doc := docIn(d.Mod, mem.NamePos); doc != nil {
						return doc
					}
				}
			}
			if doc := a.superDoc(d.Mod, n, name, depth+1); doc != nil {
				return doc
			}
		case *InterfaceDecl:
			if doc := a.ifaceDoc(d.Mod, n, name, 0); doc != nil {
				return doc
			}
		}
	}
	return nil
}

func (a *Analysis) ifaceDoc(m *Module, i *InterfaceDecl, name string, depth int) *Doc {
	if depth > 8 {
		return nil
	}
	for _, p := range i.Props {
		if p.Name == name {
			if doc := docIn(m, p.Pos); doc != nil {
				return doc
			}
		}
	}
	for _, e := range i.Extends {
		if d, ok := a.resolveName(m, baseName(e.Name), 0); ok {
			if ib, ok := d.Node.(*InterfaceDecl); ok {
				if doc := a.ifaceDoc(d.Mod, ib, name, depth+1); doc != nil {
					return doc
				}
			}
		}
	}
	return nil
}

// docText is the markdown of a declaration's documentation and whether it is
// deprecated.
func (a *Analysis) docText(d declInfo) (string, bool) {
	doc := a.declDoc(d)
	if doc == nil {
		return "", false
	}
	m := d.Mod
	if m == nil {
		m = a.moduleOf(d.Pos)
	}
	return a.render(doc, m), doc.Deprecated
}

// shortSig is a one-line description for a completion item's detail.
func (a *Analysis) shortSig(d declInfo) string {
	s := a.signature(d, false)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s[:i]), "{"))
	}
	return s
}

// --- deprecation hints ---

// Deprecation is a use of a declaration documented with @deprecated.
type Deprecation struct {
	Line, Col, EndCol int
	Message           string
}

// Deprecations lists the uses of deprecated declarations in the document, as
// hints: they are not errors, and nothing but the language server asks for them.
func (a *Analysis) Deprecations() (out []Deprecation) {
	if a.File == nil || a.entry == nil {
		return nil
	}
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	ix := a.index()
	add := func(name string, pos Pos, d declInfo, ok bool) {
		if !ok || key(d.Pos) == key(pos) && d.Mod == a.entry {
			return
		}
		if doc := a.declDoc(d); doc != nil && doc.Deprecated {
			msg := "'" + name + "' is deprecated"
			if doc.DeprecatedText != "" {
				msg += ": " + doc.DeprecatedText
			}
			out = append(out, Deprecation{pos.Line, pos.Col, pos.Col + len([]rune(name)), msg})
		}
	}
	for _, es := range ix.exprs {
		for _, e := range es {
			if id, ok := e.(*Ident); ok {
				d, found := a.identDecl(id)
				add(id.Name, id.Pos, d, found)
			}
		}
	}
	for _, m := range ix.mems {
		d, found := a.memberDecl(m)
		add(m.Name, m.NamePos, d, found)
	}
	return out
}

// --- signature help ---

// SignatureInfo is the signature of the function being called.
type SignatureInfo struct {
	Label  string
	Doc    string // markdown
	Params []ParamInfo
	Active int
}

// ParamInfo is one parameter: its text inside Label and its @param doc.
type ParamInfo struct{ Label, Doc string }

// SignatureHelp describes the call whose argument list holds the cursor at
// line:col of source. The text up to the cursor is closed with the missing
// brackets so that it parses, and the callee is resolved like a hover.
func SignatureHelp(path, source string, line, col int, read ReadFunc, opts BuildOptions) (info SignatureInfo, ok bool) {
	defer func() {
		if recover() != nil {
			info, ok = SignatureInfo{}, false
		}
	}()
	runes := []rune(source)
	off := offsetOf(runes, line, col)
	open, ok := openCall(runes[:off])
	if !ok {
		return info, false
	}
	patched := func(upTo int, closers string) string { return string(runes[:upTo]) + closers }
	a := Analyze(path, patched(off, open.closers)+";", read, opts)
	if a.File == nil {
		a = Analyze(path, patched(open.at+1, open.outer)+";", read, opts)
	}
	if a.File == nil {
		return info, false
	}
	callee, isNew, found := calleeBefore(a.toks, open.line, open.col)
	if !found {
		return info, false
	}
	d, found := a.declAt(callee)
	if !found {
		return info, false
	}
	info, ok = a.signatureOf(d, isNew)
	if !ok {
		return info, false
	}
	info.Active = open.commas
	if n := len(info.Params); n > 0 && info.Active >= n {
		info.Active = n - 1
	}
	return info, true
}

// offsetOf is the rune offset of line:col (1-based, runes).
func offsetOf(r []rune, line, col int) int {
	l, i := 1, 0
	for ; i < len(r) && l < line; i++ {
		if r[i] == '\n' {
			l++
		}
	}
	return min(i+col-1, len(r))
}

type openParen struct {
	at, line, col int
	commas        int
	closers       string // closes everything open at the cursor
	outer         string // closes everything open outside the call
}

// openCall scans text for the innermost unclosed '(' and counts the commas
// directly inside it. Strings and comments are skipped.
func openCall(text []rune) (openParen, bool) {
	type frame struct {
		ch            rune
		at, line, col int
		commas        int
	}
	var st []frame
	line, col := 1, 1
	i := 0
	step := func() { // consume one rune
		if text[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
		i++
	}
	for i < len(text) {
		c := text[i]
		next := func() rune {
			if i+1 < len(text) {
				return text[i+1]
			}
			return 0
		}
		switch {
		case c == '/' && next() == '/':
			for i < len(text) && text[i] != '\n' {
				step()
			}
		case c == '/' && next() == '*':
			step()
			step()
			for i < len(text) && !(text[i] == '*' && next() == '/') {
				step()
			}
			for n := 0; n < 2 && i < len(text); n++ {
				step()
			}
		case c == '"' || c == '\'' || c == '`':
			step()
			for i < len(text) && text[i] != c {
				if text[i] == '\\' && i+1 < len(text) {
					step()
				}
				step()
			}
			if i < len(text) {
				step()
			}
		default:
			switch c {
			case '(', '[', '{':
				st = append(st, frame{c, i, line, col, 0})
			case ')', ']', '}':
				if len(st) > 0 {
					st = st[:len(st)-1]
				}
			case ',':
				if len(st) > 0 {
					st[len(st)-1].commas++
				}
			}
			step()
		}
	}
	closer := map[rune]string{'(': ")", '[': "]", '{': "}"}
	for i := len(st) - 1; i >= 0; i-- {
		if st[i].ch != '(' {
			continue
		}
		var all, outer strings.Builder
		for j := len(st) - 1; j >= 0; j-- {
			all.WriteString(closer[st[j].ch])
			if j < i {
				outer.WriteString(closer[st[j].ch])
			}
		}
		// the call's own ')' closes the outer text too
		o := ")" + outer.String()
		return openParen{at: st[i].at, line: st[i].line, col: st[i].col, commas: st[i].commas,
			closers: all.String(), outer: o}, true
	}
	return openParen{}, false
}

// calleeBefore is the name token of the call whose '(' is at line:col, and
// whether the call is `new`.
func calleeBefore(toks []Token, line, col int) (Token, bool, bool) {
	for i, t := range toks {
		if t.Line == line && t.Col == col && t.Kind == PuncLParen && i > 0 {
			c := toks[i-1]
			if c.Kind != TokIdent {
				return Token{}, false, false
			}
			return c, i > 1 && toks[i-2].Kind == KwNew, true
		}
	}
	return Token{}, false, false
}

func (a *Analysis) signatureOf(d declInfo, isNew bool) (SignatureInfo, bool) {
	var fn *FuncDecl
	prefix := ""
	switch n := d.Node.(type) {
	case *FuncDecl:
		fn = n
	case *ClassMember:
		fn = n.Fn
	case *ClassDecl:
		fn, prefix = n.Ctor, "new "+n.Name
		if fn == nil {
			fn = &FuncDecl{}
		}
	case *VarDecl:
		if f, ok := n.Value.(*FuncLit); ok {
			fn = f.Fn
		}
	case *PropSig:
		return a.propSignature(d, n)
	}
	if fn == nil || isNew != (prefix != "") {
		return SignatureInfo{}, false
	}
	ps, res := a.funcParts(fn)
	name := fn.Name
	if prefix != "" {
		name = prefix
	}
	info := SignatureInfo{}
	label := name + typeParams(fn.TypeParams) + "(" + strings.Join(ps, ", ") + ")"
	if res != "" && prefix == "" {
		label += ": " + res
	}
	doc := a.declDoc(d)
	info.Label = label
	i := 0
	for _, p := range fn.Params {
		if p.Name == "this" {
			continue
		}
		pi := ParamInfo{Label: ps[i]}
		if doc != nil {
			pi.Doc = doc.Param(p.Name)
		}
		info.Params = append(info.Params, pi)
		i++
	}
	if doc != nil {
		info.Doc = a.render(doc, a.docMod(d))
	}
	return info, true
}

// docMod is the module d is declared in.
func (a *Analysis) docMod(d declInfo) *Module {
	if d.Mod != nil {
		return d.Mod
	}
	return a.moduleOf(d.Pos)
}

// propSignature is the signature of a method written in an interface.
func (a *Analysis) propSignature(d declInfo, p *PropSig) (SignatureInfo, bool) {
	if !p.Method || p.Type == nil {
		return SignatureInfo{}, false
	}
	s := p.Type.String() // (a: A, b: B) => R
	head, res, _ := strings.Cut(s, ") => ")
	info := SignatureInfo{Label: p.Name + head + ")"}
	if res != "" {
		info.Label += ": " + res
	}
	doc := a.declDoc(d)
	for _, t := range splitTop(strings.TrimPrefix(head, "(")) {
		pi := ParamInfo{Label: t}
		if doc != nil {
			pi.Doc = doc.Param(strings.TrimLeft(strings.SplitN(t, ":", 2)[0], ".?"))
		}
		info.Params = append(info.Params, pi)
	}
	if doc != nil {
		info.Doc = a.render(doc, a.docMod(d))
	}
	return info, true
}

// splitTop splits s at the commas outside brackets.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range s {
		switch r {
		case '(', '[', '{', '<':
			depth++
		case ')', ']', '}', '>':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if t := strings.TrimSpace(s[start:]); t != "" {
		out = append(out, t)
	}
	return out
}

// --- modules ---

// maxModuleExports bounds the list of exports shown on a module's hover.
const maxModuleExports = 40

// moduleDoc is the hover text of a module: its `@packageDocumentation` and
// its exports, each with its signature.
func (a *Analysis) moduleDoc(m *Module) string {
	var parts []string
	if m.File != nil && m.File.pkgDoc != "" {
		if s := a.render(ParseDoc(m.File.pkgDoc), m); s != "" {
			parts = append(parts, s)
		}
	}
	names := sortedKeys(m.exports)
	var b strings.Builder
	for i, n := range names {
		if i == maxModuleExports {
			b.WriteString("… e mais " + strconv.Itoa(len(names)-i) + "\n")
			break
		}
		e := m.exports[n]
		if d, ok := a.resolveName(e.mod, e.name, 0); ok {
			if sig := a.shortSig(d); sig != "" {
				b.WriteString(sig + "\n")
				continue
			}
		}
		b.WriteString(n + "\n")
	}
	if b.Len() > 0 {
		parts = append(parts, "**Exports**\n```tsv\n"+b.String()+"```")
	}
	return strings.Join(parts, "\n\n")
}

// --- documentation diagnostics ---

// DocDiagnostic is a remark on a documentation comment: a hint, never an error.
type DocDiagnostic struct {
	Line, Col, EndCol int
	Message           string
}

// declNames are the parameters and type parameters a comment may document.
type declNames struct {
	params, typeParams       []string
	hasParams, hasTypeParams bool
}

func typeParamNames(ps []TypeParam) (out []string) {
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

func funcNames(fn *FuncDecl, extra []TypeParam) declNames {
	n := declNames{hasParams: true, hasTypeParams: true, typeParams: typeParamNames(append(append([]TypeParam{}, extra...), fn.TypeParams...))}
	for _, p := range fn.Params {
		if p.Name != "this" {
			n.params = append(n.params, p.Name)
		}
	}
	return n
}

// declNamesAt is what the declaration named at k can document; zero when it
// is not known (nothing is then reported).
func declNamesAt(f *File, k [2]int) declNames {
	for _, fn := range f.Funcs {
		if key(fn.NamePos) == k {
			return funcNames(fn, nil)
		}
	}
	tp := func(ps []TypeParam) declNames { return declNames{hasTypeParams: true, typeParams: typeParamNames(ps)} }
	for _, c := range f.Classes {
		if key(c.NamePos) == k {
			return tp(c.TypeParams)
		}
		if c.Ctor != nil && key(c.Ctor.NamePos) == k {
			return funcNames(c.Ctor, c.TypeParams)
		}
		for _, m := range c.Members {
			if key(m.NamePos) == k && m.Fn != nil {
				return funcNames(m.Fn, c.TypeParams)
			}
		}
	}
	for _, i := range f.Interfaces {
		if key(i.NamePos) == k {
			return tp(i.TypeParams)
		}
	}
	for _, al := range f.Aliases {
		if key(al.NamePos) == k {
			return tp(al.TypeParams)
		}
	}
	return declNames{}
}

// DocDiagnostics checks the documentation comments of the document: a @param
// or @typeParam that names nothing, an unknown tag, a malformed or unresolved
// {@link}. They are hints; nothing but the language server asks for them.
func (a *Analysis) DocDiagnostics() (out []DocDiagnostic) {
	if a.File == nil || a.entry == nil {
		return nil
	}
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	f := a.File
	check := func(raw string, at [2]int, names declNames) {
		for _, it := range lintDoc(raw) {
			col, end := it.Col, it.EndCol
			if it.Row == 0 {
				col, end = col+at[1]-1, end+at[1]-1
			}
			d := DocDiagnostic{Line: at[0] + it.Row, Col: col + 1, EndCol: end + 1}
			switch it.Kind {
			case "param":
				if !names.hasParams || contains(names.params, it.Name) {
					continue
				}
				d.Message = "@param names '" + it.Name + "', which is not a parameter"
			case "typeParam":
				if !names.hasTypeParams || contains(names.typeParams, it.Name) {
					continue
				}
				d.Message = "@typeParam names '" + it.Name + "', which is not a type parameter"
			case "link":
				if _, ok := a.refDecl(a.entry, it.Name); ok {
					continue
				}
				d.Message = "cannot resolve {@link " + it.Name + "}"
			default:
				d.Message = it.Msg
			}
			out = append(out, d)
		}
	}
	keys := make([][2]int, 0, len(f.docs))
	for k := range f.docs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i][0] < keys[j][0] || keys[i][0] == keys[j][0] && keys[i][1] < keys[j][1]
	})
	for _, k := range keys {
		check(f.docs[k], f.docAt[k], declNamesAt(f, k))
	}
	if f.pkgDoc != "" {
		check(f.pkgDoc, f.pkgAt, declNames{})
	}
	return out
}

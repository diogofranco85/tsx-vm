package compiler

// Modules (stage 13): import and export declarations, and the `native`
// declarations only the embedded standard library may write.

// stdNames maps a global the standard library provides to the module that
// declares it. A file that mentions one of these names imports that module
// implicitly, so Map, Set, JSON, Date and process are globals, as in JS.
var stdNames = map[string]string{
	"Map": "collections", "Set": "collections", "$keyEq": "record", "$keyHash": "record",
	"JSON": "json", "JsonValue": "json", "JsonArray": "json", "JsonObject": "json",
	"Date": "date", "process": "process",
	"Intl": "intl", "toLocaleString": "intl", "toLocaleDateString": "intl", "toLocaleTimeString": "intl",
	"localeCompare": "intl", "toLocaleUpperCase": "intl", "toLocaleLowerCase": "intl",
	"Uint8Array": "bytes", "Buffer": "bytes", "TextEncoder": "bytes", "TextDecoder": "bytes",
	"btoa": "bytes", "atob": "bytes", "crypto": "webcrypto",
	"URL": "url", "URLSearchParams": "url",
	"ClassDecorator": "decorators", "MethodDecorator": "decorators", "FieldDecorator": "decorators",
	"ParameterDecorator": "decorators", "MetadataKey": "decorators", "metadataOf": "decorators",
	"ClassHandle": "decorators", "TypeRef": "decorators", "TypeRefKind": "decorators", "ClassMetadata": "decorators",
	"MetadataView": "decorators", "MetadataWriter": "decorators",
	"Result": "result", "Ok": "result", "Err": "result", "unwrapOr": "result",
	"Generator": "iter", "AsyncGenerator": "iter", "IterableIterator": "iter", "AsyncIterableIterator": "iter",
	"Iterator": "iter", "Iterable": "iter", "AsyncIterator": "iter", "AsyncIterable": "iter", "IteratorResult": "iter",
	"iterate": "iter",
	"Seq":     "seq", "AsyncSeq": "seq", "seq": "seq",
	"AbortController": "flow", "AbortSignal": "flow", "AbortError": "flow", "TimeoutError": "flow", "abortable": "flow",
	"sleep": "flow", "Channel": "flow", "ChannelReader": "flow", "ChannelWriter": "flow", "boundedChannel": "flow", "unboundedChannel": "flow", "rendezvousChannel": "flow", "select": "flow", "after": "flow", "Selected": "flow", "Case": "flow",
	"Disposable": "flow", "AsyncDisposable": "flow", "DisposableStack": "flow", "AsyncDisposableStack": "flow",
	"TaskGroup": "flow", "taskGroup": "flow", "supervisedGroup": "flow", "taskGroupHandle": "flow", "withTimeout": "flow", "withTimeoutOrNull": "flow",
	"fetch": "http_core", "serve": "http_core", "Server": "http_core", "Request": "http_core", "Response": "http_core", "Headers": "http_core",
}

// usesStd reports the implicit standard-library modules a token stream
// needs, apart from the Error and async preludes.
func usesStd(toks []Token) map[string]bool {
	var out map[string]bool
	for _, t := range toks {
		if t.Kind == PuncAt {
			if out == nil {
				out = map[string]bool{}
			}
			out["decorators"] = true
		}
		if t.Kind != TokIdent {
			continue
		}
		if mod, ok := stdNames[t.Str]; ok {
			if out == nil {
				out = map[string]bool{}
			}
			out[mod] = true
		}
	}
	return out
}

// atNative recognizes `native "key" function`, the declaration of a host
// function with no body. It exists only in the embedded standard library.
func (p *parser) atNative() bool {
	t := p.peek()
	return p.std && t.Kind == TokIdent && t.Str == "native" && p.ahead(1).Kind == TokString
}

// nativeDecl parses `native "key" [async] function name(...): T;`.
func (p *parser) nativeDecl(out *File) error {
	p.advance() // 'native'
	key := p.advance().Str
	p.native = key
	defer func() { p.native = "" }()
	fn, err := p.funcDecl()
	if err != nil {
		return err
	}
	out.Funcs = append(out.Funcs, fn)
	return nil
}

// moduleRef parses the string path after `from`.
func (p *parser) moduleRef() (*ModuleRef, error) {
	t, err := p.expect(TokString)
	if err != nil {
		return nil, err
	}
	return &ModuleRef{Path: t.Str, Pos: posOf(t)}, nil
}

// bindingName parses an identifier that becomes a binding.
func (p *parser) bindingName() (Token, error) { return p.expect(TokIdent) }

// importDecl parses every form of import:
//
//	import "./a.tsv"
//	import d from "./a.tsv"
//	import { x, y as z, type T } from "./a.tsv"
//	import * as ns from "./a.tsv"
//	import d, { x } from ...   import d, * as ns from ...
//	import type { T } from "./a.tsv"
func (p *parser) importDecl(out *File) error {
	kw := p.advance()
	d := &ImportDecl{Pos: posOf(kw)}
	if t := p.peek(); t.Kind == TokIdent && t.Str == "type" && (p.ahead(1).Kind == PuncLBrace ||
		(p.ahead(1).Kind == TokIdent && p.ahead(2).Kind == TokIdent && p.ahead(2).Str == "from")) {
		p.advance()
		d.TypeOnly = true
	}
	if !p.at(TokString) {
		if p.at(TokIdent) {
			d.Default = p.advance().Str
			if !p.accept(PuncComma) {
				return p.finishImport(out, d)
			}
		}
		switch {
		case p.accept(PuncStar):
			if t := p.peek(); t.Kind != TokIdent || t.Str != "as" {
				return p.errorAt(t, "expected 'as' after '*', found %s", describe(t))
			}
			p.advance()
			name, err := p.bindingName()
			if err != nil {
				return err
			}
			d.Namespace = name.Str
		case p.at(PuncLBrace):
			if err := p.importNames(d); err != nil {
				return err
			}
		default:
			return p.errorAt(p.peek(), "expected an import list, found %s", describe(p.peek()))
		}
		if t := p.peek(); t.Kind != TokIdent || t.Str != "from" {
			return p.errorAt(t, "expected 'from', found %s", describe(t))
		}
		p.advance()
	}
	return p.finishImport(out, d)
}

// finishImport reads `from "tsv:path"` when it was not read yet.
func (p *parser) finishImport(out *File, d *ImportDecl) error {
	if !p.at(TokString) {
		if t := p.peek(); t.Kind == TokIdent && t.Str == "from" {
			p.advance()
		} else {
			return p.errorAt(t, "expected 'from', found %s", describe(t))
		}
	}
	ref, err := p.moduleRef()
	if err != nil {
		return err
	}
	d.Ref = ref
	out.Imports = append(out.Imports, d)
	return p.endStmt()
}

// importNames parses `{ a, b as c, type T }`.
func (p *parser) importNames(d *ImportDecl) error {
	p.advance() // '{'
	for !p.accept(PuncRBrace) {
		spec := ImportSpec{}
		if t := p.peek(); t.Kind == TokIdent && t.Str == "type" && p.ahead(1).Kind == TokIdent &&
			p.ahead(1).Str != "as" {
			p.advance()
			spec.TypeOnly = true
		}
		name, err := p.propName()
		if err != nil {
			return err
		}
		spec.Name, spec.Alias, spec.Pos = name.Str, name.Str, posOf(name)
		if t := p.peek(); t.Kind == TokIdent && t.Str == "as" {
			p.advance()
			alias, err := p.bindingName()
			if err != nil {
				return err
			}
			spec.Alias = alias.Str
		} else if name.Kind != TokIdent {
			return p.errorAt(name, "%s is a keyword; import it with 'as', e.g. '%s as name'", strQuote(name.Str), name.Str)
		}
		d.Names = append(d.Names, spec)
		if !p.accept(PuncComma) && !p.at(PuncRBrace) {
			return p.errorAt(p.peek(), "expected ',' or '}' in the import list, found %s", describe(p.peek()))
		}
	}
	return nil
}

// atInternal recognizes the contextual modifier of `export internal ...`.
func (p *parser) atInternal() bool {
	t, next := p.peek(), p.ahead(1)
	if t.Kind != TokIdent || t.Str != "internal" {
		return false
	}
	switch next.Kind {
	case KwFunction, KwClass, KwConst, KwLet, KwAsync, KwInterface, KwEnum:
		return true
	case TokIdent:
		return next.Str == "abstract" || next.Str == "final" || next.Str == "type" || next.Str == "native"
	}
	return false
}

// exportDecl parses `export ...`.
func (p *parser) exportDecl(out *File) error {
	kw := p.advance()
	switch {
	case p.at(KwDefault):
		return p.exportDefault(out)
	case p.at(PuncLBrace) || (p.at(TokIdent) && p.peek().Str == "type" && p.ahead(1).Kind == PuncLBrace):
		p.accept(TokIdent)
		return p.exportList(out)
	case p.at(PuncStar):
		p.advance()
		if t := p.peek(); t.Kind == TokIdent && t.Str == "as" {
			return p.errorAt(t, "'export * as name' is not supported; list the names: export { a, b } from \"./y\"")
		}
		if t := p.peek(); t.Kind != TokIdent || t.Str != "from" {
			return p.errorAt(t, "expected 'from', found %s", describe(t))
		}
		p.advance()
		ref, err := p.moduleRef()
		if err != nil {
			return err
		}
		out.Stars = append(out.Stars, ref)
		out.Imports = append(out.Imports, &ImportDecl{Ref: ref, Pos: posOf(kw)})
		return p.endStmt()
	}
	internal := false
	if p.atInternal() {
		p.advance()
		internal = true
	}
	counts := [6]int{len(out.Funcs), len(out.Aliases), len(out.Interfaces), len(out.Classes), len(out.Enums), len(out.Stmts)}
	if p.at(KwImport) || p.at(KwExport) {
		return p.errorAt(p.peek(), "expected a declaration after 'export', found %s", describe(p.peek()))
	}
	if err := p.topDecl(out); err != nil {
		return err
	}
	var names []ExportSpec
	add := func(name string, pos Pos) {
		names = append(names, ExportSpec{Local: name, Export: name, Pos: pos, Internal: internal})
	}
	for _, fn := range out.Funcs[counts[0]:] {
		add(fn.Name, fn.NamePos)
	}
	for _, a := range out.Aliases[counts[1]:] {
		add(a.Name, a.NamePos)
	}
	for _, d := range out.Interfaces[counts[2]:] {
		add(d.Name, d.NamePos)
	}
	for _, d := range out.Classes[counts[3]:] {
		add(d.Name, d.NamePos)
	}
	for _, d := range out.Enums[counts[4]:] {
		add(d.Name, d.NamePos)
	}
	for _, s := range out.Stmts[counts[5]:] {
		if v, ok := s.(*VarDecl); ok && !isHidden(v.Name) {
			add(v.Name, v.NamePos)
		}
	}
	if len(names) == 0 {
		return p.errorAt(kw, "this statement cannot be exported; export a function, class, interface, type, enum, const or let")
	}
	out.Exports = append(out.Exports, names...)
	return nil
}

// exportDefault parses `export default <declaration or expression>`.
func (p *parser) exportDefault(out *File) error {
	p.advance() // 'default'
	if p.decl && p.atDeclare() {
		p.advance()
	}
	counts := [4]int{len(out.Funcs), len(out.Interfaces), len(out.Classes), len(out.Stmts)}
	spec := func(name string, pos Pos) {
		out.Exports = append(out.Exports, ExportSpec{Local: name, Export: "default", Pos: pos})
	}
	switch {
	case p.at(KwFunction) || p.atAsyncFunction():
		p.nameAnonymous(KwFunction)
		if err := p.topDecl(out); err != nil {
			return err
		}
		fn := out.Funcs[counts[0]]
		spec(fn.Name, fn.NamePos)
	case p.atClass():
		p.nameAnonymous(KwClass)
		if err := p.topDecl(out); err != nil {
			return err
		}
		d := out.Classes[counts[2]]
		spec(d.Name, d.NamePos)
	case p.at(KwInterface):
		if err := p.topDecl(out); err != nil {
			return err
		}
		d := out.Interfaces[counts[1]]
		spec(d.Name, d.NamePos)
	default:
		start := p.peek()
		value, err := p.expression()
		if err != nil {
			return err
		}
		nameLiteral(value, "default")
		out.Stmts = append(out.Stmts, &VarDecl{Pos: posOf(start), Name: "default", NamePos: posOf(start), Value: value, IsConst: true})
		spec("default", posOf(start))
		return p.endStmt()
	}
	return nil
}

// nameAnonymous gives `export default function () {}` and `export default
// class {}` the name "default", by inserting a name token after the keyword.
func (p *parser) nameAnonymous(kw TokenKind) {
	i := p.i
	for p.toks[i].Kind != kw {
		i++
	}
	next := p.toks[i+1]
	anonymous := false
	switch kw {
	case KwFunction:
		anonymous = next.Kind == PuncLParen || next.Kind == PuncLt
	case KwClass:
		anonymous = next.Kind == PuncLBrace || next.Kind == KwExtends || (next.Kind == TokIdent && next.Str == "implements")
	}
	if !anonymous {
		return
	}
	name := Token{Kind: TokIdent, Text: "default", Str: "default", Line: p.toks[i].Line, Col: p.toks[i].Col, File: p.toks[i].File}
	p.toks = append(p.toks[:i+1], append([]Token{name}, p.toks[i+1:]...)...)
}

// exportList parses `{ a, b as c }` with an optional `from "tsv:path"`.
func (p *parser) exportList(out *File) error {
	open := p.advance() // '{'
	var specs []ExportSpec
	for !p.accept(PuncRBrace) {
		if p.at(TokEOF) {
			return p.errorAt(open, "unterminated export list, missing '}'")
		}
		name, err := p.propName()
		if err != nil {
			return err
		}
		spec := ExportSpec{Local: name.Str, Export: name.Str, Pos: posOf(name)}
		if t := p.peek(); t.Kind == TokIdent && t.Str == "as" {
			p.advance()
			alias, err := p.propName()
			if err != nil {
				return err
			}
			spec.Export = alias.Str
		}
		specs = append(specs, spec)
		if !p.accept(PuncComma) && !p.at(PuncRBrace) {
			return p.errorAt(p.peek(), "expected ',' or '}' in the export list, found %s", describe(p.peek()))
		}
	}
	if t := p.peek(); t.Kind == TokIdent && t.Str == "from" {
		p.advance()
		ref, err := p.moduleRef()
		if err != nil {
			return err
		}
		for i := range specs {
			specs[i].From = ref
		}
		out.Imports = append(out.Imports, &ImportDecl{Ref: ref, Pos: posOf(open)})
	}
	out.Exports = append(out.Exports, specs...)
	return p.endStmt()
}

// DeclSuffix ends the name of a declaration file, the text form of a compiled
// library's exports (spec/types.md section 13).
const DeclSuffix = ".d.tsv"

// atDeclare is the `declare` that may precede a declaration of a .d.tsv.
func (p *parser) atDeclare() bool {
	t := p.peek()
	return t.Kind == TokIdent && t.Str == "declare" && p.ahead(1).Kind != PuncLParen && p.ahead(1).Kind != PuncAssign
}

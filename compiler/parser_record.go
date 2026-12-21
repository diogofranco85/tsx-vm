package compiler

import "strings"

// Records (stage 46, spec/types.md section 25): `record Point(x: number,
// y: number) implements I { methods }` is a final class whose members the
// parser writes as tokens and parses like any class, so nothing later needs
// to know how a record is built. Only the checker looks at ClassDecl.Record:
// for the error messages, JSON/TDBC, and the value equality of Map and Set.
//
//	record class Point<T> implements I {
//	  constructor(readonly x: T, readonly y: number) {}
//	  equals(o: Point<T>): boolean { return $rsame<T>(this.x, o.x) && ... }
//	  hashCode(): number { let h = 17; h = (h * 31 + $rhash<T>(this.x)) % 2147483647; ...; return h }
//	  toString(): string { return recText(this) }
//	  copy(x: T = $this, y: number = $this): Point<T> { return new Point<T>(x, y) }
//	  ...the methods written in the body...
//	}
//
// `$this` as a default means "the same field of the receiver": the checker
// fills it at the call (padOptional), so `p.copy(y: 5)` keeps `p.x` and a
// field that is null can be set to null on purpose.

// atRecord recognizes `record Name(` and `record Name<` at the top level.
func (p *parser) atRecord() bool {
	t, n, a := p.peek(), p.ahead(1), p.ahead(2)
	return t.Kind == TokIdent && t.Str == "record" && n.Kind == TokIdent && n.Line == t.Line &&
		(a.Kind == PuncLParen || a.Kind == PuncLt)
}

// recField is one field of a record header.
type recField struct {
	name Token
	typ  []Token
	// decs are the decorators written before the component; decToks their
	// tokens, copied in front of the constructor parameter.
	decs    []*Decorator
	decToks []Token
}

func (p *parser) recordDecl(out *File) error {
	kw := p.advance()
	classDecs := p.decs
	p.decs = nil
	name := p.advance()
	var tps []TypeParam
	var tpToks []Token
	if p.at(PuncLt) {
		s := p.i
		var err error
		if tps, err = p.typeParams(); err != nil {
			return err
		}
		tpToks = p.toks[s:p.i]
	}
	if _, err := p.expect(PuncLParen); err != nil {
		return err
	}
	var fields []recField
	for !p.at(PuncRParen) {
		f, err := p.recordField(fields)
		if err != nil {
			return err
		}
		fields = append(fields, f)
		if !p.accept(PuncComma) {
			break
		}
	}
	if _, err := p.expect(PuncRParen); err != nil {
		return err
	}
	var implToks []Token
	if t := p.peek(); t.Kind == TokIdent && t.Str == "implements" {
		p.advance()
		s := p.i
		if _, err := p.typeRefs(); err != nil {
			return err
		}
		implToks = p.toks[s:p.i]
	}
	if p.at(KwExtends) {
		return p.errorAt(p.peek(), "a record cannot extend a class; it can implement interfaces")
	}
	var body []Token
	have := map[string]bool{}
	if p.at(PuncLBrace) {
		open := p.advance()
		tmp := &ClassDecl{Pos: posOf(kw), Name: name.Str}
		s := p.i
		for !p.accept(PuncRBrace) {
			if p.at(TokEOF) {
				return newError(p.file, open.Line, open.Col, "unterminated record body, missing '}'")
			}
			if p.accept(PuncSemi) {
				continue
			}
			if err := p.classMember(tmp); err != nil {
				return err
			}
		}
		body = p.toks[s : p.i-1]
		if tmp.Ctor != nil {
			return newError(p.file, tmp.Ctor.Pos.Line, tmp.Ctor.Pos.Col, "a record has no constructor: its fields are the header parameters")
		}
		for _, m := range tmp.Members {
			if m.Fn == nil && !m.Static {
				return newError(p.file, m.Pos.Line, m.Pos.Col, "a record declares its fields in the header, not in the body")
			}
			have[m.Name] = true
		}
		if have["copy"] {
			return newError(p.file, tmp.Members[0].Pos.Line, tmp.Members[0].Pos.Col, "a record cannot declare 'copy': it is generated")
		}
	}

	toks := p.recordTokens(kw, name, tpToks, tps, fields, implToks, body, have)
	sub := &parser{file: p.file, toks: toks, std: p.std, decl: p.decl}
	sub.decs = classDecs
	d, err := sub.classDecl()
	if err != nil {
		return err
	}
	// The record's own parameters are its fields: their decorators are field
	// decorators (spec/types.md section 14).
	if d.Ctor != nil {
		for i := range d.Ctor.Params {
			d.Ctor.Params[i].RecordField = true
		}
	}
	if err := p.noGenericDecorators(d); err != nil {
		return err
	}
	out.Classes = append(out.Classes, d)
	if out.UsesStd == nil {
		out.UsesStd = map[string]bool{}
	}
	out.UsesStd["record"], out.UsesErrors = true, true
	if len(d.TypeParams) > 0 {
		d.Toks = toks
		return nil
	}
	out.Stmts = append(out.Stmts, &ClassStmt{Decl: d})
	return nil
}

// recordField parses `name: Type [= literal]`.
func (p *parser) recordField(prev []recField) (recField, error) {
	var f recField
	if p.at(PuncAt) {
		s := p.i
		decs, err := p.decorators()
		if err != nil {
			return f, err
		}
		f.decs, f.decToks = decs, p.toks[s:p.i]
	}
	name, err := p.expect(TokIdent)
	if err != nil {
		return f, err
	}
	f.name = name
	switch name.Str {
	case "equals", "hashCode", "toString", "copy", "constructor":
		return f, p.errorAt(name, "a record field cannot be called %s: the record generates a member with that name", strQuote(name.Str))
	}
	for _, o := range prev {
		if o.name.Str == name.Str {
			return f, p.errorAt(name, "duplicate field %s in record", strQuote(name.Str))
		}
	}
	if p.at(PuncQuestion) {
		return f, p.errorAt(p.peek(), "a record field cannot be optional ('?'); write 'T | null'")
	}
	if !p.at(PuncColon) {
		return f, p.errorAt(p.peek(), "the record field %s needs a type: '%s: Type'", strQuote(name.Str), name.Str)
	}
	p.advance()
	s := p.i
	node, err := p.typeAnnotation()
	if err != nil {
		return f, err
	}
	f.typ = append([]Token{}, p.toks[s:p.i]...)
	if node.Elem != nil && !node.Readonly {
		// Immutability is shallow, but the array a record holds is not for
		// the record's users to change.
		f.typ = append([]Token{{Kind: TokIdent, Text: "readonly", Str: "readonly", Line: name.Line, Col: name.Col, File: name.File}}, f.typ...)
	}
	return f, nil
}

// recordTokens writes the class of a record.
func (p *parser) recordTokens(kw, name Token, tpToks []Token, tps []TypeParam, fields []recField, impl, body []Token, have map[string]bool) []Token {
	var out []Token
	text := func(src string) {
		toks, _ := Tokenize(src, p.file)
		for _, t := range toks[:len(toks)-1] {
			t.Line, t.Col, t.File, t.NewlineBefore = name.Line, name.Col, name.File, false
			out = append(out, t)
		}
	}
	raw := func(ts []Token) { out = append(out, ts...) }
	self := name.Str
	if len(tps) > 0 {
		names := make([]string, len(tps))
		for i, tp := range tps {
			names[i] = tp.Name
		}
		self += "<" + strings.Join(names, ", ") + ">"
	}
	out = append(out, kw)
	text("class")
	out = append(out, name)
	raw(tpToks)
	if impl != nil {
		text("implements")
		raw(impl)
	}
	text("{ constructor(")
	for i, f := range fields {
		if i > 0 {
			text(",")
		}
		raw(f.decToks)
		text("readonly")
		out = append(out, f.name)
		text(":")
		raw(f.typ)
	}
	text(") {}")
	each := func(sep string, one func(f recField), empty string) {
		if len(fields) == 0 {
			text(empty)
		}
		for i, f := range fields {
			if i > 0 {
				text(sep)
			}
			one(f)
		}
	}
	if !have["equals"] {
		text("equals(o: " + self + "): boolean { return")
		each("&&", func(f recField) {
			text("$rsame<")
			raw(f.typ)
			text(">(this." + f.name.Str + ", o." + f.name.Str + ")")
		}, "true")
		text("}")
	}
	if !have["hashCode"] {
		text("hashCode(): number { let h = 17;")
		for _, f := range fields {
			text("h = (h * 31 + $rhash<")
			raw(f.typ)
			text(">(this." + f.name.Str + ")) % 2147483647;")
		}
		text("return h }")
	}
	if !have["toString"] {
		text("toString(): string { return recText(this) }")
	}
	text("copy(")
	each(",", func(f recField) {
		out = append(out, f.name)
		text(":")
		raw(f.typ)
		text("= $this")
	}, "")
	text("): " + self + " { return new " + self + "(")
	each(",", func(f recField) { out = append(out, f.name) }, "")
	text(") }")
	raw(body)
	text("}")
	last := out[len(out)-1]
	for i := 0; i < 3; i++ {
		out = append(out, Token{Kind: TokEOF, Line: last.Line, Col: last.Col, File: last.File})
	}
	return out
}

package compiler

// Traits, `impl` blocks and extension methods (stage 20); see
// spec/types.md section 12 for why each has the syntax it has.

// atTrait recognizes `trait Name {` and `trait Name<`.
func (p *parser) atTrait() bool {
	t := p.peek()
	return t.Kind == TokIdent && t.Str == "trait" && p.ahead(1).Kind == TokIdent &&
		(p.ahead(2).Kind == PuncLBrace || p.ahead(2).Kind == PuncLt)
}

// atImpl recognizes `impl Trait for Class {`.
func (p *parser) atImpl() bool {
	t := p.peek()
	if t.Kind != TokIdent || t.Str != "impl" || p.ahead(1).Kind != TokIdent {
		return false
	}
	for i := 2; i < 8; i++ {
		switch k := p.ahead(i); {
		case k.Kind == TokIdent && k.Str == "for" || k.Kind == KwFor:
			return p.ahead(i+1).Kind == TokIdent && p.ahead(i+2).Kind == PuncLBrace
		case k.Kind != PuncDot && k.Kind != TokIdent:
			return false
		}
	}
	return false
}

// atExtension recognizes `extension Type {`.
func (p *parser) atExtension() bool {
	t := p.peek()
	if t.Kind != TokIdent || t.Str != "extension" {
		return false
	}
	n := p.ahead(1)
	if n.Kind == PuncLt {
		return true // extension<T> Type { ... }
	}
	if n.Kind != TokIdent && !typeKeywords[n.Kind] {
		return false
	}
	after := p.ahead(2)
	return after.Kind == PuncLBrace || (after.Kind == PuncLBracket && p.ahead(3).Kind == PuncRBracket)
}

// traitDecl parses `trait Name { name(params): T; name(params): T { body } }`.
// Both kinds are members of the interface; the ones with a body are also
// kept as tokens for the classes that implement the trait.
func (p *parser) traitDecl() (*InterfaceDecl, error) {
	kw := p.advance()
	name := p.advance()
	d := &InterfaceDecl{Pos: posOf(kw), Name: name.Str, NamePos: posOf(name), Trait: true}
	if p.at(PuncLt) {
		return nil, p.errorAt(p.peek(), "a trait cannot be generic yet; declare an interface for generic contracts")
	}
	p.advance() // '{'
	for !p.accept(PuncRBrace) {
		if p.at(TokEOF) {
			return nil, p.errorAt(p.peek(), "unterminated trait body, missing '}'")
		}
		start := p.i
		mname, err := p.propName()
		if err != nil {
			return nil, err
		}
		if !p.at(PuncLParen) {
			return nil, p.errorAt(p.peek(), "a trait has only methods; expected '(' after %s, found %s", strQuote(mname.Str), describe(p.peek()))
		}
		open := p.advance()
		p.restOK = true
		params, err := p.params(true)
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(PuncColon); err != nil {
			return nil, err
		}
		result, err := p.typeAnnotation()
		if err != nil {
			return nil, err
		}
		fnType := &TypeNode{Pos: posOf(open), IsFunc: true, Result: result}
		for _, prm := range params {
			fnType.Params = append(fnType.Params, prm.Type)
			fnType.Rest = prm.Rest
		}
		d.Props = append(d.Props, &PropSig{Pos: posOf(mname), Name: mname.Str, Type: fnType, Method: true})
		if p.at(PuncLBrace) {
			if _, err := p.block(); err != nil {
				return nil, err
			}
			d.Defaults = append(d.Defaults, &TraitDefault{Name: mname.Str, Toks: p.capture(start)})
			continue
		}
		if !p.accept(PuncSemi) && !p.accept(PuncComma) && !p.at(PuncRBrace) && !p.peek().NewlineBefore {
			return nil, p.errorAt(p.peek(), "expected ';' or '}' after a trait method, found %s", describe(p.peek()))
		}
	}
	return d, nil
}

// implDecl parses `impl Trait for Class { methods }`.
func (p *parser) implDecl() (*ImplDecl, error) {
	kw := p.advance()
	name, err := p.expect(TokIdent)
	if err != nil {
		return nil, err
	}
	p.i--
	d := &ImplDecl{Pos: posOf(kw), Trait: &TypeNode{Pos: posOf(name), Name: p.qualifiedName()}}
	p.advance() // 'for'
	class := p.advance()
	d.Class = class.Str
	p.advance() // '{'
	tmp := &ClassDecl{}
	for !p.accept(PuncRBrace) {
		if p.at(TokEOF) {
			return nil, p.errorAt(p.peek(), "unterminated impl body, missing '}'")
		}
		if p.accept(PuncSemi) {
			continue
		}
		if err := p.classMember(tmp); err != nil {
			return nil, err
		}
	}
	if tmp.Ctor != nil {
		return nil, newError(p.file, tmp.Ctor.Pos.Line, tmp.Ctor.Pos.Col, "an impl block cannot declare a constructor")
	}
	for _, m := range tmp.Members {
		if m.Fn == nil {
			return nil, newError(p.file, m.Pos.Line, m.Pos.Col, "an impl block holds methods only, not fields")
		}
	}
	d.Members = tmp.Members
	return d, nil
}

// extensionDecl parses `extension T { name(params): R { body } }`. Each
// method becomes the top-level function `ext$T$name(this$: T, params)`, and
// `this` in its body is that first parameter.
func (p *parser) extensionDecl() (*ExtDecl, error) {
	kw := p.advance()
	var tps []TypeParam
	tpStart := p.i
	if p.at(PuncLt) {
		var err error
		if tps, err = p.typeParams(); err != nil {
			return nil, err
		}
	}
	tpToks := p.toks[tpStart:p.i]
	targetStart := p.i
	target, err := p.typeAnnotation()
	if err != nil {
		return nil, err
	}
	targetToks := p.toks[targetStart:p.i]
	d := &ExtDecl{Pos: posOf(kw), Target: target, TypeParams: tps}
	open, err := p.expect(PuncLBrace)
	if err != nil {
		return nil, err
	}
	// `this` is an ordinary parameter in the lowered function.
	depth := 0
	for i := p.i; i < len(p.toks); i++ {
		switch p.toks[i].Kind {
		case PuncLBrace:
			depth++
		case PuncRBrace:
			if depth == 0 {
				i = len(p.toks)
				break
			}
			depth--
		case KwThis:
			p.toks[i].Kind, p.toks[i].Str = TokIdent, extThis
		}
	}
	for !p.accept(PuncRBrace) {
		if p.at(TokEOF) {
			return nil, newError(p.file, open.Line, open.Col, "unterminated extension body, missing '}'")
		}
		async := p.accept(KwAsync)
		name, err := p.propName()
		if err != nil {
			return nil, err
		}
		if p.at(PuncLt) {
			return nil, p.errorAt(p.peek(), "an extension method cannot be generic yet")
		}
		if _, err := p.expect(PuncLParen); err != nil {
			return nil, err
		}
		bodyStart := p.i
		params, err := p.params(true)
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(PuncColon); err != nil {
			return nil, err
		}
		result, err := p.typeAnnotation()
		if err != nil {
			return nil, err
		}
		if !p.at(PuncLBrace) {
			return nil, p.errorAt(p.peek(), "expected '{' to open the method body, found %s", describe(p.peek()))
		}
		if len(tps) > 0 {
			// Rewritten as `function name<T>(this$: Target, params...)`, which
			// is monomorphized like any generic function.
			if _, err := p.block(); err != nil {
				return nil, err
			}
			fn, err := p.genericExtMethod(d, name, async, tpToks, targetToks, bodyStart)
			if err != nil {
				return nil, err
			}
			d.Funcs = append(d.Funcs, fn)
			continue
		}
		fn := &FuncDecl{Pos: posOf(name), Name: extName(target, name.Str), NamePos: posOf(name), Result: result, Async: async,
			Params: append([]Param{{Pos: posOf(name), Name: extThis, Type: target}}, params...)}
		if fn.Body, err = p.block(); err != nil {
			return nil, err
		}
		bindParams(fn)
		d.Funcs = append(d.Funcs, fn)
	}
	return d, nil
}

// extThis is the receiver parameter of an extension method.
const extThis = "this$"

// extName is the name of the function an extension method lowers to.
func extName(target *TypeNode, method string) string {
	return "ext$" + target.String() + "$" + method
}

// genericExtMethod builds the function of a method of `extension<T> Target`
// from the tokens p just read (they start at bodyStart, after the `(`), by
// writing `function name<T>(this$: Target, ...rest` and parsing that.
func (p *parser) genericExtMethod(d *ExtDecl, name Token, async bool, tpToks, targetToks []Token, bodyStart int) (*FuncDecl, error) {
	at := func(kind TokenKind, text string) Token {
		return Token{Kind: kind, Text: text, Str: text, Line: name.Line, Col: name.Col, File: name.File}
	}
	var toks []Token
	if async {
		toks = append(toks, at(KwAsync, "async"))
	}
	fname := extName(d.Target, name.Str)
	toks = append(toks, at(KwFunction, "function"), at(TokIdent, fname))
	toks = append(toks, tpToks...)
	toks = append(toks, at(PuncLParen, "("), at(TokIdent, extThis), at(PuncColon, ":"))
	toks = append(toks, targetToks...)
	rest := p.toks[bodyStart:p.i]
	if len(rest) > 0 && rest[0].Kind != PuncRParen {
		toks = append(toks, at(PuncComma, ","))
	}
	toks = append(toks, rest...)
	last := toks[len(toks)-1]
	for i := 0; i < 3; i++ {
		toks = append(toks, Token{Kind: TokEOF, Line: last.Line, Col: last.Col, File: last.File})
	}
	sub := &parser{file: p.file, toks: toks, std: p.std, decl: p.decl}
	return sub.funcDecl()
}

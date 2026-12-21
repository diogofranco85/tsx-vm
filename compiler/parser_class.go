package compiler

import "strings"

// Classes, interfaces, object types and object literals (stage 9b).

// atModifier reports a contextual modifier keyword that a name follows, so
// `private x` is a modifier but a member called `private` is not.
func (p *parser) atModifier(words ...string) bool {
	t, next := p.peek(), p.ahead(1)
	if t.Kind != TokIdent || next.Kind != TokIdent && next.Kind != PuncLBracket && next.Kind != PuncStar && !isNameToken(next) {
		return false
	}
	for _, w := range words {
		if t.Str == w {
			return true
		}
	}
	return false
}

// isNameToken reports a token usable as a property name: an identifier or
// any keyword, as in TypeScript (`o.new`, `{ class: 1 }`).
func isNameToken(t Token) bool {
	if t.Kind == TokIdent {
		return true
	}
	_, isKw := kindNames[t.Kind]
	return isKw && t.Kind >= KwLet && t.Kind <= KwInstanceof
}

// propName consumes a property name.
func (p *parser) propName() (Token, error) {
	t := p.peek()
	if isNameToken(t) {
		p.advance()
		if t.Kind != TokIdent {
			t.Str = t.Text
		}
		return t, nil
	}
	return Token{}, p.errorAt(t, "expected a property name, found %s", describe(t))
}

// atClass recognizes `class`, `abstract class` and `final class`.
func (p *parser) atClass() bool {
	t := p.peek()
	if t.Kind == KwClass {
		return true
	}
	i := p.i
	for p.toks[i].Kind == TokIdent && (p.toks[i].Str == "abstract" || p.toks[i].Str == "final") && i < p.i+2 {
		i++
	}
	return i > p.i && p.toks[i].Kind == KwClass
}

// typeRefs parses `A, B, C` after `extends` or `implements`.
func (p *parser) typeRefs() ([]*TypeNode, error) {
	var out []*TypeNode
	for {
		name, err := p.expect(TokIdent)
		if err != nil {
			return nil, err
		}
		p.i--
		ref := &TypeNode{Pos: posOf(name), Name: p.qualifiedName()}
		if p.at(PuncLt) {
			if ref.Args, err = p.typeArgList(); err != nil {
				return nil, err
			}
		}
		out = append(out, ref)
		if !p.accept(PuncComma) {
			return out, nil
		}
	}
}

func (p *parser) interfaceDecl() (*InterfaceDecl, error) {
	kw := p.advance()
	name, err := p.expect(TokIdent)
	if err != nil {
		return nil, err
	}
	d := &InterfaceDecl{Pos: posOf(kw), Name: name.Str, NamePos: posOf(name)}
	if p.at(PuncLt) {
		if d.TypeParams, err = p.typeParams(); err != nil {
			return nil, err
		}
	}
	if p.accept(KwExtends) {
		if d.Extends, err = p.typeRefs(); err != nil {
			return nil, err
		}
	}
	if !p.at(PuncLBrace) {
		return nil, p.errorAt(p.peek(), "expected '{' to open the interface body, found %s", describe(p.peek()))
	}
	d.Props, err = p.typeMembers()
	return d, err
}

// typeMembers parses `{ member; member }`: `[readonly] name[?]: T` or
// `name(params): T`, separated by ';', ',' or a line break.
func (p *parser) typeMembers() ([]*PropSig, error) {
	p.advance() // '{'
	saved := p.noDefaults
	p.noDefaults = true
	defer func() { p.noDefaults = saved }()
	var out []*PropSig
	for !p.accept(PuncRBrace) {
		sig := &PropSig{}
		if p.atModifier("readonly") {
			p.advance()
			sig.Readonly = true
		}
		accessor := ""
		if p.atModifier("get", "set") && p.ahead(2).Kind == PuncLParen {
			accessor = p.advance().Str
			if sig.Readonly {
				return nil, p.errorAt(p.peek(), "an accessor cannot be 'readonly'")
			}
		}
		name, err := p.keyName()
		if err != nil {
			return nil, err
		}
		sig.Pos, sig.Name = posOf(name), name.Str
		if accessor != "" {
			if err := p.accessorSig(sig, accessor, name, &out); err != nil {
				return nil, err
			}
			if !p.accept(PuncSemi) && !p.accept(PuncComma) && !p.at(PuncRBrace) && !p.peek().NewlineBefore {
				return nil, p.errorAt(p.peek(), "expected ';' or '}' after a member, found %s", describe(p.peek()))
			}
			continue
		}
		if p.at(PuncLParen) {
			if sig.Readonly {
				return nil, p.errorAt(name, "a method cannot be 'readonly'")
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
			sig.Type, sig.Method = fnType, true
		} else {
			sig.Optional = p.accept(PuncQuestion)
			if _, err := p.expect(PuncColon); err != nil {
				return nil, err
			}
			if sig.Type, err = p.typeAnnotation(); err != nil {
				return nil, err
			}
			if sig.Type.isVoid() {
				return nil, p.errorAt(name, "property %s cannot have type 'void'", strQuote(name.Str))
			}
		}
		out = append(out, sig)
		if !p.accept(PuncSemi) && !p.accept(PuncComma) && !p.at(PuncRBrace) && !p.peek().NewlineBefore {
			return nil, p.errorAt(p.peek(), "expected ';' or '}' after a member, found %s", describe(p.peek()))
		}
	}
	return out, nil
}

// accessorSig parses `get x(): T` and `set x(v: T)` in an interface or an
// object type. They describe a property: a getter alone is readonly, and a
// getter with its setter is a plain property. A class that satisfies one with
// a getter is refused by the checker (spec/decisions.md).
func (p *parser) accessorSig(sig *PropSig, accessor string, name Token, out *[]*PropSig) error {
	p.advance() // '('
	params, err := p.params(true)
	if err != nil {
		return err
	}
	var typ *TypeNode
	if accessor == "get" {
		if len(params) != 0 {
			return p.errorAt(name, "a getter takes no parameters")
		}
		if _, err := p.expect(PuncColon); err != nil {
			return err
		}
		if typ, err = p.typeAnnotation(); err != nil {
			return err
		}
	} else {
		if len(params) != 1 || params[0].Type == nil {
			return p.errorAt(name, "a setter takes exactly one typed parameter")
		}
		typ = params[0].Type
		if p.accept(PuncColon) {
			if r, err := p.typeAnnotation(); err != nil || !r.isVoid() {
				return p.errorAt(name, "a setter returns nothing; remove the return type or use 'void'")
			}
		}
	}
	for _, prev := range *out {
		if prev.Name != name.Str {
			continue
		}
		if !prev.Accessor || prev.Method || prev.Type.String() != typ.String() {
			return p.errorAt(name, "member %s is already declared", strQuote(name.Str))
		}
		if accessor == "get" && prev.HasGet || accessor == "set" && prev.HasSet {
			return p.errorAt(name, "member %s is already declared", strQuote(name.Str))
		}
		prev.Readonly = false
		prev.HasGet, prev.HasSet = true, true
		return nil
	}
	*out = append(*out, &PropSig{Pos: sig.Pos, Name: sig.Name, Type: typ, Readonly: accessor == "get",
		Accessor: true, HasGet: accessor == "get", HasSet: accessor == "set"})
	return nil
}

func (p *parser) classDecl() (*ClassDecl, error) {
	d := &ClassDecl{Pos: posOf(p.peek()), Decorators: p.decs}
	if p.decl {
		d.Linked = p.file
	}
	p.decs = nil
	if t := p.peek(); t.Kind == TokIdent && t.Str == "record" {
		// The tokens parser_record.go writes: `record class Name ...`.
		p.advance()
		d.Record, d.Final = true, true
	} else if p.peek().Kind == TokIdent {
		d.Abstract = p.advance().Str == "abstract"
		d.Final = !d.Abstract
		if t := p.peek(); t.Kind == TokIdent && (t.Str == "abstract" || t.Str == "final") {
			return nil, p.errorAt(t, "a class cannot be both 'abstract' and 'final'")
		}
	}
	p.advance() // 'class'
	name, err := p.expect(TokIdent)
	if err != nil {
		return nil, err
	}
	d.Name, d.NamePos = name.Str, posOf(name)
	if p.at(PuncLt) {
		if d.TypeParams, err = p.typeParams(); err != nil {
			return nil, err
		}
	}
	if p.accept(KwExtends) {
		base, err := p.expect(TokIdent)
		if err != nil {
			return nil, err
		}
		p.i--
		d.Extends = &TypeNode{Pos: posOf(base), Name: p.qualifiedName()}
		if p.at(PuncLt) {
			if d.Extends.Args, err = p.typeArgList(); err != nil {
				return nil, err
			}
		}
	}
	if t := p.peek(); t.Kind == TokIdent && t.Str == "implements" {
		p.advance()
		if d.Implements, err = p.typeRefs(); err != nil {
			return nil, err
		}
	}
	if _, err := p.expect(PuncLBrace); err != nil {
		return nil, err
	}
	for !p.accept(PuncRBrace) {
		if p.at(TokEOF) {
			return nil, p.errorAt(p.peek(), "unterminated class body, missing '}'")
		}
		if p.accept(PuncSemi) {
			continue
		}
		if err := p.classMember(d); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// classMember parses one field, method or constructor into d.
func (p *parser) classMember(d *ClassDecl) error {
	decs, err := p.decorators()
	if err != nil {
		return err
	}
	start, startIdx := p.peek(), p.i
	m := &ClassMember{Pos: posOf(start), Decorators: decs}
	seen := map[string]bool{}
	for p.atModifier("static", "public", "private", "protected", "abstract", "readonly", "override", "final", "get", "set") {
		t := p.advance()
		if seen[t.Str] {
			return p.errorAt(t, "'%s' modifier already seen", t.Str)
		}
		seen[t.Str] = true
		switch t.Str {
		case "static":
			m.Static = true
		case "abstract":
			m.Abstract = true
		case "readonly":
			m.Readonly = true
		case "override":
			m.Override = true
		case "final":
			m.Final = true
		case "get", "set":
			if m.Accessor != "" {
				return p.errorAt(t, "an accessor cannot be both 'get' and 'set'")
			}
			m.Accessor = t.Str
		case "public":
		default:
			m.Access = t.Str
		}
	}
	if p.at(KwAsync) && (isNameToken(p.ahead(1)) || p.ahead(1).Kind == PuncStar) && p.ahead(1).Kind != PuncLParen {
		p.advance()
		m.Async = true
	}
	if p.at(PuncStar) {
		p.advance()
		m.Gen = true
	}
	name, err := p.methodName()
	if err != nil {
		return err
	}
	m.Name, m.NamePos = name.Str, posOf(name)
	if m.Accessor == "" && (strings.HasPrefix(m.Name, "get$") || strings.HasPrefix(m.Name, "set$")) {
		return p.errorAt(name, "names starting with 'get$' or 'set$' are reserved for getters and setters")
	}

	if m.Async && !(p.at(PuncLt) || p.at(PuncLParen)) {
		return p.errorAt(name, "only a method can be 'async'")
	}
	if name.Kind == TokIdent && name.Str == "constructor" && p.at(PuncLParen) {
		if m.Static || m.Abstract || m.Readonly || m.Override || m.Final || m.Async || m.Accessor != "" {
			return p.errorAt(start, "a constructor takes no modifiers other than public, private or protected")
		}
		if len(decs) > 0 {
			return newError(p.file, decs[0].Pos.Line, decs[0].Pos.Col, "a constructor cannot be decorated; decorate its parameters or the class")
		}
		if d.Ctor != nil {
			return p.errorAt(name, "a class may have only one constructor")
		}
		p.advance()
		p.methodParams, p.restOK = true, true
		params, err := p.paramList(true, true)
		p.methodParams = false
		if err != nil {
			return err
		}
		ctor := &FuncDecl{Pos: posOf(name), Name: "constructor", NamePos: posOf(name), Params: params,
			Result: &TypeNode{Pos: posOf(name), Name: "void"}, Method: true, Access: m.Access}
		if p.decl && !p.at(PuncLBrace) {
			if _, err := p.externBody(ctor); err != nil {
				return err
			}
		} else if !p.at(PuncLBrace) {
			return p.errorAt(p.peek(), "expected '{' to open the constructor body, found %s", describe(p.peek()))
		} else if ctor.Body, err = p.block(); err != nil {
			return err
		}
		bindParams(ctor)
		d.Ctor = ctor
		return nil
	}

	if p.at(PuncLt) || p.at(PuncLParen) {
		return p.method(d, m, name, startIdx)
	}
	if m.Accessor != "" {
		return p.errorAt(p.peek(), "expected '(' after the name of a %s, found %s", m.Accessor+"ter", describe(p.peek()))
	}
	if m.Abstract || m.Override || m.Final {
		return p.errorAt(start, "a field cannot be 'abstract', 'override' or 'final'")
	}
	m.Optional = p.accept(PuncQuestion)
	if p.accept(PuncColon) {
		if m.Type, err = p.typeAnnotation(); err != nil {
			return err
		}
		if m.Type.isVoid() {
			return p.errorAt(name, "field %s cannot have type 'void'", strQuote(name.Str))
		}
	}
	if p.accept(PuncAssign) {
		if m.Value, err = p.expression(); err != nil {
			return err
		}
		nameLiteral(m.Value, m.Name)
	}
	if m.Type == nil && m.Value == nil {
		return p.errorAt(name, "field %s needs a type annotation or an initializer", strQuote(name.Str))
	}
	d.Members = append(d.Members, m)
	return p.endStmt()
}

// method parses `name(params): T { body }`, or `name(params): T;` when
// abstract.
func (p *parser) method(d *ClassDecl, m *ClassMember, name Token, startIdx int) error {
	if m.Accessor != "" {
		if err := p.accessorHead(m, name); err != nil {
			return err
		}
		m.Prop, name.Str = name.Str, m.Accessor+"$"+name.Str
		m.Name = name.Str
	}
	if m.Readonly {
		return p.errorAt(name, "a method cannot be 'readonly'")
	}
	if m.Abstract && m.Final {
		return p.errorAt(name, "an abstract method cannot be 'final'")
	}
	if m.Abstract && m.Async {
		return p.errorAt(name, "an abstract method cannot be 'async'; declare it with a Promise return type")
	}
	if m.Static && (m.Override || m.Final) {
		return p.errorAt(name, "a static method cannot be 'override' or 'final'")
	}
	var tparams []TypeParam
	if p.at(PuncLt) {
		var err error
		if tparams, err = p.typeParams(); err != nil {
			return err
		}
		if m.Abstract {
			return p.errorAt(name, "an abstract method cannot be generic")
		}
	}
	if _, err := p.expect(PuncLParen); err != nil {
		return err
	}
	p.methodParams, p.restOK = true, true
	params, err := p.params(true)
	p.methodParams = false
	if err != nil {
		return err
	}
	if m.Accessor != "" {
		if err := p.accessorParams(m, name, params); err != nil {
			return err
		}
	}
	var result *TypeNode
	if m.Accessor == "set" && !p.at(PuncColon) {
		result = &TypeNode{Pos: posOf(name), Name: "void"}
	} else {
		if _, err := p.expect(PuncColon); err != nil {
			return err
		}
		if result, err = p.typeAnnotation(); err != nil {
			return err
		}
		if m.Accessor == "set" && !result.isVoid() {
			return p.errorAt(name, "a setter returns nothing; remove the return type or use 'void'")
		}
		if m.Accessor == "get" && result.isVoid() {
			return p.errorAt(name, "a getter must return a value")
		}
	}
	fn := &FuncDecl{Pos: posOf(name), Name: name.Str, NamePos: posOf(name), Params: params, Result: result,
		Method: !m.Static, TypeParams: tparams, Async: m.Async, Gen: m.Gen}
	if m.Abstract {
		if p.at(PuncLBrace) {
			return p.errorAt(name, "abstract method %s cannot have a body", strQuote(name.Str))
		}
		if err := p.endStmt(); err != nil {
			return err
		}
	} else if p.decl && !p.at(PuncLBrace) {
		if _, err := p.externBody(fn); err != nil {
			return err
		}
	} else {
		if !p.at(PuncLBrace) {
			return p.errorAt(p.peek(), "expected '{' to open the method body, found %s", describe(p.peek()))
		}
		if fn.Body, err = p.block(); err != nil {
			return err
		}
		bindParams(fn)
	}
	m.Fn = fn
	if len(tparams) > 0 || (m.Static && len(d.TypeParams) > 0) {
		m.Toks = p.capture(startIdx)
	}
	d.Members = append(d.Members, m)
	return nil
}

// accessorHead rejects what a getter or setter cannot be.
func (p *parser) accessorHead(m *ClassMember, name Token) error {
	switch {
	case m.Async || m.Gen:
		return p.errorAt(name, "a %s cannot be 'async' or a generator", m.Accessor+"ter")
	case p.at(PuncLt):
		return p.errorAt(name, "a %s cannot be generic", m.Accessor+"ter")
	case m.Readonly:
		return p.errorAt(name, "an accessor cannot be 'readonly'; leave out the setter instead")
	case len(m.Decorators) > 0:
		return newError(p.file, m.Decorators[0].Pos.Line, m.Decorators[0].Pos.Col,
			"decorators on getters and setters are not supported; decorate a field or a method")
	case m.Static && (m.Override || m.Final):
		return p.errorAt(name, "a static accessor cannot be 'override' or 'final'")
	}
	return nil
}

// accessorParams checks the parameter list of a getter (none) or a setter
// (exactly one, plain).
func (p *parser) accessorParams(m *ClassMember, name Token, params []Param) error {
	switch {
	case m.Accessor == "get" && len(params) != 0:
		return p.errorAt(name, "a getter takes no parameters")
	case m.Accessor == "set" && len(params) != 1:
		return p.errorAt(name, "a setter takes exactly one parameter")
	case m.Accessor == "set" && (params[0].Optional || params[0].Default != nil || params[0].Rest || len(params[0].Decorators) > 0):
		return p.errorAt(name, "the parameter of a setter cannot be optional, have a default, be a rest parameter or be decorated")
	}
	return nil
}

// newExpr parses `new C(args)`.
func (p *parser) newExpr() (Expr, error) {
	kw := p.advance()
	name, err := p.expect(TokIdent)
	if err != nil {
		return nil, err
	}
	p.i--
	class := p.qualifiedName()
	var targs []*TypeNode
	if p.at(PuncLt) {
		if targs, err = p.typeArgList(); err != nil {
			return nil, err
		}
	}
	if !p.at(PuncLParen) {
		return nil, p.errorAt(p.peek(), "expected '(' after 'new %s', found %s", class, describe(p.peek()))
	}
	p.advance()
	args, names, namePos, err := p.argList()
	if err != nil {
		return nil, err
	}
	return &NewExpr{Pos: posOf(kw), Class: class, ClassPos: posOf(name), Args: args, TypeArgs: targs,
		Names: names, NamePos: namePos}, nil
}

// keyName consumes a property name in a literal or a type: a name, or a
// string literal (`{ "a b": 1 }`).
func (p *parser) keyName() (Token, error) {
	if p.at(TokString) {
		return p.advance(), nil
	}
	return p.propName()
}

// objectLit parses `{ a: 1, b, }`.
func (p *parser) objectLit() (Expr, error) {
	open := p.advance()
	lit := &ObjectLit{Pos: posOf(open)}
	for !p.accept(PuncRBrace) {
		if p.at(TokEOF) {
			return nil, newError(p.file, open.Line, open.Col, "unterminated object literal, missing '}'")
		}
		if p.at(PuncEllipsis) {
			dots := p.advance()
			e, err := p.expression()
			if err != nil {
				return nil, err
			}
			lit.Props = append(lit.Props, ObjProp{NamePos: posOf(dots), Value: e, Spread: true})
			if !p.accept(PuncComma) && !p.at(PuncRBrace) {
				return nil, p.errorAt(p.peek(), "expected ',' or '}' in the object literal, found %s", describe(p.peek()))
			}
			continue
		}
		name, err := p.keyName()
		if err != nil {
			return nil, err
		}
		prop := ObjProp{Name: name.Str, NamePos: posOf(name)}
		switch {
		case p.accept(PuncColon):
			if prop.Value, err = p.expression(); err != nil {
				return nil, err
			}
			nameLiteral(prop.Value, prop.Name)
		case p.at(PuncLParen):
			return nil, p.errorAt(p.peek(), "methods in object literals are not supported; use an arrow function property")
		case name.Kind == TokIdent:
			prop.Value = &Ident{Pos: posOf(name), Name: name.Str}
		default:
			return nil, p.errorAt(p.peek(), "expected ':' after property %s, found %s", strQuote(name.Str), describe(p.peek()))
		}
		lit.Props = append(lit.Props, prop)
		if !p.accept(PuncComma) && !p.at(PuncRBrace) {
			return nil, p.errorAt(p.peek(), "expected ',' or '}' in the object literal, found %s", describe(p.peek()))
		}
	}
	return lit, nil
}

// atEnum recognizes `enum` and `const enum`.
func (p *parser) atEnum() bool {
	return p.at(KwEnum) || (p.at(KwConst) && p.ahead(1).Kind == KwEnum)
}

// enumDecl parses `[const] enum Name { A, B = expr, }`.
func (p *parser) enumDecl() (*EnumDecl, error) {
	start := p.peek()
	d := &EnumDecl{Pos: posOf(start), Const: p.accept(KwConst)}
	p.advance() // 'enum'
	name, err := p.expect(TokIdent)
	if err != nil {
		return nil, err
	}
	d.Name, d.NamePos = name.Str, posOf(name)
	if _, err := p.expect(PuncLBrace); err != nil {
		return nil, err
	}
	for !p.at(PuncRBrace) {
		t := p.peek()
		var mname Token
		if t.Kind == TokString {
			mname = p.advance()
		} else if mname, err = p.propName(); err != nil {
			return nil, err
		}
		m := &EnumMember{Pos: posOf(mname), Name: mname.Str}
		if p.at(PuncLParen) {
			p.advance()
			if m.Fields, err = p.params(true); err != nil {
				return nil, err
			}
			m.Data = true
		} else if p.accept(PuncAssign) {
			if m.Value, err = p.assignment(); err != nil {
				return nil, err
			}
		}
		d.Members = append(d.Members, m)
		if !p.accept(PuncComma) {
			break
		}
	}
	if _, err := p.expect(PuncRBrace); err != nil {
		return nil, err
	}
	return d, nil
}

// switchStmt parses `switch (e) { case x: ... default: ... }`. A default
// must come last, so that a clause's position says where it falls through.
func (p *parser) switchStmt() (Stmt, error) {
	kw := p.advance()
	disc, err := p.parenExpr()
	if err != nil {
		return nil, err
	}
	open, err := p.expect(PuncLBrace)
	if err != nil {
		return nil, err
	}
	sw := &Switch{Pos: posOf(kw), Disc: disc}
	for !p.accept(PuncRBrace) {
		t := p.peek()
		c := &Case{Pos: posOf(t)}
		switch t.Kind {
		case KwCase:
			p.advance()
			if c.Test, err = p.expression(); err != nil {
				return nil, err
			}
		case KwDefault:
			p.advance()
		case TokEOF:
			return nil, p.errorAt(open, "unterminated switch, missing %s", strQuote("}"))
		default:
			return nil, p.errorAt(t, "expected 'case' or 'default', found %s", describe(t))
		}
		if n := len(sw.Cases); n > 0 && sw.Cases[n-1].Test == nil {
			return nil, p.errorAt(t, "'default' must be the last clause of a switch")
		}
		if _, err := p.expect(PuncColon); err != nil {
			return nil, err
		}
		for !p.at(KwCase) && !p.at(KwDefault) && !p.at(PuncRBrace) && !p.at(TokEOF) {
			s, err := p.statement()
			if err != nil {
				return nil, err
			}
			c.Body = append(c.Body, p.take(s)...)
		}
		sw.Cases = append(sw.Cases, c)
	}
	return sw, nil
}

// qualifiedName consumes `a` or `ns.a.b`, a name that may go through a module
// namespace (`import * as ns`), and returns it joined with dots.
func (p *parser) qualifiedName() string {
	name := p.advance().Str
	for p.at(PuncDot) && p.ahead(1).Kind == TokIdent {
		p.advance()
		name += "." + p.advance().Str
	}
	return name
}

// decorators parses `@a @b(x) @c<T>(x) @ns.c` into the decorators in source order.
func (p *parser) decorators() ([]*Decorator, error) {
	var out []*Decorator
	for p.at(PuncAt) {
		at := p.advance()
		name, err := p.expect(TokIdent)
		if err != nil {
			return nil, err
		}
		d := &Decorator{Pos: posOf(at), Text: name.Str}
		var e Expr = &Ident{Pos: posOf(name), Name: name.Str}
		for p.at(PuncDot) && p.ahead(1).Kind == TokIdent {
			dot, member := p.advance(), p.advance()
			d.Text += "." + member.Str
			e = &Member{Pos: posOf(dot), Object: e, Name: member.Str, NamePos: posOf(member)}
		}
		var targs []*TypeNode
		if p.at(PuncLt) && p.atTypeArgs() {
			var err error
			if targs, err = p.typeArgList(); err != nil {
				return nil, err
			}
		}
		if p.at(PuncLParen) {
			open := p.advance()
			args, err := p.list(PuncRParen)
			if err != nil {
				return nil, err
			}
			e = &Call{Pos: posOf(open), Callee: e, Args: args, TypeArgs: targs}
		}
		d.Expr = e
		out = append(out, d)
	}
	return out, nil
}

// decoratedDecl parses the declaration that follows decorators at the top
// level. Only a class may be decorated, with `@d export class` and `export
// @d class` both accepted, as in TypeScript.
func (p *parser) decoratedDecl(out *File) error {
	first := p.peek()
	decs, err := p.decorators()
	if err != nil {
		return err
	}
	p.decs = append(p.decs, decs...)
	switch {
	case p.at(KwExport):
		return p.exportDecl(out)
	case p.atClass(), p.atRecord():
		return p.topDecl(out)
	}
	if p.at(TokEOF) {
		p.decs = nil
		return p.errorAt(p.peek(), "expected a class after the decorator %s, found end of file", strQuote("@"+decs[len(decs)-1].Text))
	}
	what := "a declaration"
	switch t := p.peek(); {
	case t.Kind == KwFunction || p.atAsyncFunction():
		what = "a function"
	case t.Kind == KwInterface:
		what = "an interface"
	case t.Kind == KwLet || t.Kind == KwConst:
		what = "a variable"
	case p.atAlias():
		what = "a type alias"
	case p.atEnum():
		what = "an enum"
	}
	p.decs = nil
	return p.errorAt(first, "a decorator cannot be placed on %s; only a class, a method, a field or a parameter can be decorated", what)
}

// noGenericDecorators refuses decorators anywhere in a generic class: each
// instance would run them again, and what they register is per class.
func (p *parser) noGenericDecorators(d *ClassDecl) error {
	if len(d.TypeParams) == 0 {
		return nil
	}
	refuse := func(decs []*Decorator) error {
		if len(decs) > 0 {
			return newError(p.file, decs[0].Pos.Line, decs[0].Pos.Col,
				"a decorator cannot be placed in the generic class %q; decorate a non-generic subclass instead", d.Name)
		}
		return nil
	}
	if err := refuse(d.Decorators); err != nil {
		return err
	}
	fns := []*FuncDecl{d.Ctor}
	for _, m := range d.Members {
		if err := refuse(m.Decorators); err != nil {
			return err
		}
		fns = append(fns, m.Fn)
	}
	for _, fn := range fns {
		if fn == nil {
			continue
		}
		for _, prm := range fn.Params {
			if err := refuse(prm.Decorators); err != nil {
				return err
			}
		}
	}
	return nil
}

// overloadable are the operators a class may define, by the method name
// `operator <op>` (spec/types.md section 12): arithmetic and ordering only.
var overloadable = map[TokenKind]bool{
	PuncPlus: true, PuncMinus: true, PuncStar: true, PuncSlash: true, PuncPercent: true,
	PuncLt: true, PuncLe: true, PuncGt: true, PuncGe: true,
}

// methodName consumes a member name: a property name, or `operator +` for an
// operator method, whose name is then "operator+".
func (p *parser) methodName() (Token, error) {
	t := p.peek()
	if t.Kind == TokIdent && t.Str == "operator" && p.ahead(1).Kind != PuncLParen && p.ahead(1).Kind != PuncColon &&
		p.ahead(1).Kind != PuncAssign && p.ahead(1).Kind != PuncSemi && (p.ahead(1).Kind != PuncLt || p.ahead(2).Kind == PuncLParen) {
		p.advance()
		op := p.advance()
		switch {
		case op.Kind == PuncStrictEq || op.Kind == PuncStrictNe:
			return Token{}, p.errorAt(op, "operator '%s' cannot be overloaded: '===' is always identity", op.Text)
		case !overloadable[op.Kind]:
			return Token{}, p.errorAt(op, "operator %s cannot be overloaded; only + - * / %% < <= > >= can", strQuote(op.Text))
		}
		t.Str = "operator" + op.Text
		return t, nil
	}
	return p.propName()
}

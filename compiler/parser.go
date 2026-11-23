package compiler

// Binding powers for infix operators, from loosest to tightest, matching the
// production order in spec/grammar.ebnf. Assignment is handled separately
// because it is right-associative and needs an lvalue.
var precedence = map[TokenKind]int{
	PuncNullish: 1,
	PuncOr:      2,
	PuncAnd:     3,

	PuncStrictEq: 4,
	PuncStrictNe: 4,

	PuncLt: 5,
	PuncLe: 5,
	PuncGt: 5,
	PuncGe: 5,

	PuncPlus:  6,
	PuncMinus: 6,

	PuncStar:    7,
	PuncSlash:   7,
	PuncPercent: 7,

	PuncStarStar: 8, // right-associative, see binary
}

// compound maps each compound assignment to the binary operator it applies.
var compound = map[TokenKind]TokenKind{
	PuncPlusAssign: PuncPlus, PuncMinusAssign: PuncMinus,
	PuncStarAssign: PuncStar, PuncSlashAssign: PuncSlash,
	PuncPercentAssign: PuncPercent, PuncStarStarAssign: PuncStarStar,
	PuncAndAssign: PuncAnd, PuncOrAssign: PuncOr, PuncNullishAssign: PuncNullish,
}

type parser struct {
	file string
	toks []Token
	i    int
}

// Parse builds the AST for a source file. It reports the first syntax error it
// finds; there is no error recovery in the MVP.
func Parse(source, file string) (*File, error) {
	toks, err := Tokenize(source, file)
	if err != nil {
		return nil, err
	}
	p := &parser{file: file, toks: toks}

	out := &File{Name: file}
	for !p.at(TokEOF) {
		switch {
		case p.at(KwFunction):
			fn, err := p.funcDecl()
			if err != nil {
				return nil, err
			}
			out.Funcs = append(out.Funcs, fn)
		case p.atAlias():
			a, err := p.aliasDecl()
			if err != nil {
				return nil, err
			}
			out.Aliases = append(out.Aliases, a)
		default:
			s, err := p.statement()
			if err != nil {
				return nil, err
			}
			out.Stmts = append(out.Stmts, s)
		}
	}
	return out, nil
}

// atAlias recognizes `type Name`. `type` stays a contextual keyword, as in
// TypeScript, so `type = 1` still assigns to a variable called type.
func (p *parser) atAlias() bool {
	t, next := p.peek(), p.toks[p.i+1]
	return t.Kind == TokIdent && t.Str == "type" && (next.Kind == TokIdent || typeKeywords[next.Kind])
}

func (p *parser) aliasDecl() (*AliasDecl, error) {
	kw := p.advance()
	name := p.advance()
	if _, err := p.expect(PuncAssign); err != nil {
		return nil, err
	}
	ty, err := p.typeAnnotation()
	if err != nil {
		return nil, err
	}
	if ty.isVoid() {
		return nil, p.errorAt(name, "type %s cannot be 'void'; void is only a return type", strQuote(name.Text))
	}
	// A keyword name (`type number = ...`) reaches the checker, which explains
	// that built-in types cannot be redeclared.
	return &AliasDecl{Pos: posOf(kw), Name: name.Text, NamePos: posOf(name), Type: ty}, p.endStmt()
}

// --- token helpers ---

func (p *parser) peek() Token { return p.toks[p.i] }

func (p *parser) at(k TokenKind) bool { return p.toks[p.i].Kind == k }

func (p *parser) advance() Token {
	t := p.toks[p.i]
	if t.Kind != TokEOF {
		p.i++
	}
	return t
}

// accept consumes the token when it matches, reporting whether it did.
func (p *parser) accept(k TokenKind) bool {
	if p.at(k) {
		p.advance()
		return true
	}
	return false
}

func (p *parser) errorAt(t Token, format string, args ...any) *Error {
	return newError(p.file, t.Line, t.Col, format, args...)
}

// describe names the current token the way a diagnostic should refer to it.
func describe(t Token) string {
	switch t.Kind {
	case TokEOF:
		return "end of file"
	case TokIdent:
		return "identifier " + strQuote(t.Str)
	case TokNumber, TokString, TokBigInt:
		return t.Kind.String() + " " + t.Text
	default:
		return strQuote(t.Text)
	}
}

func strQuote(s string) string { return "'" + s + "'" }

// expect consumes a token of kind k or reports what was found instead.
func (p *parser) expect(k TokenKind) (Token, error) {
	if p.at(k) {
		return p.advance(), nil
	}
	t := p.peek()
	return Token{}, p.errorAt(t, "expected %s, found %s", strQuote(k.String()), describe(t))
}

// endStmt consumes a statement's ';', or accepts its omission where
// semicolon insertion allows it: before a line break, a '}' or end of file.
func (p *parser) endStmt() error {
	if p.accept(PuncSemi) || p.canOmitSemi() {
		return nil
	}
	_, err := p.expect(PuncSemi)
	return err
}

func (p *parser) canOmitSemi() bool {
	t := p.peek()
	return t.NewlineBefore || t.Kind == PuncRBrace || t.Kind == TokEOF
}

// --- declarations ---

func (p *parser) funcDecl() (*FuncDecl, error) {
	kw := p.advance() // 'function'

	name, err := p.expect(TokIdent)
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(PuncLParen); err != nil {
		return nil, err
	}

	var params []Param
	if !p.at(PuncRParen) {
		for {
			pname, err := p.expect(TokIdent)
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(PuncColon); err != nil {
				return nil, err
			}
			ptype, err := p.typeAnnotation()
			if err != nil {
				return nil, err
			}
			if ptype.isVoid() {
				return nil, p.errorAt(pname, "parameter %s cannot have type 'void'", strQuote(pname.Str))
			}
			params = append(params, Param{Pos: posOf(pname), Name: pname.Str, Type: ptype})
			if !p.accept(PuncComma) {
				break
			}
		}
	}
	if _, err := p.expect(PuncRParen); err != nil {
		return nil, err
	}

	// The return type is mandatory: inferring it would require whole-function
	// analysis before the checker runs.
	if _, err := p.expect(PuncColon); err != nil {
		return nil, err
	}
	result, err := p.typeAnnotation()
	if err != nil {
		return nil, err
	}

	if !p.at(PuncLBrace) {
		t := p.peek()
		return nil, p.errorAt(t, "expected %s to open the function body, found %s",
			strQuote("{"), describe(t))
	}
	body, err := p.block()
	if err != nil {
		return nil, err
	}

	return &FuncDecl{
		Pos: posOf(kw), Name: name.Str, NamePos: posOf(name),
		Params: params, Result: result, Body: body,
	}, nil
}

// typeKeywords are the built-in type names that the lexer makes keywords.
var typeKeywords = map[TokenKind]bool{
	KwNumber: true, KwI32: true, KwI64: true, KwBoolean: true,
	KwString: true, KwNull: true, KwVoid: true,
}

// typeAnnotation parses `Name { "|" Name }`. Names are resolved by the
// checker, since an alias may be declared after its first use.
func (p *parser) typeAnnotation() (*TypeNode, error) {
	node := &TypeNode{Pos: posOf(p.peek())}
	for {
		t := p.peek()
		switch {
		case typeKeywords[t.Kind]:
			node.Names = append(node.Names, TypeName{Pos: posOf(t), Name: t.Text})
		case t.Kind == TokIdent:
			node.Names = append(node.Names, TypeName{Pos: posOf(t), Name: t.Str})
		default:
			return nil, p.errorAt(t, "expected a type, found %s", describe(t))
		}
		p.advance()
		if !p.accept(PuncPipe) {
			return node, nil
		}
	}
}

// --- statements ---

func (p *parser) block() (*Block, error) {
	open, err := p.expect(PuncLBrace)
	if err != nil {
		return nil, err
	}
	b := &Block{Pos: posOf(open)}
	for !p.at(PuncRBrace) {
		if p.at(TokEOF) {
			return nil, newError(p.file, open.Line, open.Col, "unterminated block, missing %s", strQuote("}"))
		}
		s, err := p.statement()
		if err != nil {
			return nil, err
		}
		b.Stmts = append(b.Stmts, s)
	}
	p.advance() // '}'
	return b, nil
}

func (p *parser) statement() (Stmt, error) {
	switch p.peek().Kind {
	case KwLet, KwConst:
		d, err := p.varDecl()
		if err != nil {
			return nil, err
		}
		return d, p.endStmt()
	case PuncLBrace:
		return p.block()
	case KwIf:
		return p.ifStmt()
	case KwWhile:
		return p.whileStmt()
	case KwFor:
		return p.forStmt()
	case KwReturn:
		return p.returnStmt()
	case KwBreak:
		t := p.advance()
		return &Break{Pos: posOf(t)}, p.endStmt()
	case KwContinue:
		t := p.advance()
		return &Continue{Pos: posOf(t)}, p.endStmt()
	case KwFunction:
		t := p.peek()
		return nil, p.errorAt(t, "nested functions are not supported; declare %s at top level", strQuote("function"))
	default:
		if p.atAlias() {
			return nil, p.errorAt(p.peek(), "type aliases must be declared at top level")
		}
		return p.exprStmt()
	}
}

// varDecl parses a declaration without its terminating semicolon, so the `for`
// initializer can reuse it.
func (p *parser) varDecl() (*VarDecl, error) {
	kw := p.advance() // 'let' or 'const'
	name, err := p.expect(TokIdent)
	if err != nil {
		return nil, err
	}

	var declared *TypeNode
	if p.accept(PuncColon) {
		ty, err := p.typeAnnotation()
		if err != nil {
			return nil, err
		}
		if ty.isVoid() {
			return nil, p.errorAt(name, "variable %s cannot have type 'void'", strQuote(name.Str))
		}
		declared = ty
	}

	// An initializer is mandatory: without it there is no type to infer and no
	// defined value, and the language has no `undefined`.
	if !p.at(PuncAssign) {
		t := p.peek()
		return nil, p.errorAt(t, "%s %s must be initialized with %s, found %s",
			strQuote(kw.Text), strQuote(name.Str), strQuote("="), describe(t))
	}
	p.advance()

	value, err := p.expression()
	if err != nil {
		return nil, err
	}
	return &VarDecl{
		Pos: posOf(kw), Name: name.Str, NamePos: posOf(name),
		Declared: declared, Value: value, IsConst: kw.Kind == KwConst,
	}, nil
}

func (p *parser) ifStmt() (Stmt, error) {
	kw := p.advance()
	cond, err := p.parenExpr()
	if err != nil {
		return nil, err
	}
	then, err := p.statement()
	if err != nil {
		return nil, err
	}
	// `else` binds to the nearest `if`: this returns before any outer if can
	// consume the token.
	var elseStmt Stmt
	if p.accept(KwElse) {
		elseStmt, err = p.statement()
		if err != nil {
			return nil, err
		}
	}
	return &If{Pos: posOf(kw), Cond: cond, Then: then, Else: elseStmt}, nil
}

func (p *parser) whileStmt() (Stmt, error) {
	kw := p.advance()
	cond, err := p.parenExpr()
	if err != nil {
		return nil, err
	}
	body, err := p.statement()
	if err != nil {
		return nil, err
	}
	return &While{Pos: posOf(kw), Cond: cond, Body: body}, nil
}

func (p *parser) forStmt() (Stmt, error) {
	kw := p.advance()
	if _, err := p.expect(PuncLParen); err != nil {
		return nil, err
	}

	f := &For{Pos: posOf(kw)}

	if !p.at(PuncSemi) {
		switch p.peek().Kind {
		case KwLet, KwConst:
			d, err := p.varDecl()
			if err != nil {
				return nil, err
			}
			f.Init = d
		default:
			t := p.peek()
			e, err := p.expression()
			if err != nil {
				return nil, err
			}
			f.Init = &ExprStmt{Pos: posOf(t), Expr: e}
		}
	}
	if _, err := p.expect(PuncSemi); err != nil {
		return nil, err
	}

	if !p.at(PuncSemi) {
		cond, err := p.expression()
		if err != nil {
			return nil, err
		}
		f.Cond = cond
	}
	if _, err := p.expect(PuncSemi); err != nil {
		return nil, err
	}

	if !p.at(PuncRParen) {
		post, err := p.expression()
		if err != nil {
			return nil, err
		}
		f.Post = post
	}
	if _, err := p.expect(PuncRParen); err != nil {
		return nil, err
	}

	body, err := p.statement()
	if err != nil {
		return nil, err
	}
	f.Body = body
	return f, nil
}

func (p *parser) returnStmt() (Stmt, error) {
	kw := p.advance()
	r := &Return{Pos: posOf(kw)}
	// A line break after `return` ends the statement, as in JavaScript.
	if !p.at(PuncSemi) && !p.canOmitSemi() {
		v, err := p.expression()
		if err != nil {
			return nil, err
		}
		r.Value = v
	}
	return r, p.endStmt()
}

func (p *parser) exprStmt() (Stmt, error) {
	t := p.peek()
	e, err := p.expression()
	if err != nil {
		return nil, err
	}
	return &ExprStmt{Pos: posOf(t), Expr: e}, p.endStmt()
}

func (p *parser) parenExpr() (Expr, error) {
	if _, err := p.expect(PuncLParen); err != nil {
		return nil, err
	}
	e, err := p.expression()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(PuncRParen); err != nil {
		return nil, err
	}
	return e, nil
}

// --- expressions (Pratt) ---

func (p *parser) expression() (Expr, error) { return p.assignment() }

// assignment is right-associative and requires an identifier on the left.
func (p *parser) assignment() (Expr, error) {
	left, err := p.binary(1)
	if err != nil {
		return nil, err
	}
	base, isCompound := compound[p.peek().Kind]
	if !p.at(PuncAssign) && !isCompound {
		return left, nil
	}
	eq := p.advance()

	target, ok := left.(*Ident)
	if !ok {
		return nil, newError(p.file, eq.Line, eq.Col,
			"left side of an assignment must be a variable")
	}
	value, err := p.assignment()
	if err != nil {
		return nil, err
	}
	// ponytail: desugaring re-reads the target, which is only sound while
	// targets are plain locals. Member and element targets (stage 8/9) need a
	// real compound node so `a[f()] += 1` evaluates f once.
	if isCompound {
		value = &Binary{Pos: posOf(eq), Op: base, Left: target, Right: value}
	}
	return &Assign{Pos: posOf(eq), Target: target, Value: value}, nil
}

// binary parses infix operators with binding power at least minPrec. Every
// operator here is left-associative except `**`.
func (p *parser) binary(minPrec int) (Expr, error) {
	first := p.peek()
	left, err := p.unary()
	if err != nil {
		return nil, err
	}
	for {
		op := p.peek()
		prec, ok := precedence[op.Kind]
		if !ok || prec < minPrec {
			return left, nil
		}
		p.advance()
		next := prec + 1
		if op.Kind == PuncStarStar {
			// `-a ** b` is a syntax error in TypeScript, because readers
			// disagree on whether it means (-a) ** b or -(a ** b).
			if _, isUnary := left.(*Unary); isUnary || isSignedLiteral(first, left) {
				return nil, p.errorAt(op,
					"unary %s cannot be the left operand of '**'; add parentheses", strQuote(first.Text))
			}
			next = prec
		}
		right, err := p.binary(next)
		if err != nil {
			return nil, err
		}
		left = &Binary{Pos: posOf(op), Op: op.Kind, Left: left, Right: right}
	}
}

func (p *parser) unary() (Expr, error) {
	op := p.peek()
	if op.Kind == PuncBang || op.Kind == PuncMinus || op.Kind == PuncPlus {
		p.advance()
		operand, err := p.unary()
		if err != nil {
			return nil, err
		}
		// Fold `-literal` into the literal itself; codegen then emits one
		// constant instead of a constant plus NEG_NUM.
		if lit, ok := operand.(*NumberLit); ok && op.Kind == PuncMinus {
			return &NumberLit{Pos: posOf(op), Value: -lit.Value}, nil
		}
		// Unary plus on a number is the identity, so it leaves no instruction.
		if lit, ok := operand.(*NumberLit); ok && op.Kind == PuncPlus {
			return &NumberLit{Pos: posOf(op), Value: lit.Value}, nil
		}
		return &Unary{Pos: posOf(op), Op: op.Kind, Operand: operand}, nil
	}
	return p.call()
}

func (p *parser) call() (Expr, error) {
	expr, err := p.primary()
	if err != nil {
		return nil, err
	}

	// Member access resolves to a dotted builtin name until objects land
	// (stage 9). `console.log` is one callable name, not a field read on an
	// object, which is why the result is still an Ident.
	//
	// ponytail: dotted names instead of real member access. Replace this with
	// GET_FIELD and INVOKE_VIRTUAL when classes arrive.
	for p.at(PuncDot) {
		dot := p.advance()
		member, err := p.expect(TokIdent)
		if err != nil {
			return nil, err
		}
		base, ok := expr.(*Ident)
		if !ok {
			return nil, p.errorAt(dot, "member access is not available yet (stage 9)")
		}
		full := base.Name + "." + member.Str
		if _, isBuiltin := builtins[full]; !isBuiltin {
			return nil, p.errorAt(dot,
				"unknown builtin %s; member access on your own types arrives in stage 9", strQuote(full))
		}
		expr = &Ident{Pos: base.Pos, Name: full}
	}

	for p.at(PuncLParen) {
		open := p.advance()
		callee, ok := expr.(*Ident)
		if !ok {
			return nil, newError(p.file, open.Line, open.Col,
				"only functions can be called")
		}
		var args []Expr
		if !p.at(PuncRParen) {
			for {
				a, err := p.expression()
				if err != nil {
					return nil, err
				}
				args = append(args, a)
				if !p.accept(PuncComma) {
					break
				}
			}
		}
		if _, err := p.expect(PuncRParen); err != nil {
			return nil, err
		}
		expr = &Call{Pos: posOf(open), Callee: callee, Args: args}
	}
	if p.at(PuncQuestionDot) {
		return nil, p.errorAt(p.peek(), "optional chaining is not available yet (stage 9)")
	}
	return expr, nil
}

func (p *parser) primary() (Expr, error) {
	t := p.peek()
	switch t.Kind {
	case TokNumber:
		p.advance()
		return &NumberLit{Pos: posOf(t), Value: t.Num}, nil
	case TokString:
		p.advance()
		return &StringLit{Pos: posOf(t), Value: t.Str}, nil
	case TokBigInt:
		p.advance()
		return &BigIntLit{Pos: posOf(t), Value: t.Str}, nil
	case TokTemplate:
		p.advance()
		return &TemplateLit{Pos: posOf(t), Quasis: []string{t.Str}}, nil
	case TokTemplateHead:
		return p.template()
	case KwTrue:
		p.advance()
		return &BoolLit{Pos: posOf(t), Value: true}, nil
	case KwFalse:
		p.advance()
		return &BoolLit{Pos: posOf(t), Value: false}, nil
	case KwNull:
		p.advance()
		return &NullLit{Pos: posOf(t)}, nil
	case TokIdent:
		p.advance()
		return &Ident{Pos: posOf(t), Name: t.Str}, nil
	case PuncLParen:
		p.advance()
		e, err := p.expression()
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(PuncRParen); err != nil {
			return nil, err
		}
		return e, nil
	default:
		return nil, p.errorAt(t, "expected an expression, found %s", describe(t))
	}
}

// isSignedLiteral reports a `-1` or `+1` that unary folded into a literal,
// which must still be refused as the left operand of `**`.
func isSignedLiteral(first Token, left Expr) bool {
	_, isNum := left.(*NumberLit)
	return isNum && (first.Kind == PuncMinus || first.Kind == PuncPlus)
}

// template parses a template with substitutions. The lexer has already split
// it into head, middles and tail around the expressions' tokens.
func (p *parser) template() (Expr, error) {
	head := p.advance()
	lit := &TemplateLit{Pos: posOf(head), Quasis: []string{head.Str}}
	for {
		e, err := p.expression()
		if err != nil {
			return nil, err
		}
		lit.Exprs = append(lit.Exprs, e)
		t := p.peek()
		switch t.Kind {
		case TokTemplateMiddle, TokTemplateTail:
			p.advance()
			lit.Quasis = append(lit.Quasis, t.Str)
			if t.Kind == TokTemplateTail {
				return lit, nil
			}
		default:
			return nil, p.errorAt(t, "expected '}' to close the template substitution, found %s", describe(t))
		}
	}
}

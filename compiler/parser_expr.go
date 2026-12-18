package compiler

// Parsing of the stage-20 expressions: `do { }` and `if` expressions, the
// pipe, the postfix `?` and `match` (spec/grammar.ebnf, "Expressions").

// pipeline parses `a |> f(%) |> g(%)`: left-associative, looser than `?:` and
// tighter than assignment, as in the Hack-pipe proposal.
func (p *parser) pipeline() (Expr, error) {
	left, err := p.conditional()
	if err != nil {
		return nil, err
	}
	for p.at(PuncPipeGt) {
		op := p.advance()
		right, err := p.conditional()
		if err != nil {
			return nil, err
		}
		left = &Pipe{Pos: posOf(op), Left: left, Right: right}
	}
	return left, nil
}

// startsOperand reports a token that begins an operand, which after a `?`
// makes it a conditional's '?' rather than the postfix one.
func startsOperand(t Token) bool {
	switch t.Kind {
	case TokIdent, TokNumber, TokString, TokBigInt, TokTemplate, TokTemplateHead,
		KwTrue, KwFalse, KwNull, KwThis, KwNew, KwFunction, KwAsync, KwAwait, KwTypeof, KwIf, KwDo,
		KwSuper, PuncLParen, PuncLBracket, PuncLBrace, PuncBang, PuncTilde, PuncMinus, PuncPlus, PuncPlusPlus, PuncMinusMinus, PuncPercent:
		return true
	}
	return false
}

// atTry reports a postfix `expr?`: the '?' touches the operand and no
// operand follows it. `a ? b : c` keeps its spaces; `a?b:c` is not a try.
func (p *parser) atTry() bool {
	t := p.peek()
	if t.Kind != PuncQuestion || p.i == 0 {
		return false
	}
	prev := p.toks[p.i-1]
	if prev.Line != t.Line || prev.Col+len([]rune(prev.Text)) != t.Col {
		return false
	}
	return !p.hasColon()
}

// hasColon scans after the current '?' for the ':' that makes it a
// conditional's: one at the same nesting level, skipping nested `?:`, whatever
// the newlines. The scan stops where the expression cannot continue.
// ponytail: a ':' of a following statement that starts without a keyword
// (`a?\n b ? c : d` is fine, `a?\n x: ...` labels) could read as this one's.
func (p *parser) hasColon() bool {
	depth, pending := 0, 0
	for i := p.i + 1; i < len(p.toks); i++ {
		t := p.toks[i]
		switch t.Kind {
		case PuncLParen, PuncLBracket, PuncLBrace:
			depth++
		case PuncRParen, PuncRBracket, PuncRBrace:
			if depth--; depth < 0 {
				return false
			}
		case PuncSemi, PuncComma, TokEOF, KwLet, KwConst, KwReturn, KwWhile, KwFor, KwThrow, KwTry,
			KwBreak, KwContinue, KwFunction, KwClass, KwCase, KwDefault, KwSwitch:
			if depth == 0 {
				return false
			}
		case PuncQuestion:
			if depth == 0 {
				pending++
			}
		case PuncColon:
			if depth == 0 {
				if pending == 0 {
					return true
				}
				pending--
			}
		}
	}
	return false
}

// blockExpr parses `{ stmts; value }` after the caller consumed its keyword.
// The last item, an expression with no ';' after it, is the value.
func (p *parser) blockExpr() (*BlockExpr, error) {
	open, err := p.expect(PuncLBrace)
	if err != nil {
		return nil, err
	}
	b := &Block{Pos: posOf(open)}
	for !p.at(PuncRBrace) {
		if p.at(TokEOF) {
			return nil, newError(p.file, open.Line, open.Col, "unterminated block, missing %s", strQuote("}"))
		}
		if value, err := p.blockItem(b); err != nil {
			return nil, err
		} else if value != nil {
			if _, err := p.expect(PuncRBrace); err != nil {
				return nil, err
			}
			return &BlockExpr{Pos: posOf(open), Block: b, Value: value}, nil
		}
	}
	return nil, p.errorAt(p.peek(), "a block expression must end with a value; write the expression last, without a ';'")
}

// blockItem parses one statement into b, or returns the block's value when
// the item is an expression right before the closing brace.
func (p *parser) blockItem(b *Block) (Expr, error) {
	switch p.peek().Kind {
	case KwIf, KwDo:
		// `if` and `do` open a value when an expression parses and the
		// block ends right after it; otherwise they are statements.
		save := p.i
		if e, err := p.expression(); err == nil && p.at(PuncRBrace) {
			return e, nil
		}
		p.i = save
		s, err := p.statement()
		if err != nil {
			return nil, err
		}
		b.Stmts = append(b.Stmts, p.take(s)...)
		return nil, nil
	case KwLet, KwConst, KwWhile, KwFor, KwReturn, KwSwitch, KwThrow, KwTry, KwBreak, KwContinue,
		KwFunction, PuncLBrace:
		s, err := p.statement()
		if err != nil {
			return nil, err
		}
		b.Stmts = append(b.Stmts, p.take(s)...)
		return nil, nil
	}
	start := p.peek()
	e, err := p.expression()
	if err != nil {
		return nil, err
	}
	if p.at(PuncRBrace) {
		return e, nil
	}
	if err := p.endStmt(); err != nil {
		return nil, err
	}
	b.Stmts = append(b.Stmts, &ExprStmt{Pos: posOf(start), Expr: e})
	return nil, nil
}

// ifExpr parses `if (c) { ...; v } else { ...; w }` in expression position.
// The `else` is mandatory: the value must exist on every path. It is a Cond
// whose branches are block expressions, so narrowing works as in `?:`.
func (p *parser) ifExpr() (Expr, error) {
	kw := p.advance()
	cond, err := p.parenExpr()
	if err != nil {
		return nil, err
	}
	then, err := p.blockExpr()
	if err != nil {
		return nil, err
	}
	if !p.at(KwElse) {
		return nil, p.errorAt(p.peek(), "an 'if' expression needs an 'else': its value must exist on every path")
	}
	p.advance()
	var els Expr
	if p.at(KwIf) {
		els, err = p.ifExpr()
	} else {
		els, err = p.blockExpr()
	}
	if err != nil {
		return nil, err
	}
	return &Cond{Pos: posOf(kw), Cond: cond, Then: then, Else: els}, nil
}

// atMatch recognizes `match (x) { when|default ...`, so a function or
// variable called `match` keeps working.
func (p *parser) atMatch() bool {
	t := p.peek()
	if t.Kind != TokIdent || t.Str != "match" || p.ahead(1).Kind != PuncLParen {
		return false
	}
	depth := 0
	for i := p.i + 1; i < len(p.toks); i++ {
		switch p.toks[i].Kind {
		case PuncLParen:
			depth++
		case PuncRParen:
			depth--
			if depth == 0 {
				if i+2 >= len(p.toks) {
					return false
				}
				open, first := p.toks[i+1], p.toks[i+2]
				return open.Kind == PuncLBrace && (first.Kind == KwDefault || first.Kind == PuncRBrace ||
					(first.Kind == TokIdent && first.Str == "when"))
			}
		case TokEOF:
			return false
		}
	}
	return false
}

// matchExpr parses `match (subject) { when pattern [if (guard)]: body; default: body }`.
func (p *parser) matchExpr() (Expr, error) {
	kw := p.advance()
	subject, err := p.parenExpr()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(PuncLBrace); err != nil {
		return nil, err
	}
	m := &Match{Pos: posOf(kw), Subject: subject}
	for !p.accept(PuncRBrace) {
		t := p.peek()
		arm := &MatchArm{Pos: posOf(t)}
		switch {
		case t.Kind == KwDefault:
			p.advance()
		case t.Kind == TokIdent && t.Str == "when":
			p.advance()
			if arm.Pat, err = p.pattern(); err != nil {
				return nil, err
			}
			if p.accept(KwIf) {
				if arm.Guard, err = p.parenExpr(); err != nil {
					return nil, err
				}
			}
		default:
			return nil, p.errorAt(t, "expected 'when' or 'default', found %s", describe(t))
		}
		if _, err := p.expect(PuncColon); err != nil {
			return nil, err
		}
		if arm.Body, err = p.expression(); err != nil {
			return nil, err
		}
		m.Arms = append(m.Arms, arm)
		if !p.accept(PuncSemi) && !p.accept(PuncComma) && !p.at(PuncRBrace) && !p.peek().NewlineBefore {
			return nil, p.errorAt(p.peek(), "expected ';' or '}' after an arm, found %s", describe(p.peek()))
		}
		if arm.Pat == nil && !p.at(PuncRBrace) {
			return nil, p.errorAt(p.peek(), "'default' must be the last arm of a match")
		}
	}
	return m, nil
}

// pattern parses one `when` pattern.
func (p *parser) pattern() (Pattern, error) {
	t := p.peek()
	switch {
	case t.Kind == PuncLBrace:
		return p.objectPattern("", t)
	case t.Kind == PuncLBracket:
		p.advance()
		pa := &PArray{Pos: posOf(t)}
		for !p.accept(PuncRBracket) {
			el, err := p.pattern()
			if err != nil {
				return nil, err
			}
			pa.Elems = append(pa.Elems, el)
			if !p.accept(PuncComma) && !p.at(PuncRBracket) {
				return nil, p.errorAt(p.peek(), "expected ',' or ']' in the pattern, found %s", describe(p.peek()))
			}
		}
		return pa, nil
	case t.Kind == TokNumber, t.Kind == TokString, t.Kind == KwTrue, t.Kind == KwFalse, t.Kind == KwNull,
		t.Kind == PuncMinus && p.ahead(1).Kind == TokNumber:
		e, err := p.unary()
		if err != nil {
			return nil, err
		}
		return &PLit{Pos: posOf(t), Value: e}, nil
	case t.Kind == TokIdent && p.ahead(1).Kind == PuncDot && p.ahead(2).Kind == TokIdent:
		p.advance()
		p.advance()
		member := p.advance()
		q := &PQual{Pos: posOf(t), Enum: t.Str, Member: member.Str}
		if p.accept(PuncLParen) {
			q.Call = true
			for !p.accept(PuncRParen) {
				el, err := p.pattern()
				if err != nil {
					return nil, err
				}
				q.Args = append(q.Args, el)
				if !p.accept(PuncComma) && !p.at(PuncRParen) {
					return nil, p.errorAt(p.peek(), "expected ',' or ')' in the pattern, found %s", describe(p.peek()))
				}
			}
		}
		return q, nil
	case t.Kind == TokIdent && p.ahead(1).Kind == PuncLBrace:
		p.advance()
		return p.objectPattern(t.Str, t)
	case t.Kind == TokIdent:
		p.advance()
		return &PBind{Pos: posOf(t), Name: t.Str}, nil
	}
	return nil, p.errorAt(t, "expected a pattern, found %s", describe(t))
}

// objectPattern parses `{ a, b: pattern }`, after an optional class name.
func (p *parser) objectPattern(class string, at Token) (Pattern, error) {
	if _, err := p.expect(PuncLBrace); err != nil {
		return nil, err
	}
	po := &PObject{Pos: posOf(at), Class: class}
	for !p.accept(PuncRBrace) {
		name, err := p.propName()
		if err != nil {
			return nil, err
		}
		prop := PProp{Pos: posOf(name), Name: name.Str}
		if p.accept(PuncColon) {
			if prop.Pat, err = p.pattern(); err != nil {
				return nil, err
			}
		} else if name.Kind != TokIdent {
			return nil, p.errorAt(name, "%s is a keyword; bind it with a pattern, e.g. '%s: name'", strQuote(name.Str), name.Str)
		}
		po.Props = append(po.Props, prop)
		if !p.accept(PuncComma) && !p.at(PuncRBrace) {
			return nil, p.errorAt(p.peek(), "expected ',' or '}' in the pattern, found %s", describe(p.peek()))
		}
	}
	return po, nil
}

// argList parses call arguments after '(' up to ')'. An argument may be
// named, `f(x, y: 2)`; Names is nil when none is. `name: value` cannot be
// read as anything else in an argument, since no expression is `a : b`.
func (p *parser) argList() (args []Expr, names []string, namePos []Pos, err error) {
	named := false
	for !p.at(PuncRParen) || args != nil {
		name := ""
		var at Pos
		if p.at(TokIdent) && p.ahead(1).Kind == PuncColon {
			t := p.advance()
			p.advance()
			name, at, named = t.Str, posOf(t), true
		}
		var e Expr
		var err error
		if p.at(PuncEllipsis) {
			e, err = p.spread()
		} else {
			e, err = p.expression()
		}
		if err != nil {
			return nil, nil, nil, err
		}
		args, names, namePos = append(args, e), append(names, name), append(namePos, at)
		if !p.accept(PuncComma) {
			break
		}
	}
	if _, err := p.expect(PuncRParen); err != nil {
		return nil, nil, nil, err
	}
	if !named {
		names, namePos = nil, nil
	}
	return args, names, namePos, nil
}

// defaultValue parses the literal after '=' in a parameter.
func (p *parser) defaultValue() (Expr, error) {
	t := p.peek()
	e, err := p.assignment()
	if err != nil {
		return nil, err
	}
	switch e.(type) {
	case *NumberLit, *StringLit, *BoolLit, *NullLit, *BigIntLit:
		return e, nil
	case *Ident:
		if isThisDefault(Param{Default: e}) {
			return e, nil // written by the parser for a record's copy
		}
	}
	return nil, p.errorAt(t, "a default value must be a literal: a number, string, boolean, bigint or null")
}

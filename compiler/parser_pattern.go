package compiler

import (
	"fmt"
	"strings"
)

// Parsing and lowering of destructuring patterns (spec/types.md,
// "Destructuring"). A pattern becomes a hidden `const` holding the source and
// one declaration (or assignment) per name, in source order, each reading its
// part through a PatGet. Defaults run only when their element is missing and
// the source is evaluated once.

// atPattern reports a `[` or `{` where a name could stand.
func (p *parser) atPattern() bool { return p.at(PuncLBracket) || p.at(PuncLBrace) }

// hiddenName names a variable the lowering adds. `%` cannot be spelled in a
// source name; the counter makes each name unique in the file and the same
// every time the parser reads the same tokens (so formatting does not change
// the tree).
func (p *parser) hiddenName(kind string) string {
	p.hidden++
	return fmt.Sprintf("%%%s%d", kind, p.hidden)
}

func isHidden(name string) bool { return len(name) > 0 && name[0] == '%' }

// paramLabel is how a diagnostic names a parameter: a destructured one has
// only a hidden name.
func paramLabel(name string) string {
	if isHidden(name) {
		return "destructuring pattern"
	}
	return name
}

// bindPattern parses a pattern. With assign, the leaves are assignable
// expressions (`[a.b, c[0]] = v`) instead of new names.
func (p *parser) bindPattern(assign bool) (*BindPat, error) {
	if err := p.nest(); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	open := p.advance()
	pat := &BindPat{Pos: posOf(open), Array: open.Kind == PuncLBracket}
	closer := PuncRBrace
	if pat.Array {
		closer = PuncRBracket
	}
	for !p.at(closer) {
		if p.at(TokEOF) {
			return nil, newError(p.file, open.Line, open.Col, "unterminated pattern, missing %s", strQuote(map[bool]string{true: "]", false: "}"}[pat.Array]))
		}
		if pat.Array && p.at(PuncComma) {
			pat.Elems = append(pat.Elems, BindElem{Pos: posOf(p.advance()), Hole: true})
			continue
		}
		if p.at(PuncEllipsis) {
			dots := p.advance()
			el, err := p.patElem(assign, !pat.Array, "")
			if err != nil {
				return nil, err
			}
			if el.Default != nil {
				return nil, newError(p.file, dots.Line, dots.Col, "a rest element cannot have a default value")
			}
			pat.Rest = &el
			if p.at(PuncComma) {
				return nil, p.errorAt(p.peek(), "a rest element must be the last in a pattern")
			}
			break
		}
		key := ""
		var keyTok Token
		if !pat.Array {
			var err error
			if keyTok, err = p.keyName(); err != nil {
				return nil, err
			}
			key = keyTok.Str
		}
		var el BindElem
		var err error
		if !pat.Array && !p.at(PuncColon) {
			// Shorthand `{ x }` and `{ x = 1 }`: the key is the name.
			if keyTok.Kind != TokIdent {
				return nil, p.errorAt(p.peek(), "expected ':' after property %s in the pattern, found %s", strQuote(key), describe(p.peek()))
			}
			el = BindElem{Pos: posOf(keyTok), Leaf: &Ident{Pos: posOf(keyTok), Name: key}}
			if err := p.patDefault(&el); err != nil {
				return nil, err
			}
		} else {
			if !pat.Array {
				p.advance() // ':'
			}
			if el, err = p.patElem(assign, false, key); err != nil {
				return nil, err
			}
		}
		el.Key, el.KeyPos = key, posOf(keyTok)
		pat.Elems = append(pat.Elems, el)
		if !p.accept(PuncComma) {
			break
		}
	}
	if _, err := p.expect(closer); err != nil {
		return nil, err
	}
	return pat, nil
}

// patElem parses a leaf or a nested pattern with its default. nameOnly (the
// rest of an object) refuses a nested pattern.
func (p *parser) patElem(assign, nameOnly bool, key string) (BindElem, error) {
	var el BindElem
	switch {
	case p.atPattern():
		if nameOnly {
			return el, p.errorAt(p.peek(), "the rest of an object pattern must be a name")
		}
		sub, err := p.bindPattern(assign)
		if err != nil {
			return el, err
		}
		el = BindElem{Pos: sub.Pos, Sub: sub}
	case assign:
		e, err := p.call()
		if err != nil {
			return el, err
		}
		if !isLvalue(e) {
			return el, newError(p.file, e.Position().Line, e.Position().Col,
				"the target of a destructuring assignment must be a variable, a property or an array element")
		}
		el = BindElem{Pos: e.Position(), Leaf: e}
	default:
		name, err := p.expect(TokIdent)
		if err != nil {
			return el, err
		}
		el = BindElem{Pos: posOf(name), Leaf: &Ident{Pos: posOf(name), Name: name.Str}}
	}
	return el, p.patDefault(&el)
}

func (p *parser) patDefault(el *BindElem) error {
	if !p.at(PuncAssign) {
		return nil
	}
	p.advance()
	d, err := p.assignment()
	if err != nil {
		return err
	}
	el.Default = d
	return nil
}

// tryPatternAssign parses `[a, b] = v` / `({ x } = v)` where an expression
// starts, or reports false (consuming nothing) when what follows is an
// ordinary array or object literal.
func (p *parser) tryPatternAssign() (Expr, bool, error) {
	save, depth := p.i, p.depth
	pat, err := p.bindPattern(true)
	if err != nil || !p.at(PuncAssign) {
		p.i, p.depth = save, depth
		return nil, false, nil
	}
	eq := p.advance()
	value, err := p.assignment()
	if err != nil {
		return nil, true, err
	}
	src := p.hiddenName("d")
	decl := &VarDecl{Pos: pat.Pos, Name: src, NamePos: pat.Pos, Value: value, IsConst: true, Shape: pat}
	l := &lowering{p: p, assign: true, stmts: []Stmt{decl}}
	l.pattern(pat, src)
	blk := &Block{Pos: posOf(eq), Stmts: l.stmts}
	return &BlockExpr{Pos: pat.Pos, Block: blk, Value: &Ident{Pos: pat.Pos, Name: src}}, true, nil
}

// patternDecl parses `let|const <pattern> [: T] = value` after the keyword.
// The first statement holds the source.
func (p *parser) patternDecl(kw Token) ([]Stmt, error) {
	pat, err := p.bindPattern(false)
	if err != nil {
		return nil, err
	}
	var declared *TypeNode
	if p.accept(PuncColon) {
		if declared, err = p.typeAnnotation(); err != nil {
			return nil, err
		}
	}
	if !p.at(PuncAssign) {
		t := p.peek()
		return nil, p.errorAt(t, "a destructuring declaration must be initialized with %s, found %s", strQuote("="), describe(t))
	}
	p.advance()
	value, err := p.expression()
	if err != nil {
		return nil, err
	}
	src := p.hiddenName("d")
	l := &lowering{p: p, isConst: kw.Kind == KwConst, stmts: []Stmt{
		&VarDecl{Pos: pat.Pos, Name: src, NamePos: pat.Pos, Declared: declared, Value: value, IsConst: true, Shape: pat}}}
	l.pattern(pat, src)
	return l.stmts, nil
}

// lowering collects the statements one pattern stands for.
type lowering struct {
	p               *parser
	assign, isConst bool
	stmts           []Stmt
}

// pattern binds every part of pat from the hidden variable src.
func (l *lowering) pattern(pat *BindPat, src string) {
	get := func(el *BindElem, g *PatGet) {
		g.Pos, g.PatPos, g.Src, g.Default = el.Pos, pat.Pos, src, el.Default
		l.leaf(el, g)
	}
	if pat.Array {
		for i := range pat.Elems {
			if el := &pat.Elems[i]; !el.Hole {
				get(el, &PatGet{Kind: patIndex, Index: i})
			}
		}
		if pat.Rest != nil {
			get(pat.Rest, &PatGet{Kind: patRestElem, Index: len(pat.Elems)})
		}
		return
	}
	var used []string
	for i := range pat.Elems {
		el := &pat.Elems[i]
		used = append(used, el.Key)
		get(el, &PatGet{Kind: patKey, Key: el.Key, KeyPos: el.KeyPos})
	}
	if pat.Rest != nil {
		get(pat.Rest, &PatGet{Kind: patRestKey, Except: used})
	}
}

func (l *lowering) leaf(el *BindElem, g *PatGet) {
	switch {
	case el.Sub != nil:
		hidden := l.p.hiddenName("n")
		l.stmts = append(l.stmts, &VarDecl{Pos: el.Pos, Name: hidden, NamePos: el.Pos, Value: g, IsConst: true})
		l.pattern(el.Sub, hidden)
	case l.assign:
		l.stmts = append(l.stmts, &ExprStmt{Pos: el.Pos, Expr: &Assign{Pos: el.Pos, Target: el.Leaf, Value: g}})
	default:
		id := el.Leaf.(*Ident)
		l.stmts = append(l.stmts, &VarDecl{Pos: id.Pos, Name: id.Name, NamePos: id.Pos, Value: g, IsConst: l.isConst})
	}
}

// paramPattern parses a destructured parameter: the hidden parameter that
// holds the argument, and the declarations the body starts with (the names
// are `let`, as parameters are assignable).
func (p *parser) paramPattern() (Token, []Stmt, string, error) {
	start, from := p.peek(), p.i
	pat, err := p.bindPattern(false)
	if err != nil {
		return start, nil, "", err
	}
	text := patternText(p.toks[from:p.i])
	start.Kind, start.Str = TokIdent, p.hiddenName("p")
	l := &lowering{p: p}
	l.pattern(pat, start.Str)
	return start, l.stmts, text, nil
}

// patternText writes a pattern's tokens the way the formatter would, for
// hover and signature help.
func patternText(toks []Token) string {
	var sb strings.Builder
	for i, t := range toks {
		switch {
		case t.Kind == PuncRBrace || t.Kind == PuncAssign || (t.Kind == PuncComma && i > 0 && toks[i-1].Kind == PuncComma):
			sb.WriteByte(' ')
		case i > 0 && toks[i-1].Kind != PuncLBracket && toks[i-1].Kind != PuncComma && toks[i-1].Kind != PuncColon && toks[i-1].Kind != PuncEllipsis && toks[i-1].Kind != PuncLBrace && t.Kind != PuncComma && t.Kind != PuncColon && t.Kind != PuncRBracket:
			sb.WriteByte(' ')
		case i > 0 && (toks[i-1].Kind == PuncComma || toks[i-1].Kind == PuncColon || toks[i-1].Kind == PuncLBrace):
			sb.WriteByte(' ')
		}
		sb.WriteString(t.Text)
	}
	return sb.String()
}

// take returns s followed by the statements a destructuring declaration
// queued after it: the statements of a block, a module or a `case` are
// flat, so a declaration that stands for several adds the rest here.
func (p *parser) take(s Stmt) []Stmt {
	out := append([]Stmt{s}, p.pending...)
	p.pending = nil
	return out
}

// single parses the statement that is the body of `if`, `while`, `for` or
// `do`, where a declaration is an error (the checker reports it) and nothing
// may be queued.
func (p *parser) single() (Stmt, error) {
	s, err := p.statement()
	p.pending = nil
	return s, err
}

// bindParams starts fn's body with the names its destructured parameters
// bind (Param.Bind).
func bindParams(fn *FuncDecl) {
	var stmts []Stmt
	for _, prm := range fn.Params {
		stmts = append(stmts, prm.Bind...)
	}
	switch {
	case len(stmts) == 0:
	case fn.ExprBody != nil:
		fn.ExprBody = &BlockExpr{Pos: fn.ExprBody.Position(), Block: &Block{Pos: fn.Pos, Stmts: stmts}, Value: fn.ExprBody, Void: true}
	case fn.Body != nil:
		fn.Body.Stmts = append(stmts, fn.Body.Stmts...)
	}
}

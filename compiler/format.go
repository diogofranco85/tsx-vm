package compiler

import "strings"

// Formatter (spec/format.md). It works on the token stream plus the comments
// the lexer keeps aside, and decides only whitespace and the removable ';',
// so it cannot lose code or comments. Line breaks are kept as written.

// role says what a token does where it stands, which decides its spacing.
type role uint8

const (
	roleNone role = iota
	roleBinary
	roleUnary
	rolePostfix
	roleCondQ
	roleCondColon
	roleOptQ
	roleColon
	roleAngleOpen
	roleAngleClose
	// roleHdrClose is the ')' of an if/for/while header: a statement, not a
	// value, follows it.
	roleHdrClose
	// roleTopic is the '%' of a pipe step: a value, not the remainder operator.
	roleTopic
	// roleJoin is a '<' or '>' that continues the shift operator started by
	// the token before it (`>>`, `<<=`): no space inside it.
	roleJoin
	// roleGenStar is the `*` of `function*` and `yield*`: it sticks to the
	// keyword and a space follows. A method's `*name` is a unary star.
	roleGenStar
)

// emitted is what was last written: a token or a comment.
type emitted struct {
	kind       TokenKind
	text       string
	role       role
	comment    bool
	endLine    int
	valueBrace bool // a '}' that closes an object literal or type
	switchEnd  bool // a ')' that closes a switch header
	doWhile    bool // a 'while' that ends a do statement
	exprStart  bool // an if/else/do (or the ')' of its header) that opens an expression
}

// bracket is an open (, [, { or template substitution.
type bracket struct {
	open    TokenKind
	indent  int  // indent of the line that opened it
	sw      bool // a switch body: its statements sit one level deeper
	swHdr   bool // the parentheses of a switch header
	hdr     bool // the parentheses of an if/for/while header
	hdrExpr bool // the header of an if expression
	val     bool // a brace that opens an object literal or type
	tern    int  // conditional '?' still waiting for its ':'
}

type fmtItem struct {
	tok           int // token index, -1 for a comment
	cm            Comment
	line, endLine int
}

type formatter struct {
	toks    []Token
	items   []fmtItem
	removed []bool
	// angles are the '<' and '>' of type lists, as the parser found them.
	angles    map[int]bool
	out       strings.Builder
	stack     []bracket
	last      *emitted
	lastTok   *emitted
	curIndent int
	doStack   []int
}

// Format returns the canonical form of a source file, or the compiler's
// diagnostic when it does not parse.
func Format(source, file string) (string, error) {
	_, angles, err := parseWithAngles(source, file)
	if err != nil {
		return "", err
	}
	toks, comments, err := tokenize(source, file)
	if err != nil {
		return "", err
	}
	f := &formatter{toks: toks, angles: angles}
	f.buildItems(comments)
	f.findRemovableSemis()
	f.stack = []bracket{{indent: -1}}
	f.run()
	s := strings.TrimRight(f.out.String(), "\n")
	if s == "" {
		return "", nil
	}
	return s + "\n", nil
}

func tokEndLine(t Token) int { return t.Line + strings.Count(t.Text, "\n") }

func (f *formatter) buildItems(comments []Comment) {
	ci := 0
	for i, t := range f.toks {
		for ci < len(comments) && comments[ci].Before <= i {
			c := comments[ci]
			f.items = append(f.items, fmtItem{tok: -1, cm: c, line: c.Line, endLine: c.EndLine})
			ci++
		}
		if t.Kind == TokEOF {
			break
		}
		f.items = append(f.items, fmtItem{tok: i, line: t.Line, endLine: tokEndLine(t)})
	}
}

// continuers are the tokens that, at the start of the next line, would
// continue the previous statement if its ';' were dropped.
func continuer(k TokenKind) bool {
	if _, ok := precedence[k]; ok {
		return true
	}
	if _, ok := compound[k]; ok {
		return true
	}
	switch k {
	case PuncLParen, PuncLBracket, TokTemplate, TokTemplateHead, PuncDot, PuncQuestionDot,
		PuncQuestion, PuncAssign, PuncPipe, PuncPipeGt, KwInstanceof:
		return true
	}
	return false
}

// findRemovableSemis marks the ';' that end a statement or member and can go:
// a line break, '}' or the end of the file follows, nothing on the next line
// would continue the expression, it is not in a `for` header, and it does
// not stand alone at the start of its line.
func (f *formatter) findRemovableSemis() {
	n := len(f.toks)
	f.removed = make([]bool, n)
	inFor := make([]bool, n)
	var stack []bool
	for i, t := range f.toks {
		switch t.Kind {
		case PuncLParen:
			stack = append(stack, i > 0 && f.toks[i-1].Kind == KwFor)
		case PuncLBracket, PuncLBrace, TokTemplateHead:
			stack = append(stack, false)
		case TokTemplateMiddle:
			stack[len(stack)-1] = false
		case PuncRParen, PuncRBracket, PuncRBrace, TokTemplateTail:
			stack = stack[:len(stack)-1]
		case PuncSemi:
			inFor[i] = len(stack) > 0 && stack[len(stack)-1]
		}
	}
	itemOf := make([]int, n)
	for k, it := range f.items {
		if it.tok >= 0 {
			itemOf[it.tok] = k
		}
	}
	for i := n - 1; i >= 0; i-- {
		if f.toks[i].Kind != PuncSemi || inFor[i] {
			continue
		}
		k := itemOf[i]
		if k == 0 || f.items[k-1].endLine != f.toks[i].Line {
			continue
		}
		j := i + 1
		for j < n && f.removed[j] {
			j++
		}
		next := f.toks[j]
		switch {
		case next.Kind == TokEOF || next.Kind == PuncRBrace:
			f.removed[i] = true
		case next.NewlineBefore && !continuer(next.Kind):
			f.removed[i] = true
		}
	}
}

func isCloser(k TokenKind) bool {
	return k == PuncRBrace || k == PuncRParen || k == PuncRBracket || k == TokTemplateMiddle || k == TokTemplateTail
}

func isOpener(k TokenKind) bool {
	return k == PuncLBrace || k == PuncLParen || k == PuncLBracket
}

// valueEnd reports a token after which an expression has just ended, so a
// following '-' is binary and a following '[' is an index.
func valueEnd(e *emitted) bool {
	if e == nil {
		return false
	}
	switch e.kind {
	case TokIdent:
		return e.text != "of" && e.text != "as" && e.text != "implements"
	case TokNumber, TokString, TokBigInt, TokTemplate, TokTemplateTail, KwTrue, KwFalse, KwNull,
		KwThis, KwSuper, KwNumber, KwString, KwBoolean, KwVoid, KwI32, KwI64, PuncRBracket:
		return true
	case PuncRParen:
		return e.role != roleHdrClose
	case PuncRBrace:
		return e.valueBrace
	case PuncPlusPlus, PuncMinusMinus:
		return e.role == rolePostfix
	case PuncGt:
		return e.role == roleAngleClose
	case PuncPercent:
		return e.role == roleTopic
	}
	return false
}

// calleeLike reports a token that a '(' right after it calls.
func calleeLike(e *emitted) bool {
	switch e.kind {
	case TokIdent:
		return e.text != "of" && e.text != "as" && e.text != "implements"
	case KwSuper, KwI32, KwI64, PuncRBracket, PuncQuestionDot:
		return true
	case PuncRParen:
		return e.role != roleHdrClose
	case PuncGt:
		return e.role == roleAngleClose
	}
	return false
}

func (f *formatter) top() *bracket { return &f.stack[len(f.stack)-1] }

var classModifiers = map[string]bool{"static": true, "public": true, "private": true, "protected": true,
	"abstract": true, "override": true, "final": true, "async": true}

// roleOf is the role of token ti given what was written before it.
func (f *formatter) roleOf(ti int) role {
	t := f.toks[ti]
	switch t.Kind {
	case PuncPlus, PuncMinus:
		if valueEnd(f.lastTok) {
			return roleBinary
		}
		return roleUnary
	case PuncPlusPlus, PuncMinusMinus:
		if valueEnd(f.lastTok) && !t.NewlineBefore {
			return rolePostfix
		}
		return roleUnary
	case PuncPercent:
		if valueEnd(f.lastTok) {
			return roleBinary
		}
		return roleTopic
	case PuncStar:
		if l := f.lastTok; l != nil && l.kind == TokIdent && classModifiers[l.text] && f.toks[ti+1].Kind == TokIdent {
			return roleUnary // `private *walk()`: a generator method after a modifier
		}
		if valueEnd(f.lastTok) || f.lastTok != nil && (f.lastTok.kind == KwImport || f.lastTok.kind == KwExport) {
			return roleBinary // `import * as ns`, `export * from`
		}
		if f.lastTok != nil && (f.lastTok.kind == KwFunction || f.lastTok.kind == KwYield) {
			return roleGenStar
		}
		return roleUnary
	case PuncBang, PuncTilde, PuncEllipsis:
		return roleUnary
	case PuncQuestion:
		if (&parser{toks: f.toks, i: ti}).atTry() {
			return rolePostfix
		}
		switch f.toks[ti+1].Kind {
		case PuncColon, PuncRParen, PuncComma, PuncAssign:
			return roleOptQ
		}
		return roleCondQ
	case PuncColon:
		if f.top().tern > 0 {
			return roleCondColon
		}
		return roleColon
	case PuncLt, PuncLe, PuncGt, PuncGe:
		if f.angles[ti] {
			if t.Kind == PuncLt {
				return roleAngleOpen
			}
			return roleAngleClose
		}
		if f.inShift(ti) {
			return roleJoin
		}
		return roleBinary
	case PuncRParen:
		if f.top().hdr {
			return roleHdrClose
		}
		return roleNone
	}
	if _, ok := precedence[t.Kind]; ok {
		return roleBinary
	}
	if _, ok := compound[t.Kind]; ok {
		return roleBinary
	}
	switch t.Kind {
	case PuncAssign, PuncArrow, PuncPipe, PuncPipeGt, KwInstanceof:
		return roleBinary
	}
	return roleNone
}

// inShift reports token ti as the second or third piece of a shift operator.
func (f *formatter) inShift(ti int) bool {
	p := &parser{toks: f.toks}
	if _, n := p.shiftAt(ti - 1); n >= 2 && ti >= 1 {
		return true
	}
	_, n := p.shiftAt(ti - 2)
	return ti >= 2 && n == 3
}

// continues reports a line that is the continuation of the previous one and
// is indented one level more.
func (f *formatter) continues(ti int) bool {
	t := f.toks[ti]
	if t.Kind == PuncDot || t.Kind == PuncQuestionDot {
		return true
	}
	lt := f.lastTok
	if lt != nil && t.Kind != PuncLBrace && (lt.kind == KwElse || lt.kind == KwDo || lt.role == roleHdrClose) {
		return true
	}
	if k := f.top().open; k == PuncLParen || k == PuncLBracket || k == TokTemplateHead {
		return false
	}
	switch f.roleOf(ti) {
	case roleBinary, roleCondQ, roleCondColon:
		return true
	}
	if lt == nil {
		return false
	}
	switch lt.role {
	case roleBinary, roleJoin, roleCondQ, roleCondColon:
		return true
	}
	return lt.kind == PuncDot || lt.kind == PuncQuestionDot
}

// indentFor is the indent level of a line that starts with token ti, or
// with a comment placed before it.
func (f *formatter) indentFor(ti int, comment bool) int {
	t := f.toks[ti]
	top := f.top()
	if !comment && isCloser(t.Kind) {
		return top.indent
	}
	ind := top.indent + 1
	if isCloser(t.Kind) {
		return ind
	}
	if top.sw && t.Kind != KwCase && t.Kind != KwDefault {
		ind++
	}
	if t.Kind != TokEOF && f.continues(ti) {
		ind++
	}
	return ind
}

func (f *formatter) noSpaceBefore(t Token, r role, p *emitted) bool {
	// A template right after a value is a tag: sql`...` keeps it attached.
	if (t.Kind == TokTemplate || t.Kind == TokTemplateHead) && p != nil && p.role != roleUnary {
		switch p.kind {
		case TokIdent:
			return p.text != "of" && p.text != "as" && p.text != "implements"
		case PuncRParen, PuncRBracket, TokTemplateTail:
			return true
		}
	}
	switch t.Kind {
	case PuncComma, PuncRParen, PuncRBracket, PuncDot, PuncQuestionDot, TokTemplateMiddle, TokTemplateTail:
		return true
	case PuncSemi:
		return true
	case PuncRBrace:
		return p.kind == PuncLBrace
	}
	switch r {
	case rolePostfix, roleColon, roleOptQ, roleAngleClose, roleJoin:
		return true
	case roleGenStar:
		return true
	case roleAngleOpen:
		// `f<T>` and `Array<T>` stick to the name; the `<T>` of a generic
		// arrow (`const id = <T>(x: T)`) keeps its space after '='.
		return p.kind == TokIdent || p.kind == KwAsync // `async<T>()` is a method named async
	}
	return false
}

func noSpaceAfter(p *emitted) bool {
	switch p.kind {
	case PuncLParen, PuncLBracket, TokTemplateHead, TokTemplateMiddle, PuncDot, PuncQuestionDot, PuncEllipsis, PuncBang, PuncAt:
		return true
	}
	return p.role == roleUnary || p.role == roleAngleOpen
}

func allDigits(s string) bool {
	for _, c := range s {
		if !isDigit(c) && c != '_' {
			return false
		}
	}
	return true
}

// mergeGuard reports two adjacent texts that would lex differently if no
// space separated them.
func mergeGuard(a, b string, ak, bk TokenKind) bool {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 || len(rb) == 0 {
		return false
	}
	if isIdentPart(ra[len(ra)-1]) && isIdentPart(rb[0]) {
		return true
	}
	if ak == TokNumber && bk == PuncDot && allDigits(a) {
		return true
	}
	if a == "/" && (b[0] == '/' || b[0] == '*') {
		return true
	}
	if ak >= PuncStarStarAssign && bk >= PuncStarStarAssign {
		s := a + b
		for _, p := range punctuators {
			if strings.HasPrefix(s, p.Text) {
				return len(p.Text) > len(a)
			}
		}
	}
	return false
}

func (f *formatter) needSpace(ti int, r role, text string) bool {
	t := f.toks[ti]
	p := f.last
	if p.comment {
		switch t.Kind {
		case PuncComma, PuncSemi, PuncRParen, PuncRBracket:
			return false
		}
		return true
	}
	space := true
	switch {
	case f.noSpaceBefore(t, r, p), noSpaceAfter(p):
		space = false
	case t.Kind == PuncLParen && p.kind == TokIdent && p.text == "readonly" && f.readonlyType(ti-1):
	case t.Kind == PuncLParen && calleeLike(p) && !(&parser{toks: f.toks, i: ti - 1}).atMatch():
		space = false
	case t.Kind == PuncLParen && (p.kind == KwAsync || p.kind == KwCatch) && ti >= 2 && (f.toks[ti-2].Kind == PuncDot || f.toks[ti-2].Kind == PuncQuestionDot):
		space = false // `g.async(fn)`, `p.catch(fn)`: a member named like a keyword
	case t.Kind == PuncLParen && (p.kind == KwReturn || p.kind == KwThrow) && f.methodParams(ti):
		space = false
	case t.Kind == PuncLParen && overloadable[p.kind] && ti >= 2 && f.toks[ti-2].Kind == TokIdent && f.toks[ti-2].Str == "operator":
		space = false
	case t.Kind == PuncLBracket && valueEnd(p) && !(p.kind == TokIdent && p.text == "when"):
		space = false
	}
	if !space && mergeGuard(p.text, text, p.kind, t.Kind) {
		return true
	}
	return space
}

// methodParams reports the '(' at token ti as the parameter list of a method
// called `return` or `throw` (the iterator protocol's names), not the
// operand of the statement: the keyword opens a class member line, that is
// it follows a '{', ';', '}' or a modifier, never an expression.
func (f *formatter) methodParams(ti int) bool {
	if ti < 2 {
		return false
	}
	switch prev := f.toks[ti-2]; prev.Kind {
	case PuncLBrace, PuncRBrace, PuncSemi, KwAsync:
		// `{ return (x) ...` in a body is a statement too: tell them apart by
		// the line the keyword starts and the ':' after the parameters.
		start := f.toks[ti-1]
		if prev.Kind == KwAsync {
			start = prev
		}
		return start.NewlineBefore && f.closesWithColon(ti) && !f.arrowAfter(ti)
	}
	return false
}

// closesWithColon reports that the '(' at ti closes with `): `.
func (f *formatter) closesWithColon(ti int) bool {
	depth := 0
	for i := ti; i < len(f.toks); i++ {
		switch f.toks[i].Kind {
		case PuncLParen:
			depth++
		case PuncRParen:
			if depth--; depth == 0 {
				return i+1 < len(f.toks) && f.toks[i+1].Kind == PuncColon
			}
		}
	}
	return false
}

// arrowAfter reports that the parameters at ti are followed by `=> `, once
// the result type is skipped: the keyword was a `return` of an arrow.
func (f *formatter) arrowAfter(ti int) bool {
	depth := 0
	for i := ti; i < len(f.toks); i++ {
		switch f.toks[i].Kind {
		case PuncLParen, PuncLBrace, PuncLBracket:
			depth++
		case PuncRParen, PuncRBracket:
			depth--
		case PuncRBrace:
			depth--
		case PuncArrow:
			if depth == 0 {
				return true
			}
		case PuncSemi:
			if depth == 0 {
				return false
			}
		}
		if depth < 0 {
			return false
		}
	}
	return false
}

// readonlyType reports the `readonly` at token ri as a type modifier, as in
// `x: readonly (A | B)[]`, rather than a function being called.
func (f *formatter) readonlyType(ri int) bool {
	if ri < 1 {
		return false
	}
	switch p := f.toks[ri-1]; p.Kind {
	case PuncColon, PuncLt, PuncComma, PuncPipe, PuncAssign, PuncArrow, PuncLParen:
		return true
	case TokIdent:
		return p.Str == "as"
	}
	return false
}

// startsValue reports a token after which an `if` or `do` is an expression.
func startsValue(k TokenKind) bool {
	switch k {
	case PuncAssign, PuncLParen, PuncComma, PuncLBracket, PuncColon, PuncQuestion, KwReturn,
		PuncNullish, PuncOr, PuncAnd, PuncPipe, PuncPipeGt:
		return true
	}
	_, ok := compound[k]
	return ok
}

// normalizeString writes a string literal with double quotes.
func normalizeString(text string) string {
	if text[0] == '"' {
		return text
	}
	inner := text[1 : len(text)-1]
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(inner); i++ {
		switch c := inner[i]; {
		case c == '\\' && i+1 < len(inner):
			if inner[i+1] == '\'' {
				b.WriteByte('\'')
			} else {
				b.WriteByte('\\')
				b.WriteByte(inner[i+1])
			}
			i++
		case c == '"':
			b.WriteString(`\"`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func (f *formatter) indentStr(n int) string { return strings.Repeat("  ", max(n, 0)) }

// commentText renders a comment placed at the given indent.
func (f *formatter) commentText(c Comment, indent int) string {
	if !c.Block {
		return strings.TrimRight(c.Text, " \t\r")
	}
	lines := strings.Split(c.Text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r")
	}
	if len(lines) == 1 {
		return lines[0]
	}
	star := true
	for _, l := range lines[1:] {
		if !strings.HasPrefix(strings.TrimLeft(l, " \t"), "*") {
			star = false
		}
	}
	if star {
		for i := 1; i < len(lines); i++ {
			lines[i] = f.indentStr(indent) + " " + strings.TrimLeft(lines[i], " \t")
		}
	}
	return strings.Join(lines, "\n")
}

// nextToken is the index of the first token at or after item k.
func (f *formatter) nextToken(k int) int {
	for ; k < len(f.items); k++ {
		if f.items[k].tok >= 0 {
			return f.items[k].tok
		}
	}
	return len(f.toks) - 1
}

func (f *formatter) run() {
	for k, it := range f.items {
		if it.tok >= 0 && f.removed[it.tok] {
			continue
		}
		newLine := f.last == nil || it.line > f.last.endLine
		if newLine && f.last != nil {
			f.out.WriteByte('\n')
			if it.line-f.last.endLine >= 2 && !f.noBlankBefore(it) {
				f.out.WriteByte('\n')
			}
		}
		if it.tok < 0 {
			f.emitComment(k, it, newLine)
			continue
		}
		f.emitToken(it, newLine)
	}
}

// noBlankBefore reports that a blank line cannot go before the item: it
// would sit right after an opener or right before a closer.
func (f *formatter) noBlankBefore(it fmtItem) bool {
	if isOpener(f.last.kind) && !f.last.comment {
		return true
	}
	return it.tok >= 0 && isCloser(f.toks[it.tok].Kind)
}

func (f *formatter) emitComment(k int, it fmtItem, newLine bool) {
	if newLine {
		ind := f.indentFor(f.nextToken(k), true)
		f.curIndent = ind
		f.out.WriteString(f.indentStr(ind))
		f.out.WriteString(f.commentText(it.cm, ind))
	} else {
		if f.last != nil && !(f.last.kind == PuncLParen || f.last.kind == PuncLBracket) {
			f.out.WriteByte(' ')
		}
		f.out.WriteString(f.commentText(it.cm, f.curIndent))
	}
	f.last = &emitted{comment: true, endLine: it.endLine, text: "/"}
}

func (f *formatter) emitToken(it fmtItem, newLine bool) {
	ti := it.tok
	t := f.toks[ti]
	r := f.roleOf(ti)
	text := t.Text
	if t.Kind == TokString {
		text = normalizeString(text)
	}
	if newLine {
		ind := f.indentFor(ti, false)
		f.curIndent = ind
		f.out.WriteString(f.indentStr(ind))
	} else if f.needSpace(ti, r, text) {
		f.out.WriteByte(' ')
	}
	f.out.WriteString(text)

	e := &emitted{kind: t.Kind, text: text, role: r, endLine: it.endLine}
	f.apply(t, e, f.lastTok)
	f.last, f.lastTok = e, e
}

// apply updates the bracket stack for the token just written.
func (f *formatter) apply(t Token, e *emitted, lt *emitted) {
	switch t.Kind {
	case KwIf, KwElse, KwDo:
		// ponytail: an if/do is an expression when a value is expected
		// before it, and `else` follows its then-block; a statement after
		// '=>' reads as a statement. The '}' of an expression is a value.
		switch {
		case lt == nil:
		case t.Kind == KwElse:
			e.exprStart = lt.valueBrace
		default:
			e.exprStart = startsValue(lt.kind) || (lt.kind == KwElse && lt.exprStart)
		}
		if t.Kind == KwDo {
			f.doStack = append(f.doStack, len(f.stack))
		}
	case KwWhile:
		if n := len(f.doStack); n > 0 && f.doStack[n-1] == len(f.stack) {
			f.doStack = f.doStack[:n-1]
			e.doWhile = true
		}
	case PuncLParen:
		b := bracket{open: t.Kind, indent: f.curIndent}
		if lt != nil {
			b.hdr = lt.kind == KwIf || lt.kind == KwFor || (lt.kind == KwWhile && !lt.doWhile)
			b.hdrExpr = lt.kind == KwIf && lt.exprStart
			b.swHdr = lt.kind == KwSwitch
		}
		f.stack = append(f.stack, b)
	case PuncLBrace:
		b := bracket{open: t.Kind, indent: f.curIndent}
		if lt != nil {
			b.sw = lt.kind == PuncRParen && lt.switchEnd
			b.val = startsValue(lt.kind) || (lt.exprStart && (lt.kind == KwElse || lt.kind == KwDo || lt.kind == PuncRParen))
		}
		f.stack = append(f.stack, b)
	case PuncLBracket, TokTemplateHead:
		f.stack = append(f.stack, bracket{open: t.Kind, indent: f.curIndent})
	case TokTemplateMiddle:
		f.top().tern = 0
	case PuncRParen, PuncRBracket, PuncRBrace, TokTemplateTail:
		b := f.top()
		e.valueBrace = b.val
		e.exprStart = b.hdrExpr && t.Kind == PuncRParen
		e.switchEnd = b.swHdr && t.Kind == PuncRParen
		f.stack = f.stack[:len(f.stack)-1]
	case PuncQuestion:
		if e.role == roleCondQ {
			f.top().tern++
		}
	case PuncColon:
		if e.role == roleCondColon {
			f.top().tern--
		}
	}
}

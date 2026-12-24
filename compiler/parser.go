package compiler

import "strings"

// Binding powers for infix operators, from loosest to tightest, matching the
// production order in spec/grammar.ebnf. Assignment is handled separately
// because it is right-associative and needs an lvalue.
var precedence = map[TokenKind]int{
	PuncNullish: 1,
	PuncOr:      2,
	PuncAnd:     3,

	PuncPipe:  4, // bitwise or
	PuncCaret: 5,
	PuncAmp:   6,

	PuncStrictEq: 7,
	PuncStrictNe: 7,

	PuncLt: 8,
	PuncLe: 8,
	PuncGt: 8,
	PuncGe: 8,
	// instanceof binds like the relational operators, as in JavaScript.
	KwInstanceof: 8,

	PuncShl:  9,
	PuncShr:  9,
	PuncUshr: 9,

	PuncPlus:  10,
	PuncMinus: 10,

	PuncStar:    11,
	PuncSlash:   11,
	PuncPercent: 11,

	PuncStarStar: 12, // right-associative, see binary
}

// compound maps each compound assignment to the binary operator it applies.
var compound = map[TokenKind]TokenKind{
	PuncPlusAssign: PuncPlus, PuncMinusAssign: PuncMinus,
	PuncStarAssign: PuncStar, PuncSlashAssign: PuncSlash,
	PuncPercentAssign: PuncPercent, PuncStarStarAssign: PuncStarStar,
	PuncAndAssign: PuncAnd, PuncOrAssign: PuncOr, PuncNullishAssign: PuncNullish,
	PuncAmpAssign: PuncAmp, PuncPipeAssign: PuncPipe, PuncCaretAssign: PuncCaret,
	PuncShlAssign: PuncShl, PuncShrAssign: PuncShr, PuncUshrAssign: PuncUshr,
}

// shiftAt reads a shift operator that starts at token i: the lexer yields
// `<` and `>` one at a time, so that `Map<string, Array<number>>` closes its
// brackets, and adjacent ones with no gap join here. It returns the operator
// and how many tokens it takes, or 0 when tokens i.. are no shift.
func (p *parser) shiftAt(i int) (TokenKind, int) {
	adj := func(k int, kind TokenKind) bool {
		if k >= len(p.toks) || p.toks[k].Kind != kind {
			return false
		}
		a, b := p.toks[k-1], p.toks[k]
		return a.Line == b.Line && a.File == b.File && a.Col+len(a.Text) == b.Col
	}
	if i >= len(p.toks) {
		return 0, 0
	}
	switch p.toks[i].Kind {
	case PuncLt:
		if adj(i+1, PuncLt) {
			return PuncShl, 2
		}
		if adj(i+1, PuncLe) {
			return PuncShlAssign, 2
		}
	case PuncGt:
		switch {
		case adj(i+1, PuncGe):
			return PuncShrAssign, 2
		case adj(i+1, PuncGt) && adj(i+2, PuncGt):
			return PuncUshr, 3
		case adj(i+1, PuncGt) && adj(i+2, PuncGe):
			return PuncUshrAssign, 3
		case adj(i+1, PuncGt):
			return PuncShr, 2
		}
	}
	return 0, 0
}

// peekOp is the next operator token, with a joined shift as one token.
func (p *parser) peekOp() (Token, int) {
	t := p.peek()
	if k, n := p.shiftAt(p.i); n > 0 {
		t.Kind, t.Text = k, k.String()
		return t, n
	}
	return t, 1
}

type parser struct {
	file string
	// usings numbers the hidden names of `using` declarations (stage 43).
	usings int
	toks   []Token
	i      int
	// angles records the token indices of every '<' and '>' that delimit
	// type parameters or type arguments, for the formatter: only the parser
	// can tell `f<T>(x)` from `a < b > (c)`.
	angles map[int]bool
	// std marks a standard-library source, where `native` declarations and
	// optional parameters on functions are allowed; native is the key of the
	// declaration being parsed.
	std    bool
	native string
	// decl marks a declaration file (.d.tsv, stage 39b): `declare` may
	// precede a declaration and a function or method has no body.
	decl bool
	// decs are the decorators read before a class, waiting for its
	// declaration; methodParams is set while the parameters of a method or
	// constructor are parsed, the only place a parameter may be decorated.
	decs         []*Decorator
	methodParams bool
	// pending holds the statements after the first of a destructuring
	// declaration, for the statement list around it to take (take).
	pending []Stmt
	// hidden counts the hidden variables destructuring adds (hiddenName).
	hidden int
	// noDefaults is set while the members of an object type are parsed,
	// where a parameter has no default.
	noDefaults bool
	// restOK is set just before the parameters of a function, an arrow, a
	// method, a constructor or a function type are parsed: where a rest
	// parameter may be written.
	restOK bool
	// depth is how many expressions, statements and types the parser is
	// inside of; past maxNesting it is an error, so the checker, codegen and
	// formatter (which walk the AST recursively) never see a tree deeper than
	// that.
	depth int
}

// maxNesting is the deepest nesting of expressions, statements and types the
// parser accepts (spec/grammar: nesting limit).
const maxNesting = 1000

// nest enters one level of nesting; every success is paired with p.depth--.
func (p *parser) nest() error {
	if p.depth >= maxNesting {
		return p.errorAt(p.peek(), "nesting is too deep: more than %d levels of expressions, statements or types", maxNesting)
	}
	p.depth++
	return nil
}

// angle consumes a '<' or '>' of a type list and records it.
func (p *parser) angle(k TokenKind) error {
	if k == PuncGt && p.at(PuncGe) {
		// `Box<Box<number>>= x`: the '>' closes the list, the '=' stays.
		t := &p.toks[p.i]
		t.Kind, t.Text, t.Str, t.Col = PuncAssign, "=", "=", t.Col+1
		return nil
	}
	if !p.at(k) {
		_, err := p.expect(k)
		return err
	}
	if p.angles != nil {
		p.angles[p.i] = true
	}
	p.advance()
	return nil
}

// Parse builds the AST for a source file. It reports the first syntax error it
// finds; there is no error recovery in the MVP.
func Parse(source, file string) (*File, error) {
	f, _, err := parseWithAngles(source, file)
	return f, err
}

// parseWithAngles parses like Parse and also returns the token indices of
// every type-list '<' and '>', which the formatter needs.
func parseWithAngles(source, file string) (*File, map[int]bool, error) {
	return parseMode(source, file, strings.HasSuffix(file, DeclSuffix))
}

// parseDecl parses the declarations of a unit (stage 55b): declaration mode
// whatever the file is called, since the unit stands for a source file.
func parseDecl(source, file string) (*File, error) {
	f, _, err := parseMode(source, file, true)
	return f, err
}

func parseMode(source, file string, decl bool) (*File, map[int]bool, error) {
	toks, comments, err := tokenize(source, file)
	if err != nil {
		return nil, nil, err
	}
	p := &parser{file: file, toks: toks, angles: map[int]bool{}, std: isStdFile(file), decl: decl}
	f, err := p.parseFile()
	if f != nil {
		ds := docComments(toks, comments)
		f.docs, f.docAt, f.pkgDoc, f.pkgAt = ds.text, ds.at, ds.pkg, ds.pkgAt
	}
	return f, p.angles, err
}

// parseFile parses the whole token stream into a File.
func (p *parser) parseFile() (*File, error) {
	toks := p.toks
	file := p.file

	out := &File{Name: file, UsesErrors: usesErrors(toks), UsesAsync: usesAsync(toks), UsesStd: usesStd(toks)}
	// Promises reject with Errors, so async code needs the Error prelude too.
	out.UsesErrors = out.UsesErrors || out.UsesAsync || len(out.UsesStd) > 0
	for !p.at(TokEOF) {
		start, n := p.i, countDecls(out)
		if err := p.topDecl(out); err != nil {
			return nil, err
		}
		out.items = append(out.items, newTopItem(out, n, start, p.i))
	}
	return out, nil
}

// topDecl parses one top-level declaration or statement into out.
func (p *parser) topDecl(out *File) error {
	if p.decl && p.atDeclare() {
		p.advance()
	}
	switch {
	case p.at(KwImport):
		return p.importDecl(out)
	case p.at(KwExport):
		return p.exportDecl(out)
	case p.atNative():
		return p.nativeDecl(out)
	case p.at(PuncAt):
		return p.decoratedDecl(out)
	case p.at(KwFunction) || p.atAsyncFunction():
		fn, err := p.funcDecl()
		if err != nil {
			return err
		}
		out.Funcs = append(out.Funcs, fn)
	case p.atGenericArrow():
		fn, err := p.genericArrowDecl()
		if err != nil {
			return err
		}
		out.Funcs = append(out.Funcs, fn)
	case p.atAlias():
		a, err := p.aliasDecl()
		if err != nil {
			return err
		}
		out.Aliases = append(out.Aliases, a)
	case p.at(KwInterface):
		d, err := p.interfaceDecl()
		if err != nil {
			return err
		}
		out.Interfaces = append(out.Interfaces, d)
	case p.atTrait():
		d, err := p.traitDecl()
		if err != nil {
			return err
		}
		out.Interfaces = append(out.Interfaces, d)
	case p.atImpl():
		d, err := p.implDecl()
		if err != nil {
			return err
		}
		out.Impls = append(out.Impls, d)
	case p.atExtension():
		d, err := p.extensionDecl()
		if err != nil {
			return err
		}
		out.Extensions = append(out.Extensions, d)
		out.Funcs = append(out.Funcs, d.Funcs...)
	case p.atEnum():
		d, err := p.enumDecl()
		if err != nil {
			return err
		}
		out.Enums = append(out.Enums, d)
	case p.atRecord():
		return p.recordDecl(out)
	case p.atClass():
		start := p.i
		d, err := p.classDecl()
		if err != nil {
			return err
		}
		if err := p.noGenericDecorators(d); err != nil {
			return err
		}
		out.Classes = append(out.Classes, d)
		if len(d.TypeParams) > 0 {
			// A generic class is a template: each instance parses
			// these tokens again (spec/types.md section 6).
			d.Toks = p.capture(start)
			break
		}
		// The class stands among the statements where its static fields
		// are initialized.
		out.Stmts = append(out.Stmts, &ClassStmt{Decl: d})
	default:
		s, err := p.statement()
		if err != nil {
			return err
		}
		out.Stmts = append(out.Stmts, p.take(s)...)
	}
	return nil
}

// usesErrors reports a token that needs the Error prelude.
func usesErrors(toks []Token) bool {
	for _, t := range toks {
		if t.Kind == KwTry || t.Kind == KwThrow || (t.Kind == TokIdent && (preludeClasses[t.Str] || t.Str == "using")) {
			return true
		}
	}
	return false
}

// usesAsync reports a token that needs the async prelude: the keywords, or
// the name of something it declares.
func usesAsync(toks []Token) bool {
	for _, t := range toks {
		if t.Kind == KwAsync || t.Kind == KwAwait || (t.Kind == TokIdent && asyncNames[t.Str]) {
			return true
		}
	}
	return false
}

// atAlias recognizes `type Name`. `type` stays a contextual keyword, as in
// TypeScript, so `type = 1` still assigns to a variable called type.
func (p *parser) atAlias() bool {
	t, next := p.peek(), p.ahead(1)
	return t.Kind == TokIdent && t.Str == "type" && (next.Kind == TokIdent || typeKeywords[next.Kind])
}

func (p *parser) aliasDecl() (*AliasDecl, error) {
	kw := p.advance()
	name := p.advance()
	var params []TypeParam
	if p.at(PuncLt) {
		var err error
		if params, err = p.typeParams(); err != nil {
			return nil, err
		}
	}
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
	return &AliasDecl{Pos: posOf(kw), Name: name.Text, NamePos: posOf(name), TypeParams: params, Type: ty}, p.endStmt()
}

// --- token helpers ---

func (p *parser) peek() Token { return p.toks[p.i] }

// ahead is the token n places after the current one, or the final EOF when
// that runs past the end. Every lookahead goes through it: a file that ends
// in the middle of a construct must give a diagnostic, never an index panic.
func (p *parser) ahead(n int) Token {
	if p.i+n >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[p.i+n]
}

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
	file := p.file
	if t.File != 0 {
		file = fileName(t.File)
	}
	return newError(file, t.Line, t.Col, format, args...)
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

// atAsyncFunction recognizes `async function`.
func (p *parser) atAsyncFunction() bool {
	return p.at(KwAsync) && p.ahead(1).Kind == KwFunction
}

func (p *parser) funcDecl() (*FuncDecl, error) {
	start := p.i
	async := p.accept(KwAsync)
	fn, err := p.function(true)
	if err == nil {
		fn.Async = async
	}
	if err == nil && len(fn.TypeParams) > 0 {
		fn.Toks = p.capture(start)
	}
	return fn, err
}

// capture copies the tokens from index start to the current one, ending in
// EOF tokens, so a generic declaration can be parsed again per instance.
func (p *parser) capture(start int) []Token {
	toks := append([]Token{}, p.toks[start:p.i]...)
	last := toks[len(toks)-1]
	for i := 0; i < 3; i++ {
		toks = append(toks, Token{Kind: TokEOF, Line: last.Line, Col: last.Col, File: last.File})
	}
	return toks
}

// typeParams parses `<T extends Bound = Default, U>`. A parameter without a
// default cannot follow one with a default.
func (p *parser) typeParams() ([]TypeParam, error) {
	if err := p.angle(PuncLt); err != nil {
		return nil, err
	}
	var out []TypeParam
	for {
		name, err := p.expect(TokIdent)
		if err != nil {
			return nil, err
		}
		tp := TypeParam{Pos: posOf(name), Name: name.Str}
		for _, prev := range out {
			if prev.Name == tp.Name {
				return nil, p.errorAt(name, "duplicate type parameter %s", strQuote(tp.Name))
			}
		}
		if p.accept(KwExtends) {
			if tp.Extends, err = p.typeAnnotation(); err != nil {
				return nil, err
			}
		}
		if p.accept(PuncAssign) {
			if tp.Default, err = p.typeAnnotation(); err != nil {
				return nil, err
			}
		} else if len(out) > 0 && out[len(out)-1].Default != nil {
			return nil, p.errorAt(name, "a required type parameter cannot follow one with a default")
		}
		out = append(out, tp)
		if !p.accept(PuncComma) {
			break
		}
	}
	if err := p.angle(PuncGt); err != nil {
		return nil, err
	}
	return out, nil
}

// typeArgList parses `<A, B>` after a name.
func (p *parser) typeArgList() ([]*TypeNode, error) {
	if err := p.angle(PuncLt); err != nil {
		return nil, err
	}
	var out []*TypeNode
	for {
		t, err := p.typeAnnotation()
		if err != nil {
			return nil, err
		}
		out = append(out, t)
		if !p.accept(PuncComma) {
			break
		}
	}
	if err := p.angle(PuncGt); err != nil {
		return nil, err
	}
	return out, nil
}

// atGenericArrow recognizes `const name = <`, the only place a generic arrow
// function may be written.
func (p *parser) atGenericArrow() bool {
	return p.at(KwConst) && p.ahead(1).Kind == TokIdent && p.ahead(2).Kind == PuncAssign &&
		p.ahead(3).Kind == PuncLt
}

// genericArrowDecl parses `const id = <T>(x: T): T => body` as a generic
// function named id: with no dynamic `this`, an arrow and a function differ
// only in spelling.
func (p *parser) genericArrowDecl() (*FuncDecl, error) {
	start := p.i
	kw := p.advance() // 'const'
	name := p.advance()
	p.advance() // '='
	fn := &FuncDecl{Pos: posOf(kw), Name: name.Str, NamePos: posOf(name), Arrow: true}
	var err error
	if fn.TypeParams, err = p.typeParams(); err != nil {
		return nil, err
	}
	if _, err := p.expect(PuncLParen); err != nil {
		return nil, err
	}
	p.restOK = true
	if fn.Params, err = p.params(true); err != nil {
		return nil, err
	}
	if _, err := p.expect(PuncColon); err != nil {
		return nil, err
	}
	if fn.Result, err = p.typeAnnotation(); err != nil {
		return nil, err
	}
	if _, err := p.expect(PuncArrow); err != nil {
		return nil, err
	}
	if p.at(PuncLBrace) {
		fn.Body, err = p.block()
	} else {
		fn.ExprBody, err = p.assignment()
	}
	if err != nil {
		return nil, err
	}
	bindParams(fn)
	fn.Toks = p.capture(start)
	return fn, p.endStmt()
}

// function parses `function name(params): T { ... }`. A declaration needs the
// name and annotated parameters; an expression may omit both, its parameters
// then taking their types from the context.
func (p *parser) function(isDecl bool) (*FuncDecl, error) {
	kw := p.advance() // 'function'
	fn := &FuncDecl{Pos: posOf(kw), Name: anonymous, NamePos: posOf(kw)}
	fn.Gen = p.accept(PuncStar)
	if isDecl || p.at(TokIdent) {
		name, err := p.expect(TokIdent)
		if err != nil {
			return nil, err
		}
		fn.Name, fn.NamePos = name.Str, posOf(name)
	}
	if p.at(PuncLt) {
		tps, err := p.typeParams()
		if err != nil {
			return nil, err
		}
		fn.TypeParams = tps
	}
	if _, err := p.expect(PuncLParen); err != nil {
		return nil, err
	}
	p.restOK = true
	params, err := p.params(isDecl)
	if err != nil {
		return nil, err
	}
	fn.Params = params

	// The return type is mandatory: inferring it would require whole-function
	// analysis before the checker runs. Only arrows infer theirs.
	if _, err := p.expect(PuncColon); err != nil {
		return nil, err
	}
	if fn.Result, err = p.typeAnnotation(); err != nil {
		return nil, err
	}
	if p.native != "" {
		fn.Native = p.native
		return fn, p.endStmt()
	}
	if p.decl && !p.at(PuncLBrace) {
		return p.externBody(fn)
	}

	if !p.at(PuncLBrace) {
		t := p.peek()
		return nil, p.errorAt(t, "expected %s to open the function body, found %s",
			strQuote("{"), describe(t))
	}
	if fn.Body, err = p.block(); err != nil {
		return nil, err
	}
	bindParams(fn)
	return fn, nil
}

// externBody ends a body-less function of a declaration file: the checker
// sees an empty body and skips it, the linker puts the library's code in its
// place.
func (p *parser) externBody(fn *FuncDecl) (*FuncDecl, error) {
	fn.Extern, fn.Linked, fn.Body = true, p.file, &Block{Pos: posOf(p.peek())}
	return fn, p.endStmt()
}

// anonymous names a function literal that is not bound to a name. Names in
// angle brackets never collide with a source identifier.
// topicName is the name `%` is bound under inside a pipe step.
const topicName = "%"

const anonymous = "<anonymous>"

// params parses a parameter list after its '(' up to and including the ')'.
// typed requires an annotation on every parameter.
func (p *parser) params(typed bool) ([]Param, error) { return p.paramList(typed, false) }

// paramList is params; ctor also accepts the modifiers that make a
// constructor parameter a property (`private x: number`).
func (p *parser) paramList(typed, ctor bool) ([]Param, error) {
	restOK := p.restOK || p.std
	p.restOK = false
	var params []Param
	if !p.at(PuncRParen) {
		for {
			var param Param
			if p.at(PuncAt) {
				if !p.methodParams {
					return nil, p.errorAt(p.peek(), "a decorator can only be placed on a parameter of a method or constructor")
				}
				decs, err := p.decorators()
				if err != nil {
					return nil, err
				}
				param.Decorators = decs
			}
			for ctor && (p.atModifier("public", "private", "protected", "readonly") || p.atModifierRest()) {
				m := p.advance()
				param.Property = true
				if m.Str == "readonly" {
					param.Readonly = true
				} else if m.Str != "public" {
					param.Access = m.Str
				}
			}
			if p.at(PuncEllipsis) {
				if !restOK {
					return nil, p.errorAt(p.peek(), "a rest parameter cannot be declared here; it is allowed on functions, arrows, methods, constructors and function types")
				}
				if param.Property {
					return nil, p.errorAt(p.peek(), "a constructor parameter property cannot be a rest parameter")
				}
				p.advance()
				param.Rest = true
			}
			var pname Token
			var err error
			if p.atPattern() {
				switch {
				case p.noDefaults:
					return nil, p.errorAt(p.peek(), "a parameter of a function type cannot be destructured; name it and give it a type")
				case param.Rest:
					return nil, p.errorAt(p.peek(), "a rest parameter cannot be destructured; take the array and destructure it in the body")
				case param.Property:
					return nil, p.errorAt(p.peek(), "a constructor parameter property cannot be destructured")
				}
				if pname, param.Bind, param.Text, err = p.paramPattern(); err != nil {
					return nil, err
				}
			} else if pname, err = p.expect(TokIdent); err != nil {
				return nil, err
			}
			param.Pos, param.Name = posOf(pname), pname.Str
			if p.at(PuncQuestion) {
				if p.noDefaults && !p.std {
					return nil, p.errorAt(p.peek(), "a parameter of a function type cannot be optional; write 'T | null'")
				}
				p.advance()
				param.Optional = true
			}
			if typed || p.at(PuncColon) {
				if _, err := p.expect(PuncColon); err != nil {
					return nil, err
				}
				if param.Type, err = p.typeAnnotation(); err != nil {
					return nil, err
				}
				if param.Type.isVoid() {
					return nil, p.errorAt(pname, "parameter %s cannot have type 'void'", strQuote(pname.Str))
				}
			}
			if isHidden(pname.Str) && (param.Optional || p.at(PuncAssign)) {
				return nil, p.errorAt(pname, "a destructured parameter cannot be optional or have a default value; give its fields defaults inside the pattern")
			}
			if param.Rest && (param.Optional || p.at(PuncAssign)) {
				return nil, p.errorAt(pname, "a rest parameter cannot be optional or have a default value")
			}
			if p.at(PuncAssign) {
				eq := p.advance()
				if p.noDefaults {
					return nil, p.errorAt(eq, "a parameter of a function type cannot have a default value; write it on the function")
				}
				if param.Optional {
					return nil, p.errorAt(eq, "a parameter cannot be both optional ('?') and have a default value")
				}
				if param.Default, err = p.defaultValue(); err != nil {
					return nil, err
				}
				param.Optional = true
			}
			if !param.Optional && !param.Rest && len(params) > 0 && params[len(params)-1].Optional {
				return nil, p.errorAt(pname, "a required parameter cannot follow an optional parameter or one with a default value")
			}
			if param.Rest && len(params) > 0 && params[len(params)-1].Optional && !p.std {
				return nil, p.errorAt(pname, "a function with a rest parameter cannot have optional parameters or parameters with a default value")
			}
			params = append(params, param)
			if !p.accept(PuncComma) {
				break
			}
			if param.Rest {
				return nil, p.errorAt(p.peek(), "a rest parameter must be the last parameter")
			}
		}
	}
	if _, err := p.expect(PuncRParen); err != nil {
		return nil, err
	}
	return params, nil
}

// atModifierRest recognizes a modifier before a rest parameter, which the
// parameter-property check then refuses: `constructor(public ...xs: T[])`.
func (p *parser) atModifierRest() bool {
	t := p.peek()
	if t.Kind != TokIdent || p.ahead(1).Kind != PuncEllipsis {
		return false
	}
	switch t.Str {
	case "public", "private", "protected", "readonly":
		return true
	}
	return false
}

// tryArrow parses an arrow function if one starts here. `(a, b)` is only an
// arrow's parameter list when `=>` follows, so the parenthesized form is
// parsed speculatively and abandoned, without an error, when it is not one.
func (p *parser) tryArrow() (Expr, bool, error) {
	// `async x => ...` and `async (x) => ...`; a lone `async` is not an
	// expression, so reaching it here without an arrow is an error later.
	async := false
	if p.at(KwAsync) {
		if next := p.ahead(1).Kind; next != TokIdent && next != PuncLParen {
			return nil, false, nil
		}
		save := p.i
		p.advance()
		async = true
		if !p.atArrow() {
			p.i = save
			return nil, false, nil
		}
	}
	start := p.peek()
	fn := &FuncDecl{Pos: posOf(start), Name: anonymous, NamePos: posOf(start), Arrow: true, Async: async}
	switch {
	case start.Kind == TokIdent && p.ahead(1).Kind == PuncArrow:
		p.advance()
		fn.Params = []Param{{Pos: posOf(start), Name: start.Str}}
	case start.Kind == PuncLParen:
		save := p.i
		p.advance()
		p.restOK = true
		params, err := p.params(false)
		if err == nil && p.accept(PuncColon) {
			fn.Result, err = p.typeAnnotation()
		}
		if err != nil || !p.at(PuncArrow) {
			p.i = save
			return nil, false, nil
		}
		fn.Params = params
	default:
		return nil, false, nil
	}
	p.advance() // '=>'
	var err error
	if p.at(PuncLBrace) {
		fn.Body, err = p.block()
	} else {
		fn.ExprBody, err = p.assignment()
	}
	if err != nil {
		return nil, true, err
	}
	bindParams(fn)
	return &FuncLit{Pos: fn.Pos, Fn: fn}, true, nil
}

// atArrow reports whether an arrow function starts here, without consuming
// anything: `x =>`, or a parenthesized parameter list, an optional result
// type and `=>`.
func (p *parser) atArrow() bool {
	save := p.i
	defer func() { p.i = save }()
	switch start := p.peek(); {
	case start.Kind == TokIdent:
		return p.ahead(1).Kind == PuncArrow
	case start.Kind == PuncLParen:
		p.advance()
		p.restOK = true
		if _, err := p.params(false); err != nil {
			return false
		}
		if p.accept(PuncColon) {
			if _, err := p.typeAnnotation(); err != nil {
				return false
			}
		}
		return p.at(PuncArrow)
	}
	return false
}

// nameLiteral gives an anonymous function literal the name it is bound to,
// as JavaScript does for `const f = () => 1`.
func nameLiteral(e Expr, name string) {
	if lit, ok := e.(*FuncLit); ok && lit.Fn.Name == anonymous {
		lit.Fn.Name = name
	}
}

// typeKeywords are the built-in type names that the lexer makes keywords.
var typeKeywords = map[TokenKind]bool{
	KwNumber: true, KwI32: true, KwI64: true, KwBoolean: true,
	KwString: true, KwNull: true, KwVoid: true,
}

// typeAnnotation parses `T { "|" T }`. Names are resolved by the checker,
// since an alias may be declared after its first use.
func (p *parser) typeAnnotation() (*TypeNode, error) {
	first, err := p.postfixType()
	if err != nil {
		return nil, err
	}
	if !p.at(PuncPipe) {
		return first, nil
	}
	node := &TypeNode{Pos: first.Pos, Members: []*TypeNode{first}}
	for p.accept(PuncPipe) {
		m, err := p.postfixType()
		if err != nil {
			return nil, err
		}
		node.Members = append(node.Members, m)
	}
	return node, nil
}

// postfixType parses `primaryType { "[" "]" }`.
func (p *parser) postfixType() (*TypeNode, error) {
	if err := p.nest(); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	return p.postfixTypeBody()
}

func (p *parser) postfixTypeBody() (*TypeNode, error) {
	if t := p.peek(); t.Kind == TokIdent && t.Str == "readonly" && p.ahead(1).Kind != PuncColon && p.ahead(1).Kind != PuncComma {
		p.advance()
		inner, err := p.postfixType()
		if err != nil {
			return nil, err
		}
		if inner.Elem == nil {
			return nil, p.errorAt(t, "'readonly' can only be applied to an array type, e.g. 'readonly number[]'")
		}
		inner.Readonly = true
		return inner, nil
	}
	if t := p.peek(); t.Kind == TokIdent && t.Str == "keyof" && p.startsType(p.ahead(1)) {
		p.advance()
		operand, err := p.postfixType()
		if err != nil {
			return nil, err
		}
		return &TypeNode{Pos: posOf(t), Keyof: operand}, nil
	}
	t, err := p.primaryType()
	if err != nil {
		return nil, err
	}
	for p.at(PuncLBracket) {
		if p.ahead(1).Kind == PuncRBracket {
			p.i += 2
			t = &TypeNode{Pos: t.Pos, Elem: t}
			continue
		}
		if p.peek().NewlineBefore {
			break
		}
		p.advance()
		key, err := p.typeAnnotation()
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(PuncRBracket); err != nil {
			return nil, err
		}
		t = &TypeNode{Pos: t.Pos, IndexObj: t, IndexKey: key}
	}
	return t, nil
}

// startsType tells the operator `keyof T` from a type named keyof.
func (p *parser) startsType(t Token) bool {
	switch t.Kind {
	case TokIdent, TokString, PuncLParen, PuncLBrace, PuncLBracket:
		return true
	}
	return typeKeywords[t.Kind]
}

// primaryType parses a name, `Array<T>` or a parenthesized type.
func (p *parser) primaryType() (*TypeNode, error) {
	t := p.peek()
	switch {
	case t.Kind == PuncLParen && p.atFuncType():
		return p.funcType()
	case t.Kind == PuncLParen:
		p.advance()
		inner, err := p.typeAnnotation()
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(PuncRParen); err != nil {
			return nil, err
		}
		return inner, nil
	case t.Kind == TokIdent && t.Str == "Array" && p.ahead(1).Kind == PuncLt:
		p.advance()
		if err := p.angle(PuncLt); err != nil {
			return nil, err
		}
		elem, err := p.typeAnnotation()
		if err != nil {
			return nil, err
		}
		if err := p.angle(PuncGt); err != nil {
			return nil, err
		}
		return &TypeNode{Pos: posOf(t), Elem: elem}, nil
	case t.Kind == PuncLBracket:
		return p.tupleType()
	case t.Kind == TokIdent && p.ahead(1).Kind == PuncLt:
		p.advance()
		args, err := p.typeArgList()
		if err != nil {
			return nil, err
		}
		return &TypeNode{Pos: posOf(t), Name: t.Str, Args: args}, nil
	case t.Kind == TokIdent && p.ahead(1).Kind == PuncDot && p.ahead(2).Kind == TokIdent:
		name := p.qualifiedName()
		node := &TypeNode{Pos: posOf(t), Name: name}
		if p.at(PuncLt) {
			args, err := p.typeArgList()
			if err != nil {
				return nil, err
			}
			node.Args = args
		}
		return node, nil
	case t.Kind == PuncLBrace:
		props, err := p.typeMembers()
		if err != nil {
			return nil, err
		}
		return &TypeNode{Pos: posOf(t), IsObject: true, Props: props}, nil
	case t.Kind == TokString || t.Kind == TokNumber || t.Kind == KwTrue || t.Kind == KwFalse ||
		(t.Kind == PuncMinus && p.ahead(1).Kind == TokNumber):
		return &TypeNode{Pos: posOf(t), Literal: p.literalTypeExpr()}, nil
	case typeKeywords[t.Kind]:
		p.advance()
		return &TypeNode{Pos: posOf(t), Name: t.Text}, nil
	case t.Kind == TokIdent:
		p.advance()
		return &TypeNode{Pos: posOf(t), Name: t.Str}, nil
	default:
		return nil, p.errorAt(t, "expected a type, found %s", describe(t))
	}
}

// tupleType parses `[A, B]` or `[x: A, y: B]`; the labels document the
// positions and are otherwise ignored, as in TypeScript.
func (p *parser) tupleType() (*TypeNode, error) {
	open := p.advance() // '['
	node := &TypeNode{Pos: posOf(open), IsTuple: true}
	for !p.accept(PuncRBracket) {
		if p.at(PuncEllipsis) {
			return nil, p.errorAt(p.peek(), "rest elements in tuple types are not supported yet")
		}
		if p.at(TokIdent) && p.ahead(1).Kind == PuncColon {
			p.i += 2
		}
		elem, err := p.typeAnnotation()
		if err != nil {
			return nil, err
		}
		if p.at(PuncQuestion) {
			return nil, p.errorAt(p.peek(), "optional tuple elements are not supported yet")
		}
		node.Tuple = append(node.Tuple, elem)
		if !p.accept(PuncComma) && !p.at(PuncRBracket) {
			return nil, p.errorAt(p.peek(), "expected ',' or ']' in the tuple type, found %s", describe(p.peek()))
		}
	}
	return node, nil
}

// literalTypeExpr consumes the literal of a literal type: a string, a
// number (possibly negative), true or false.
func (p *parser) literalTypeExpr() Expr {
	t := p.advance()
	switch t.Kind {
	case TokString:
		return &StringLit{Pos: posOf(t), Value: t.Str}
	case KwTrue, KwFalse:
		return &BoolLit{Pos: posOf(t), Value: t.Kind == KwTrue}
	case PuncMinus:
		return &NumberLit{Pos: posOf(t), Value: -p.advance().Num}
	}
	return &NumberLit{Pos: posOf(t), Value: t.Num}
}

// atFuncType recognizes the start of `() => T` or `(name: T, ...) => T`,
// and the TypeScript mistake `(x) => T`, so funcType can say that a name
// needs its type.
func (p *parser) atFuncType() bool {
	next, after := p.ahead(1), p.ahead(2)
	if next.Kind == PuncRParen || next.Kind == PuncEllipsis {
		return true
	}
	if next.Kind != TokIdent {
		return false
	}
	return after.Kind == PuncColon || after.Kind == PuncComma ||
		(after.Kind == PuncRParen && p.ahead(3).Kind == PuncArrow)
}

// funcType parses `(a: A, b: B) => R`. The names document the parameters and
// are otherwise ignored. R extends as far as a type can, as in TypeScript, so
// `() => number | null` returns a nullable number.
func (p *parser) funcType() (*TypeNode, error) {
	open := p.advance() // '('
	node := &TypeNode{Pos: posOf(open), IsFunc: true}
	saved := p.noDefaults
	p.noDefaults = true
	p.restOK = true
	params, err := p.params(true)
	p.noDefaults = saved
	if err != nil {
		return nil, err
	}
	for _, prm := range params {
		node.Params = append(node.Params, prm.Type)
		node.Rest = prm.Rest
	}
	if _, err := p.expect(PuncArrow); err != nil {
		return nil, err
	}
	if node.Result, err = p.typeAnnotation(); err != nil {
		return nil, err
	}
	return node, nil
}

// --- statements ---

func (p *parser) block() (*Block, error) {
	open, err := p.expect(PuncLBrace)
	if err != nil {
		return nil, err
	}
	b := &Block{Pos: posOf(open)}
	if err := p.stmtsInto(b, open); err != nil {
		return nil, err
	}
	b.End = posOf(p.advance()) // '}'
	return b, nil
}

// stmtsInto parses statements up to the closing '}' (not consumed). A
// `defer` makes the statements after it the body of a `try` whose `finally`
// is the deferred code, so deferred code runs last-in first-out on every way
// out, through the existing finally machinery (spec/types.md section 16).
func (p *parser) stmtsInto(b *Block, open Token) error {
	for !p.at(PuncRBrace) {
		if p.at(TokEOF) {
			return newError(p.file, open.Line, open.Col, "unterminated block, missing %s", strQuote("}"))
		}
		if p.atUsing() {
			return p.usingStmt(b, open)
		}
		if p.atDefer() {
			kw := p.advance()
			deferred, err := p.deferBody()
			if err != nil {
				return err
			}
			rest := &Block{Pos: posOf(kw)}
			if err := p.stmtsInto(rest, open); err != nil {
				return err
			}
			b.Stmts = append(b.Stmts, &Try{Pos: posOf(kw), Block: rest, Finally: deferred})
			return nil
		}
		s, err := p.statement()
		if err != nil {
			return err
		}
		b.Stmts = append(b.Stmts, p.take(s)...)
	}
	return nil
}

// atDefer recognizes the `defer` statement. `defer` stays a contextual word:
// it starts a statement only when an operand or a block follows it on the
// same line, so a variable called `defer` keeps working.
func (p *parser) atDefer() bool {
	t, next := p.peek(), p.ahead(1)
	if t.Kind != TokIdent || t.Str != "defer" || next.Line != t.Line {
		return false
	}
	switch next.Kind {
	case TokIdent, KwAwait, KwThis, KwNew, KwSuper, PuncLBrace:
		return true
	}
	return false
}

// deferBody parses what follows `defer`: a block, or one expression.
func (p *parser) deferBody() (*Block, error) {
	if p.at(PuncLBrace) {
		return p.block()
	}
	pos := posOf(p.peek())
	e, err := p.expression()
	if err != nil {
		return nil, err
	}
	return &Block{Pos: pos, Stmts: []Stmt{&ExprStmt{Pos: pos, Expr: e}}}, p.endStmt()
}

func (p *parser) statement() (Stmt, error) {
	if err := p.nest(); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	if p.atUsing() { // stmtsInto takes the ones that stand in a block
		return nil, p.errorAt(p.peek(), "'using' is only allowed directly in a block ({ ... }), not at the top level of a file or as the body of if, for or while")
	}
	return p.statementBody()
}

func (p *parser) statementBody() (Stmt, error) {
	switch p.peek().Kind {
	case PuncSemi:
		// The empty statement (spec/grammar.ebnf emptyStmt), as after a
		// `try { } finally { };`: an empty block does the same and needs
		// no node of its own.
		t := p.advance()
		return &Block{Pos: posOf(t)}, nil
	case KwLet, KwConst:
		if k := p.ahead(1).Kind; k == PuncLBracket || k == PuncLBrace {
			kw := p.advance()
			stmts, err := p.patternDecl(kw)
			if err != nil {
				return nil, err
			}
			p.pending = stmts[1:]
			return stmts[0], p.endStmt()
		}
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
	case KwSwitch:
		return p.switchStmt()
	case KwThrow:
		return p.throwStmt()
	case KwTry:
		return p.tryStmt()
	case KwDo:
		return p.doWhileStmt()
	case KwImport:
		if p.ahead(1).Kind == PuncLParen || p.ahead(1).Kind == PuncDot {
			return nil, p.errorAt(p.peek(), "dynamic import is not supported; use a static 'import' at the top of the file")
		}
		return nil, p.errorAt(p.peek(), "'import' is only allowed at the top level of a file")
	case KwExport:
		return nil, p.errorAt(p.peek(), "'export' is only allowed at the top level of a file")
	case PuncAt:
		return nil, p.errorAt(p.peek(), "a decorator can only be placed on a class, a method, a field or a parameter of a method or constructor")
	case KwBreak:
		t := p.advance()
		return &Break{Pos: posOf(t)}, p.endStmt()
	case KwContinue:
		t := p.advance()
		return &Continue{Pos: posOf(t)}, p.endStmt()
	case KwFunction, KwAsync:
		if p.at(KwAsync) && !p.atAsyncFunction() {
			return p.exprStmt()
		}
		fn, err := p.funcDecl()
		if err != nil {
			return nil, err
		}
		if len(fn.TypeParams) > 0 {
			return nil, newError(p.file, fn.TypeParams[0].Pos.Line, fn.TypeParams[0].Pos.Col,
				"a generic function must be declared at top level")
		}
		return &FuncStmt{Fn: fn}, nil
	default:
		switch {
		case p.atAlias():
			return nil, p.errorAt(p.peek(), "type aliases must be declared at top level")
		case p.atClass():
			return nil, p.errorAt(p.peek(), "classes must be declared at top level")
		case p.atRecord():
			return nil, p.errorAt(p.peek(), "records must be declared at top level")
		case p.atEnum():
			return nil, p.errorAt(p.peek(), "enums must be declared at top level")
		case p.at(KwInterface):
			return nil, p.errorAt(p.peek(), "interfaces must be declared at top level")
		}
		return p.exprStmt()
	}
}

// varDecl parses a declaration without its terminating semicolon, so the `for`
// initializer can reuse it.
func (p *parser) varDecl() (*VarDecl, error) {
	return p.varDeclFrom(p.advance()) // 'let' or 'const'
}

func (p *parser) varDeclFrom(kw Token) (*VarDecl, error) {
	if p.at(PuncLBracket) || p.at(PuncLBrace) {
		return nil, p.errorAt(p.peek(), "destructuring is not supported in the initializer of a 'for' loop; declare each variable on its own")
	}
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
	if p.decl && declared != nil && !p.at(PuncAssign) {
		return &VarDecl{Pos: posOf(kw), Name: name.Str, NamePos: posOf(name), Declared: declared,
			Value: &NullLit{Pos: posOf(name)}, IsConst: kw.Kind == KwConst, Extern: true, Linked: p.file}, nil
	}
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
	nameLiteral(value, name.Str)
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
	then, err := p.single()
	if err != nil {
		return nil, err
	}
	// `else` binds to the nearest `if`: this returns before any outer if can
	// consume the token.
	var elseStmt Stmt
	if p.accept(KwElse) {
		elseStmt, err = p.single()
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
	body, err := p.single()
	if err != nil {
		return nil, err
	}
	return &While{Pos: posOf(kw), Cond: cond, Body: body}, nil
}

func (p *parser) forStmt() (Stmt, error) {
	kw := p.advance()
	isAwait := p.accept(KwAwait)
	if _, err := p.expect(PuncLParen); err != nil {
		return nil, err
	}

	if p.atForOf() {
		s, err := p.forOf(kw)
		if f, ok := s.(*ForOf); ok {
			f.Await = isAwait
		}
		return s, err
	}
	if isAwait {
		return nil, p.errorAt(p.peek(), "'for await' needs the form 'for await (const x of iterable)'")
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

	body, err := p.single()
	if err != nil {
		return nil, err
	}
	f.Body = body
	return f, nil
}

// atForOf recognizes `let x of` / `const x of` and, with a destructuring
// pattern, `const [a, b] of`. `of` stays a contextual keyword, as in
// TypeScript.
func (p *parser) atForOf() bool {
	k := p.peek().Kind
	if (k != KwLet && k != KwConst) || p.i+2 >= len(p.toks) {
		return false
	}
	if open := p.ahead(1).Kind; open == PuncLBracket || open == PuncLBrace {
		depth := 0
		for i := p.i + 1; i < len(p.toks); i++ {
			switch p.toks[i].Kind {
			case PuncLBracket, PuncLBrace, PuncLParen:
				depth++
			case PuncRBracket, PuncRBrace, PuncRParen:
				if depth--; depth == 0 {
					of := p.toks[min(i+1, len(p.toks)-1)]
					return of.Kind == TokIdent && of.Str == "of"
				}
			case TokEOF:
				return false
			}
		}
		return false
	}
	name, of := p.ahead(1), p.ahead(2)
	return name.Kind == TokIdent && of.Kind == TokIdent && of.Str == "of"
}

// forOf parses the rest of `for (const x of xs) body`, after the '('.
func (p *parser) forOf(kw Token) (Stmt, error) {
	decl := p.advance()
	var name Token
	var bound []Stmt
	if p.atPattern() {
		pat, err := p.bindPattern(false)
		if err != nil {
			return nil, err
		}
		name = Token{Kind: TokIdent, Str: p.hiddenName("d"), Line: pat.Pos.Line, Col: pat.Pos.Col, File: pat.Pos.File}
		l := &lowering{p: p, isConst: decl.Kind == KwConst}
		l.pattern(pat, name.Str)
		bound = l.stmts
	} else {
		name = p.advance()
	}
	p.advance() // 'of'
	iter, err := p.expression()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(PuncRParen); err != nil {
		return nil, err
	}
	body, err := p.single()
	if err != nil {
		return nil, err
	}
	if len(bound) > 0 {
		// The names are declared in the loop body's own scope, so a
		// redeclaration in it is an error.
		if blk, ok := body.(*Block); ok {
			blk.Stmts = append(bound, blk.Stmts...)
		} else {
			body = &Block{Pos: posOf(kw), Stmts: append(bound, body)}
		}
	}
	return &ForOf{
		Pos: posOf(kw), Name: name.Str, NamePos: posOf(name),
		IsConst: decl.Kind == KwConst || bound != nil, Iter: iter, Body: body,
	}, nil
}

// throwStmt parses `throw e;`. As in JavaScript, the value must start on
// the same line as `throw`.
func (p *parser) throwStmt() (Stmt, error) {
	kw := p.advance()
	if p.peek().NewlineBefore || p.at(PuncSemi) || p.at(PuncRBrace) || p.at(TokEOF) {
		return nil, p.errorAt(kw, "'throw' needs a value on the same line, e.g. 'throw new Error(\"failed\")'")
	}
	v, err := p.expression()
	if err != nil {
		return nil, err
	}
	return &Throw{Pos: posOf(kw), Value: v}, p.endStmt()
}

// tryStmt parses `try { } catch (e[: T]) { } finally { }`; the binding and
// either clause may be omitted, but not both clauses.
func (p *parser) tryStmt() (Stmt, error) {
	kw := p.advance()
	if !p.at(PuncLBrace) {
		return nil, p.errorAt(p.peek(), "expected '{' after 'try', found %s", describe(p.peek()))
	}
	block, err := p.block()
	if err != nil {
		return nil, err
	}
	t := &Try{Pos: posOf(kw), Block: block}
	for p.at(KwCatch) {
		kwc := p.advance()
		cl := &CatchClause{Pos: posOf(kwc)}
		if p.accept(PuncLParen) {
			if p.at(PuncLBracket) || p.at(PuncLBrace) {
				return nil, p.errorAt(p.peek(), "destructuring is not supported yet; bind the error to a name")
			}
			name, err := p.expect(TokIdent)
			if err != nil {
				return nil, err
			}
			cl.Name, cl.NamePos = name.Str, posOf(name)
			if p.accept(PuncColon) {
				if cl.Declared, err = p.typeAnnotation(); err != nil {
					return nil, err
				}
			}
			if _, err := p.expect(PuncRParen); err != nil {
				return nil, err
			}
		}
		if !p.at(PuncLBrace) {
			return nil, p.errorAt(p.peek(), "expected '{' to open the catch block, found %s", describe(p.peek()))
		}
		if cl.Body, err = p.block(); err != nil {
			return nil, err
		}
		if t.Catch == nil {
			t.Name, t.NamePos, t.Declared, t.Catch = cl.Name, cl.NamePos, cl.Declared, cl.Body
		} else {
			t.More = append(t.More, cl)
		}
	}
	if p.accept(KwFinally) {
		if !p.at(PuncLBrace) {
			return nil, p.errorAt(p.peek(), "expected '{' to open the finally block, found %s", describe(p.peek()))
		}
		if t.Finally, err = p.block(); err != nil {
			return nil, err
		}
	}
	if t.Catch == nil && t.Finally == nil {
		return nil, p.errorAt(p.peek(), "'try' needs a 'catch' or a 'finally' clause, found %s", describe(p.peek()))
	}
	return t, nil
}

// doWhileStmt parses `do body while (cond)`. The ';' after it may always be
// omitted, as JavaScript's semicolon insertion allows there.
func (p *parser) doWhileStmt() (Stmt, error) {
	kw := p.advance()
	body, err := p.single()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(KwWhile); err != nil {
		return nil, err
	}
	cond, err := p.parenExpr()
	if err != nil {
		return nil, err
	}
	p.accept(PuncSemi)
	return &DoWhile{Pos: posOf(kw), Body: body, Cond: cond}, nil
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

// isLvalue reports an assignable expression: a variable, a property or an
// element.
func isLvalue(e Expr) bool {
	switch e.(type) {
	case *Ident, *Index, *Member:
		return true
	}
	return false
}

// assignment is right-associative and requires an lvalue on the left.
func (p *parser) assignment() (Expr, error) {
	if err := p.nest(); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	return p.assignmentBody()
}

func (p *parser) assignmentBody() (Expr, error) {
	if p.at(KwYield) {
		return p.yieldExpr()
	}
	if p.atPattern() {
		if e, ok, err := p.tryPatternAssign(); ok || err != nil {
			return e, err
		}
	}
	if arrow, ok, err := p.tryArrow(); ok || err != nil {
		return arrow, err
	}
	left, err := p.pipeline()
	if err != nil {
		return nil, err
	}
	opTok, n := p.peekOp()
	base, isCompound := compound[opTok.Kind]
	if !p.at(PuncAssign) && !isCompound {
		return left, nil
	}
	eq := p.advance()
	for ; n > 1; n-- {
		p.advance()
	}

	if !isLvalue(left) {
		return nil, newError(p.file, eq.Line, eq.Col,
			"left side of an assignment must be a variable, a property or an array element")
	}
	value, err := p.assignment()
	if err != nil {
		return nil, err
	}
	if id, ok := left.(*Ident); ok && !isCompound {
		nameLiteral(value, id.Name)
	}
	a := &Assign{Pos: posOf(eq), Target: left, Value: value}
	// A compound assignment keeps one Target node, read and written once:
	// codegen evaluates an element target's array and index a single time.
	if isCompound {
		a.Op = base
		a.Combined = &Binary{Pos: posOf(eq), Op: base, Left: left, Right: value}
	}
	return a, nil
}

// yieldExpr parses `yield e` and `yield* it`. The operand is required: there
// is no undefined to yield, and it must start on the same line.
func (p *parser) yieldExpr() (Expr, error) {
	kw := p.advance()
	y := &YieldExpr{Pos: posOf(kw), Delegate: p.accept(PuncStar)}
	if t := p.peek(); t.NewlineBefore || !startsOperand(t) {
		return nil, p.errorAt(t, "'yield' needs a value on the same line, found %s", describe(t))
	}
	v, err := p.assignment()
	if err != nil {
		return nil, err
	}
	y.Value = v
	return y, nil
}

// conditional parses `c ? a : b`. Both branches are full assignment
// expressions, as in JavaScript.
func (p *parser) conditional() (Expr, error) {
	cond, err := p.binary(1)
	if err != nil {
		return nil, err
	}
	if !p.at(PuncQuestion) {
		return cond, nil
	}
	q := p.advance()
	then, err := p.assignment()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(PuncColon); err != nil {
		return nil, err
	}
	els, err := p.assignment()
	if err != nil {
		return nil, err
	}
	return &Cond{Pos: posOf(q), Cond: cond, Then: then, Else: els}, nil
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
		if op.Kind == TokIdent && op.Str == "as" && !op.NewlineBefore && minPrec <= precedence[KwInstanceof] {
			p.advance()
			if p.accept(KwConst) {
				left = &AsExpr{Pos: posOf(op), Expr: left, Const: true}
				continue
			}
			ty, err := p.typeAnnotation()
			if err != nil {
				return nil, err
			}
			left = &AsExpr{Pos: posOf(op), Expr: left, Type: ty}
			continue
		}
		op, n := p.peekOp()
		prec, ok := precedence[op.Kind]
		if !ok || prec < minPrec {
			return left, nil
		}
		for ; n > 0; n-- {
			p.advance()
		}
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
	switch op.Kind {
	case PuncPlusPlus, PuncMinusMinus, KwAwait, PuncBang, PuncTilde, PuncMinus, PuncPlus, KwTypeof:
		if err := p.nest(); err != nil { // a chain of prefix operators nests the tree
			return nil, err
		}
		defer func() { p.depth-- }()
	}
	if op.Kind == PuncPlusPlus || op.Kind == PuncMinusMinus {
		p.advance()
		target, err := p.unary()
		if err != nil {
			return nil, err
		}
		return p.update(op, target, true)
	}
	if op.Kind == KwAwait {
		p.advance()
		operand, err := p.unary()
		if err != nil {
			return nil, err
		}
		return &AwaitExpr{Pos: posOf(op), Operand: operand}, nil
	}
	if op.Kind == PuncBang || op.Kind == PuncTilde || op.Kind == PuncMinus || op.Kind == PuncPlus || op.Kind == KwTypeof {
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

// update builds `++x` or `x--` once the operand is known to be an lvalue.
func (p *parser) update(op Token, target Expr, prefix bool) (Expr, error) {
	if !isLvalue(target) {
		return nil, p.errorAt(op, "the operand of %s must be a variable, a property or an array element", strQuote(op.Text))
	}
	return &Update{Pos: posOf(op), Op: op.Kind, Prefix: prefix, Target: target}, nil
}

// call parses the postfix operators: member access, indexing, calls and a
// postfix `++`/`--`, which must stay on the operand's line (as in JS). A
// chain holding a `?.` is wrapped in an OptChain, which is where a null
// short-circuits to.
func (p *parser) call() (Expr, error) {
	expr, err := p.primary()
	if err != nil {
		return nil, err
	}
	var chain *OptChain
	finish := func(e Expr) Expr {
		if chain != nil {
			chain.Inner = e
			return chain
		}
		return e
	}
	for {
		t := p.peek()
		optional := false
		if t.Kind == PuncQuestionDot {
			p.advance()
			optional = true
			if chain == nil {
				chain = &OptChain{Pos: expr.Position()}
			}
			switch k := p.peek(); {
			case isNameToken(k), k.Kind == PuncLParen, k.Kind == PuncLBracket:
			default:
				return nil, p.errorAt(p.peek(), "expected a property name, '(' or '[' after '?.', found %s", describe(p.peek()))
			}
		}
		if !optional && p.atTry() {
			p.advance()
			expr = &TryExpr{Pos: posOf(t), Operand: finish(expr)}
			chain = nil
			continue
		}
		switch k := p.peek().Kind; {
		case k == PuncDot || (optional && isNameToken(p.peek())):
			if !optional {
				p.advance()
			}
			member, err := p.propName()
			if err != nil {
				return nil, err
			}
			expr = &Member{Pos: posOf(t), Object: expr, Name: member.Str, NamePos: posOf(member), Optional: optional}
		case k == PuncLBracket:
			p.advance()
			idx, err := p.expression()
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(PuncRBracket); err != nil {
				return nil, err
			}
			expr = &Index{Pos: posOf(t), Object: expr, Index: idx, Optional: optional}
		case k == TokTemplate || k == TokTemplateHead:
			lit, err := p.primary()
			if err != nil {
				return nil, err
			}
			expr = taggedTemplate(expr, lit.(*TemplateLit))
		case k == PuncLt && p.atTypeArgs(), k == PuncLParen:
			var targs []*TypeNode
			if k == PuncLt {
				var err error
				if targs, err = p.typeArgList(); err != nil {
					return nil, err
				}
			}
			p.advance() // '('
			args, names, namePos, err := p.argList()
			if err != nil {
				return nil, err
			}
			expr = &Call{Pos: posOf(t), Callee: expr, Args: args, Optional: optional, TypeArgs: targs,
				Names: names, NamePos: namePos}
		case k == PuncPlusPlus || k == PuncMinusMinus:
			if t.NewlineBefore {
				return finish(expr), nil
			}
			p.advance()
			return p.update(t, finish(expr), false)
		default:
			return finish(expr), nil
		}
	}
}

// atTypeArgs reports `<T, U>(` at the current '<', a call with explicit
// type arguments. It parses speculatively and always restores the position.
func (p *parser) atTypeArgs() bool {
	save, angles := p.i, p.angles
	p.angles = nil // a speculative parse records nothing
	defer func() { p.i, p.angles = save, angles }()
	p.advance() // '<'
	for {
		if _, err := p.typeAnnotation(); err != nil {
			return false
		}
		if !p.accept(PuncComma) {
			break
		}
	}
	return p.accept(PuncGt) && p.at(PuncLParen)
}

// list parses comma-separated expressions up to and including the closing
// token, for arguments and array literals.
func (p *parser) list(end TokenKind) ([]Expr, error) {
	var out []Expr
	if !p.at(end) {
		for {
			var e Expr
			var err error
			if end == PuncRBracket && p.at(PuncEllipsis) {
				e, err = p.spread()
			} else if p.at(PuncEllipsis) {
				return nil, p.errorAt(p.peek(), "spread syntax '...' is not supported yet")
			} else {
				e, err = p.expression()
			}
			if err != nil {
				return nil, err
			}
			out = append(out, e)
			if !p.accept(PuncComma) {
				break
			}
		}
	}
	if _, err := p.expect(end); err != nil {
		return nil, err
	}
	return out, nil
}

// spread parses `...expr` in an array literal.
func (p *parser) spread() (Expr, error) {
	t := p.advance()
	e, err := p.expression()
	if err != nil {
		return nil, err
	}
	return &Spread{Pos: posOf(t), Operand: e}, nil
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
		if p.atMatch() {
			return p.matchExpr()
		}
		p.advance()
		return &Ident{Pos: posOf(t), Name: t.Str}, nil
	case PuncPercent:
		// The topic of a pipe step: an identifier no program can spell.
		p.advance()
		return &Ident{Pos: posOf(t), Name: topicName}, nil
	case KwIf:
		return p.ifExpr()
	case KwDo:
		p.advance()
		return p.blockExpr()
	case KwFunction, KwAsync:
		if t.Kind == KwAsync && !p.atAsyncFunction() {
			return nil, p.errorAt(t, "expected 'function' or an arrow function after 'async', found %s", describe(p.ahead(1)))
		}
		async := p.accept(KwAsync)
		fn, err := p.function(false)
		if err != nil {
			return nil, err
		}
		fn.Async = async
		if len(fn.TypeParams) > 0 {
			return nil, newError(p.file, fn.TypeParams[0].Pos.Line, fn.TypeParams[0].Pos.Col,
				"a generic function must be declared at top level")
		}
		return &FuncLit{Pos: fn.Pos, Fn: fn, SelfName: fn.Name != anonymous}, nil
	case KwI32, KwI64:
		// i32(x) and i64(x) are conversions, even though the names are types.
		if p.ahead(1).Kind == PuncLParen {
			p.advance()
			return &Ident{Pos: posOf(t), Name: t.Text}, nil
		}
		return nil, p.errorAt(t, "expected an expression, found %s", describe(t))
	case KwThis:
		p.advance()
		return &ThisExpr{Pos: posOf(t)}, nil
	case KwSuper:
		p.advance()
		if !p.at(PuncLParen) && !p.at(PuncDot) {
			return nil, p.errorAt(p.peek(), "'super' must be called or followed by '.', found %s", describe(p.peek()))
		}
		return &SuperExpr{Pos: posOf(t)}, nil
	case KwNew:
		return p.newExpr()
	case PuncLt:
		return nil, p.errorAt(t, "a generic arrow function must be a top-level const with a return type, e.g. 'const id = <T>(x: T): T => x'")
	case PuncLBrace:
		return p.objectLit()
	case PuncLBracket:
		p.advance()
		elems, err := p.list(PuncRBracket)
		if err != nil {
			return nil, err
		}
		return &ArrayLit{Pos: posOf(t), Elems: elems}, nil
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

// taggedTemplate lowers expr`a${x}b` to the call expr(["a", "b"], [x]): the
// cooked strings (n+1) and the substitutions as one array, since the language
// has no rest parameters. Everything after parsing sees an ordinary call, so
// typing, contextual typing, evaluation order and tooling come for free.
func taggedTemplate(tag Expr, lit *TemplateLit) Expr {
	strs := make([]Expr, len(lit.Quasis))
	for i, q := range lit.Quasis {
		strs[i] = &StringLit{Pos: lit.Pos, Value: q}
	}
	vals := append([]Expr{}, lit.Exprs...)
	return &Call{Pos: lit.Pos, Callee: tag, Args: []Expr{
		&ArrayLit{Pos: lit.Pos, Elems: strs}, &ArrayLit{Pos: lit.Pos, Elems: vals}}}
}

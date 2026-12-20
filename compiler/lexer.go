package compiler

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// TokenKind identifies the type of a token.
type TokenKind int

const (
	TokEOF TokenKind = iota
	TokIdent
	// TokNumber carries every numeric literal. There is one literal kind
	// because `number` is float64: 1 and 1.0 are the same value, and the
	// integer types are reached through annotations and conversions.
	TokNumber
	TokString
	// TokBigInt carries the literal's value as decimal digits in Str.
	TokBigInt
	// Template literals split around `${`, as in ECMAScript: a template with
	// no substitution is one TokTemplate; otherwise it is a head, a middle
	// per extra substitution, and a tail, with the expressions' own tokens in
	// between. Str holds the cooked text of the chunk.
	TokTemplate       // `abc`
	TokTemplateHead   // `abc${
	TokTemplateMiddle // }abc${
	TokTemplateTail   // }abc`

	// Keywords.
	KwLet
	KwConst
	KwFunction
	KwReturn
	KwIf
	KwElse
	KwWhile
	KwFor
	KwBreak
	KwContinue
	KwTrue
	KwFalse
	KwNull
	KwNumber
	KwI32
	KwI64
	KwBoolean
	KwString
	KwVoid
	KwClass
	KwInterface
	KwNew
	KwThis
	KwSuper
	KwExtends
	KwTypeof
	KwSwitch
	KwCase
	KwDefault
	KwEnum
	KwTry
	KwCatch
	KwFinally
	KwThrow
	KwDo
	KwAsync
	KwAwait
	KwImport
	KwExport
	KwYield
	// KwInstanceof stays the last keyword: isNameToken takes every kind from
	// KwLet to it as a property name.
	KwInstanceof

	// Punctuation.
	PuncStarStarAssign // **=
	PuncAndAssign      // &&=
	PuncOrAssign       // ||=
	PuncNullishAssign  // ??=
	PuncStrictEq       // ===
	PuncStrictNe       // !==
	PuncStarStar       // **
	PuncPlusPlus       // ++
	PuncMinusMinus     // --
	PuncPlusAssign     // +=
	PuncMinusAssign    // -=
	PuncStarAssign     // *=
	PuncSlashAssign    // /=
	PuncPercentAssign  // %=
	PuncQuestionDot    // ?.
	PuncLe             // <=
	PuncGe             // >=
	PuncAnd            // &&
	PuncOr             // ||
	PuncNullish        // ??
	PuncArrow          // =>
	PuncAssign         // =
	PuncLt             // <
	PuncGt             // >
	PuncBang           // !
	PuncPlus           // +
	PuncMinus          // -
	PuncStar           // *
	PuncSlash          // /
	PuncPercent        // %
	PuncLParen         // (
	PuncRParen         // )
	PuncLBrace         // {
	PuncRBrace         // }
	PuncLBracket       // [
	PuncRBracket       // ]
	PuncComma          // ,
	PuncSemi           // ;
	PuncColon          // :
	PuncEllipsis       // ..., only to refuse spread and rest with a clear message
	PuncDot            // .
	PuncQuestion       // ?
	PuncPipe           // |, a union type or the bitwise or
	PuncAt             // @, the start of a decorator
	PuncPipeGt         // |>, the pipe
	PuncAmp            // &
	PuncCaret          // ^
	PuncTilde          // ~
	PuncAmpAssign      // &=
	PuncPipeAssign     // |=
	PuncCaretAssign    // ^=

	// The shifts are never lexed: `<` and `>` stay single tokens so generic
	// brackets close as before, and the parser joins adjacent ones into
	// these kinds (see shiftAt).
	PuncShl        // <<
	PuncShr        // >>
	PuncUshr       // >>>
	PuncShlAssign  // <<=
	PuncShrAssign  // >>=
	PuncUshrAssign // >>>=
)

var kindNames = map[TokenKind]string{
	TokEOF: "end of file", TokIdent: "identifier",
	TokNumber: "number literal", TokString: "string literal",
	TokBigInt: "bigint literal", TokTemplate: "template literal",
	TokTemplateHead: "template head", TokTemplateMiddle: "template middle",
	TokTemplateTail: "template tail",

	KwLet: "let", KwConst: "const", KwFunction: "function", KwReturn: "return",
	KwIf: "if", KwElse: "else", KwWhile: "while", KwFor: "for",
	KwBreak: "break", KwContinue: "continue",
	KwTrue: "true", KwFalse: "false", KwNull: "null",
	KwNumber: "number", KwI32: "i32", KwI64: "i64",
	KwBoolean: "boolean", KwString: "string", KwVoid: "void",
	KwClass: "class", KwInterface: "interface", KwNew: "new", KwThis: "this",
	KwSuper: "super", KwExtends: "extends", KwInstanceof: "instanceof",
	KwTypeof: "typeof", KwSwitch: "switch", KwCase: "case", KwDefault: "default", KwEnum: "enum",
	KwTry: "try", KwCatch: "catch", KwFinally: "finally", KwThrow: "throw", KwDo: "do",
	KwAsync: "async", KwAwait: "await", KwImport: "import", KwExport: "export", KwYield: "yield",

	PuncStarStarAssign: "**=", PuncAndAssign: "&&=", PuncOrAssign: "||=",
	PuncNullishAssign: "??=", PuncStarStar: "**", PuncPlusPlus: "++", PuncMinusMinus: "--", PuncPlusAssign: "+=",
	PuncMinusAssign: "-=", PuncStarAssign: "*=", PuncSlashAssign: "/=",
	PuncPercentAssign: "%=", PuncQuestionDot: "?.",
	PuncStrictEq: "===", PuncStrictNe: "!==", PuncLe: "<=", PuncGe: ">=",
	PuncAnd: "&&", PuncOr: "||", PuncNullish: "??", PuncArrow: "=>",
	PuncAssign: "=", PuncLt: "<", PuncGt: ">", PuncBang: "!",
	PuncPlus: "+", PuncMinus: "-", PuncStar: "*", PuncSlash: "/",
	PuncPercent: "%", PuncLParen: "(", PuncRParen: ")",
	PuncLBrace: "{", PuncRBrace: "}", PuncLBracket: "[", PuncRBracket: "]",
	PuncComma: ",", PuncSemi: ";", PuncColon: ":", PuncDot: ".", PuncEllipsis: "...",
	PuncQuestion: "?", PuncPipe: "|", PuncAt: "@", PuncPipeGt: "|>",
	PuncAmp: "&", PuncCaret: "^", PuncTilde: "~", PuncAmpAssign: "&=", PuncPipeAssign: "|=", PuncCaretAssign: "^=",
	PuncShl: "<<", PuncShr: ">>", PuncUshr: ">>>", PuncShlAssign: "<<=", PuncShrAssign: ">>=", PuncUshrAssign: ">>>=",
}

// String returns the human-readable name of the kind, used in diagnostics.
func (k TokenKind) String() string {
	if n, ok := kindNames[k]; ok {
		return n
	}
	return "unknown token"
}

// Keywords maps a lexeme to its keyword kind.
var Keywords = map[string]TokenKind{
	"let": KwLet, "const": KwConst, "function": KwFunction, "return": KwReturn,
	"if": KwIf, "else": KwElse, "while": KwWhile, "for": KwFor,
	"break": KwBreak, "continue": KwContinue,
	"true": KwTrue, "false": KwFalse, "null": KwNull,
	"number": KwNumber, "i32": KwI32, "i64": KwI64,
	"boolean": KwBoolean, "string": KwString, "void": KwVoid,
	"class": KwClass, "interface": KwInterface, "new": KwNew, "this": KwThis,
	"super": KwSuper, "extends": KwExtends, "instanceof": KwInstanceof,
	"typeof": KwTypeof, "switch": KwSwitch, "case": KwCase, "default": KwDefault, "enum": KwEnum,
	"try": KwTry, "catch": KwCatch, "finally": KwFinally, "throw": KwThrow, "do": KwDo,
	"async": KwAsync, "await": KwAwait, "import": KwImport, "export": KwExport, "yield": KwYield,
}

// rejected names the constructs TSX-VM deliberately omits, mapped to the
// reason. Catching them in the lexer gives an explanatory diagnostic instead
// of letting them parse as an identifier and fail later as "undefined
// variable". See spec/types.md §11.
var rejected = map[string]string{
	"undefined": "there is no 'undefined' in TSX-VM; use 'null'",
	"any":       "'any' is not available; use a union, a generic, or 'never'",
	"unknown":   "'unknown' is not available; use a tagged union",
	// typeof is a keyword, so the lexer never rejects it; the checker uses
	// this message for a typeof outside a narrowing comparison.
	"typeof": "'typeof' is only allowed in a comparison such as 'typeof x === \"string\"'; types are static",
	"in":     "the 'in' operator is not available; object shapes are static",
	"var":    "'var' is not available; use 'let' or 'const'",
	"eval":   "'eval' is not available; there is no runtime compiler",
	"with":   "'with' is not available",
	"void":   "", // a real keyword, listed here only to document the overlap
}

// punctuators, longest first: the order implements maximal munch, so "===" is
// matched before "==" and "=".
var punctuators = []struct {
	Text string
	Kind TokenKind
}{
	{"**=", PuncStarStarAssign}, {"&&=", PuncAndAssign}, {"||=", PuncOrAssign},
	{"??=", PuncNullishAssign}, {"===", PuncStrictEq}, {"!==", PuncStrictNe},
	{"**", PuncStarStar}, {"++", PuncPlusPlus}, {"--", PuncMinusMinus}, {"+=", PuncPlusAssign}, {"-=", PuncMinusAssign},
	{"*=", PuncStarAssign}, {"/=", PuncSlashAssign}, {"%=", PuncPercentAssign}, {"&=", PuncAmpAssign}, {"|=", PuncPipeAssign}, {"^=", PuncCaretAssign},
	{"?.", PuncQuestionDot},
	{"|>", PuncPipeGt}, {"<=", PuncLe}, {">=", PuncGe},
	{"&&", PuncAnd}, {"||", PuncOr}, {"??", PuncNullish}, {"=>", PuncArrow},
	{"=", PuncAssign}, {"<", PuncLt}, {">", PuncGt}, {"!", PuncBang},
	{"+", PuncPlus}, {"-", PuncMinus}, {"*", PuncStar}, {"/", PuncSlash},
	{"%", PuncPercent}, {"(", PuncLParen}, {")", PuncRParen},
	{"{", PuncLBrace}, {"}", PuncRBrace}, {"[", PuncLBracket}, {"]", PuncRBracket},
	{",", PuncComma}, {";", PuncSemi}, {":", PuncColon}, {"...", PuncEllipsis}, {".", PuncDot},
	{"?", PuncQuestion}, {"|", PuncPipe}, {"@", PuncAt}, {"&", PuncAmp}, {"^", PuncCaret}, {"~", PuncTilde},
}

// looseEquality maps the banned loose operators to their strict replacement.
// They are lexed and rejected on the spot so the message can name the fix.
var looseEquality = map[string]string{"==": "===", "!=": "!=="}

// Punctuators returns the punctuation lexemes, longest to shortest.
func Punctuators() []string {
	out := make([]string, len(punctuators))
	for i, p := range punctuators {
		out[i] = p.Text
	}
	return out
}

// Token is a lexical unit with its source position.
//
// Values arrive decoded: Num for numeric literals, Str for string and
// template literals (escapes resolved), for identifiers, and for bigint
// literals (decimal digits). Text holds the raw lexeme.
type Token struct {
	Kind TokenKind
	Text string
	Line int
	Col  int
	Num  float64
	Str  string
	// File is the interned id of the file the token was read from.
	File int

	// NewlineBefore records whether a line break separates this token from the
	// previous one. Semicolon insertion needs it (see spec/grammar.ebnf), and
	// computing it here keeps the parser from re-deriving line boundaries.
	NewlineBefore bool
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

func isHexDigit(r rune) bool {
	return isDigit(r) || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
}

func isIdentStart(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == '$'
}

func isIdentPart(r rune) bool { return isIdentStart(r) || isDigit(r) }

var escapes = map[rune]rune{
	'"': '"', '\'': '\'', '`': '`', '\\': '\\', '/': '/', '$': '$',
	'n': '\n', 't': '\t', 'r': '\r', 'b': '\b', 'f': '\f', 'v': '\v', '0': 0,
}

type lexer struct {
	file  string
	src   []rune // runes, not bytes: columns count characters
	i     int
	line  int
	start int // index where the current line begins
}

func (l *lexer) col(i int) int { return i - l.start + 1 }

// newline consumes the '\n' at l.i.
func (l *lexer) newline() {
	l.line++
	l.i++
	l.start = l.i
}

// tmplFrame is an open `${` substitution: the braces opened inside it, and
// where its template began, for the "unterminated" diagnostic.
type tmplFrame struct{ braces, line, col int }

func (l *lexer) at(i int) rune {
	if i < 0 || i >= len(l.src) {
		return 0
	}
	return l.src[i]
}

func (l *lexer) errAt(i int, format string, args ...any) *Error {
	return newError(l.file, l.line, l.col(i), format, args...)
}

// Comment is a source comment, kept apart from the tokens: the parser never
// sees it, the formatter puts it back. Before is the index of the token that
// follows it, so comments with the same Before sit between the same tokens.
type Comment struct {
	Text    string
	Line    int
	Col     int
	EndLine int
	Block   bool
	Before  int
}

// Tokenize converts source into tokens, always ending with TokEOF.
func Tokenize(source, file string) ([]Token, error) {
	toks, _, err := tokenize(source, file)
	return toks, err
}

// tokenize is Tokenize plus the comments, in source order.
func tokenize(source, file string) ([]Token, []Comment, error) {
	l := &lexer{file: file, src: []rune(source), i: 0, line: 1, start: 0}
	// One token per ~5 source bytes is typical; sizing up front avoids the
	// doubling copies of append on large files.
	toks := make([]Token, 0, len(source)/5+8)
	var comments []Comment

	// pendingNewline carries "a line break was seen before this token" through
	// the whitespace and comment loops, for semicolon insertion.
	pendingNewline := false
	var tmpl []tmplFrame
	fid := fileID(file)
	emit := func(t Token) {
		t.File = fid
		t.NewlineBefore = pendingNewline
		pendingNewline = false
		toks = append(toks, t)
	}

	for l.i < len(l.src) {
		begin := l.i
		c := l.src[l.i]

		switch {
		case c == '\n':
			l.newline()
			pendingNewline = true
			continue
		case c == ' ' || c == '\t' || c == '\r':
			l.i++
			continue
		}

		// Comments, checked before the '/' operator.
		if c == '/' && l.at(l.i+1) == '/' {
			for l.i < len(l.src) && l.src[l.i] != '\n' {
				l.i++
			}
			comments = append(comments, Comment{Text: string(l.src[begin:l.i]), Line: l.line,
				Col: l.col(begin), EndLine: l.line, Before: len(toks)})
			continue
		}
		if c == '/' && l.at(l.i+1) == '*' {
			startLine, startCol := l.line, l.col(begin)
			if err := l.skipBlockComment(); err != nil {
				return nil, nil, err
			}
			comments = append(comments, Comment{Text: string(l.src[begin:l.i]), Line: startLine,
				Col: startCol, EndLine: l.line, Block: true, Before: len(toks)})
			// A multi-line comment counts as a line break, matching JS.
			if l.line != startLine {
				pendingNewline = true
			}
			continue
		}

		col := l.col(begin)

		if isDigit(c) || (c == '.' && isDigit(l.at(l.i+1))) {
			tok, err := l.number(begin, col)
			if err != nil {
				return nil, nil, err
			}
			emit(tok)
			continue
		}

		if isIdentStart(c) {
			for l.i < len(l.src) && isIdentPart(l.src[l.i]) {
				l.i++
			}
			text := string(l.src[begin:l.i])
			if kind, ok := Keywords[text]; ok {
				emit(Token{Kind: kind, Text: text, Line: l.line, Col: col})
				continue
			}
			// Reject an omitted construct here, where the message can explain
			// the omission and name the replacement.
			// After a '.' the word is a property name (`Promise.any`).
			// A method called `any` (`static any(...)`, as AbortSignal.any) too.
			afterDot := len(toks) > 0 && (toks[len(toks)-1].Kind == PuncDot ||
				(toks[len(toks)-1].Kind == TokIdent && toks[len(toks)-1].Text == "static"))
			// `any(` declares a method (Seq.any, the LINQ name of some).
			if text == "any" && l.i < len(l.src) && l.src[l.i] == '(' {
				afterDot = true
			}
			if why, banned := rejected[text]; banned && why != "" && !afterDot {
				return nil, nil, newError(l.file, l.line, col, "%s", why)
			}
			emit(Token{Kind: TokIdent, Text: text, Line: l.line, Col: col, Str: text})
			continue
		}

		if c == '"' || c == '\'' {
			tok, err := l.stringLit(begin, col, c)
			if err != nil {
				return nil, nil, err
			}
			emit(tok)
			continue
		}

		// A '`' starts a template; a '}' that closes a `${` resumes one.
		resumed := c == '}' && len(tmpl) > 0 && tmpl[len(tmpl)-1].braces == 0
		if c == '`' || resumed {
			openLine, openCol := l.line, col
			if resumed {
				openLine, openCol = tmpl[len(tmpl)-1].line, tmpl[len(tmpl)-1].col
			}
			tok, err := l.template(begin, openLine, openCol, resumed)
			if err != nil {
				return nil, nil, err
			}
			emit(tok)
			switch tok.Kind {
			case TokTemplateHead:
				tmpl = append(tmpl, tmplFrame{line: openLine, col: openCol})
			case TokTemplateTail:
				tmpl = tmpl[:len(tmpl)-1]
			}
			continue
		}

		// Loose equality is lexed only to be refused with a usable message.
		for loose, strict := range looseEquality {
			if c != rune(loose[0]) {
				continue
			}
			if l.hasPrefix(loose) && !l.hasPrefix(loose+"=") {
				return nil, nil, newError(l.file, l.line, col,
					"use '%s' instead of '%s'; TSX-VM has no loose equality", strict, loose)
			}
		}

		matched := false
		for _, p := range punctuators {
			// `a?.5:b` is a conditional, as in JS: "?." never precedes a digit.
			if p.Kind == PuncQuestionDot && isDigit(l.at(l.i+2)) {
				continue
			}
			if l.hasPrefix(p.Text) {
				if len(tmpl) > 0 {
					switch p.Kind {
					case PuncLBrace:
						tmpl[len(tmpl)-1].braces++
					case PuncRBrace:
						tmpl[len(tmpl)-1].braces--
					}
				}
				l.i += len([]rune(p.Text))
				emit(Token{Kind: p.Kind, Text: p.Text, Line: l.line, Col: col})
				matched = true
				break
			}
		}
		if !matched {
			return nil, nil, l.errAt(begin, "unexpected character %q", c)
		}
	}

	if len(tmpl) > 0 {
		f := tmpl[len(tmpl)-1]
		return nil, nil, newError(l.file, f.line, f.col, "unterminated template literal")
	}
	toks = append(toks, Token{
		Kind: TokEOF, Line: l.line, Col: l.col(l.i), NewlineBefore: pendingNewline, File: fid,
	})
	return toks, comments, nil
}

func (l *lexer) hasPrefix(s string) bool {
	i := l.i
	for _, r := range s {
		if i >= len(l.src) || l.src[i] != r {
			return false
		}
		i++
	}
	return true
}

// skipBlockComment consumes /* ... */, counting lines. It does not nest.
func (l *lexer) skipBlockComment() error {
	openLine, openCol := l.line, l.col(l.i)
	l.i += 2
	for {
		if l.i >= len(l.src) {
			return newError(l.file, openLine, openCol, "unterminated block comment")
		}
		if l.src[l.i] == '\n' {
			l.newline()
			continue
		}
		if l.src[l.i] == '*' && l.at(l.i+1) == '/' {
			l.i += 2
			return nil
		}
		l.i++
	}
}

// number reads a numeric literal. Every form decodes to one float64, because
// `number` is float64; the integer types are reached through annotations and
// conversions, never through a literal's spelling. Unary minus is the parser's
// job, so literals here are unsigned.
//
// Accepted: 10, 1.5, .5, 1e9, 1E-3, 0xFF, 0o17, 0b1010, and `_` separators
// between digits. An integer form followed by `n` is a bigint (123n, 0xFFn).
func (l *lexer) number(begin, col int) (Token, error) {
	// Radix prefixes. They are still `number`, so 0xFF is 255.0.
	if l.src[l.i] == '0' && l.i+1 < len(l.src) {
		switch l.at(l.i + 1) {
		case 'x', 'X':
			return l.radixNumber(begin, col, 16, isHexDigit, "hexadecimal")
		case 'o', 'O':
			return l.radixNumber(begin, col, 8, func(r rune) bool { return r >= '0' && r <= '7' }, "octal")
		case 'b', 'B':
			return l.radixNumber(begin, col, 2, func(r rune) bool { return r == '0' || r == '1' }, "binary")
		}
	}

	l.digits()
	integral := true
	if l.at(l.i) == '.' {
		integral = false
		l.i++
		l.digits()
	}
	if e := l.at(l.i); e == 'e' || e == 'E' {
		integral = false
		save := l.i
		l.i++
		if s := l.at(l.i); s == '+' || s == '-' {
			l.i++
		}
		if !isDigit(l.at(l.i)) {
			return Token{}, l.errAt(save+1, "expected a digit in the exponent")
		}
		l.digits()
	}

	if l.at(l.i) == 'n' {
		if !integral {
			return Token{}, l.errAt(l.i, "a bigint literal must be an integer")
		}
		l.i++
		return l.bigint(begin, col, l.src[begin:l.i-1], 10)
	}
	if l.i < len(l.src) && isIdentPart(l.src[l.i]) {
		return Token{}, l.errAt(l.i, "unexpected character %q after numeric literal", l.src[l.i])
	}

	text := string(l.src[begin:l.i])
	f, err := strconv.ParseFloat(strings.ReplaceAll(text, "_", ""), 64)
	if err != nil || math.IsInf(f, 0) {
		return Token{}, newError(l.file, l.line, col,
			"number literal out of range for float64: %s", text)
	}
	return Token{Kind: TokNumber, Text: text, Line: l.line, Col: col, Num: f}, nil
}

// digits consumes digits and `_` separators.
func (l *lexer) digits() {
	for l.i < len(l.src) && (isDigit(l.src[l.i]) || l.src[l.i] == '_') {
		l.i++
	}
}

// radixNumber reads 0x/0o/0b literals, which still produce a float64.
func (l *lexer) radixNumber(begin, col, base int, valid func(rune) bool, name string) (Token, error) {
	l.i += 2 // the 0 and the radix letter
	digitStart := l.i
	for l.i < len(l.src) && (valid(l.src[l.i]) || l.src[l.i] == '_') {
		l.i++
	}
	if l.i == digitStart {
		return Token{}, l.errAt(l.i, "expected a %s digit", name)
	}
	if l.at(l.i) == 'n' {
		l.i++
		return l.bigint(begin, col, l.src[digitStart:l.i-1], base)
	}
	if l.i < len(l.src) && isIdentPart(l.src[l.i]) {
		return Token{}, l.errAt(l.i, "unexpected character %q in %s literal", l.src[l.i], name)
	}

	text := string(l.src[begin:l.i])
	digits := strings.ReplaceAll(string(l.src[digitStart:l.i]), "_", "")
	n, err := strconv.ParseUint(digits, base, 64)
	if err != nil {
		return Token{}, newError(l.file, l.line, col,
			"number literal out of range for float64: %s", text)
	}
	return Token{Kind: TokNumber, Text: text, Line: l.line, Col: col, Num: float64(n)}, nil
}

// bigint finishes a literal whose digits (in base) and trailing `n` are
// consumed. The value is arbitrary precision, so it is kept as text.
func (l *lexer) bigint(begin, col int, digits []rune, base int) (Token, error) {
	if l.i < len(l.src) && isIdentPart(l.src[l.i]) {
		return Token{}, l.errAt(l.i, "unexpected character %q after numeric literal", l.src[l.i])
	}
	v, ok := new(big.Int).SetString(strings.ReplaceAll(string(digits), "_", ""), base)
	if !ok {
		return Token{}, newError(l.file, l.line, col, "malformed bigint literal")
	}
	return Token{
		Kind: TokBigInt, Text: string(l.src[begin:l.i]),
		Line: l.line, Col: col, Str: v.String(),
	}, nil
}

// template reads one template chunk, from the opening '`' (or the '}' ending
// a substitution, when resumed) through the closing '`' or the next "${".
// Templates may span lines; the token keeps the position where it starts.
func (l *lexer) template(begin, openLine, openCol int, resumed bool) (Token, error) {
	line, col := l.line, l.col(begin)
	l.i++ // the '`' or '}'
	var sb strings.Builder
	for {
		if l.i >= len(l.src) {
			return Token{}, newError(l.file, openLine, openCol, "unterminated template literal")
		}
		c := l.src[l.i]
		end, sub := c == '`', c == '$' && l.at(l.i+1) == '{'
		if end || sub {
			kinds := map[[2]bool]TokenKind{
				{false, true}: TokTemplate, {false, false}: TokTemplateHead,
				{true, false}: TokTemplateMiddle, {true, true}: TokTemplateTail,
			}
			if sub {
				l.i += 2
			} else {
				l.i++
			}
			return Token{
				Kind: kinds[[2]bool{resumed, end}], Text: string(l.src[begin:l.i]),
				Line: line, Col: col, Str: sb.String(),
			}, nil
		}
		switch {
		case c == '\\' && (l.at(l.i+1) == '\n' || l.at(l.i+1) == '\r'):
			// Line continuation: the backslash and the line break vanish.
			l.i++
			if l.src[l.i] == '\r' {
				l.i++
			}
			if l.at(l.i) == '\n' {
				l.newline()
			}
		case c == '\\':
			if l.i+1 >= len(l.src) {
				return Token{}, newError(l.file, openLine, openCol, "unterminated template literal")
			}
			if err := l.escape(&sb); err != nil {
				return Token{}, err
			}
		case c == '\r' && l.at(l.i+1) == '\n':
			l.i++ // CRLF cooks to LF, as in JS
		case c == '\n':
			sb.WriteRune('\n')
			l.newline()
		default:
			sb.WriteRune(c)
			l.i++
		}
	}
}

// escape decodes the escape sequence whose backslash is at l.i into sb.
func (l *lexer) escape(sb *strings.Builder) error {
	esc := l.at(l.i + 1)
	if esc == 'x' || esc == 'u' {
		decoded, err := l.unicodeEscape()
		if err != nil {
			return err
		}
		sb.WriteRune(decoded)
		return nil
	}
	decoded, ok := escapes[esc]
	if !ok {
		return l.errAt(l.i, "invalid escape sequence '\\%c'", esc)
	}
	sb.WriteRune(decoded)
	l.i += 2
	return nil
}

// stringLit reads a single-line string in either quote style, resolving
// escapes.
func (l *lexer) stringLit(begin, col int, quote rune) (Token, error) {
	l.i++
	var sb strings.Builder
	for {
		if l.i >= len(l.src) || l.src[l.i] == '\n' {
			return Token{}, newError(l.file, l.line, col, "unterminated string literal")
		}
		c := l.src[l.i]
		if c == quote {
			l.i++
			break
		}
		if c == '\\' {
			esc := l.at(l.i + 1)
			if esc == 0 || esc == '\n' {
				return Token{}, newError(l.file, l.line, col, "unterminated string literal")
			}
			if err := l.escape(&sb); err != nil {
				return Token{}, err
			}
			continue
		}
		sb.WriteRune(c)
		l.i++
	}
	return Token{
		Kind: TokString, Text: string(l.src[begin:l.i]),
		Line: l.line, Col: col, Str: sb.String(),
	}, nil
}

// unicodeEscape decodes \xHH, \uHHHH and \u{H...} at l.i, which points at the
// backslash. It advances past the whole escape.
func (l *lexer) unicodeEscape() (rune, error) {
	start := l.i
	kind := l.at(l.i + 1)
	l.i += 2

	if kind == 'u' && l.at(l.i) == '{' {
		l.i++
		digitStart := l.i
		for l.i < len(l.src) && isHexDigit(l.src[l.i]) {
			l.i++
		}
		if l.i == digitStart || l.at(l.i) != '}' {
			return 0, l.errAt(start, "malformed '\\u{...}' escape")
		}
		v, err := strconv.ParseUint(string(l.src[digitStart:l.i]), 16, 32)
		l.i++ // the '}'
		if err != nil || v > 0x10FFFF {
			return 0, l.errAt(start, "code point out of range in '\\u{...}' escape")
		}
		return rune(v), nil
	}

	want := 2
	if kind == 'u' {
		want = 4
	}
	// Out of range counts as "not a hex digit", so a short escape at the end
	// of the file gets the same message as a short one in the middle.
	for k := 0; k < want; k++ {
		if !isHexDigit(l.at(l.i + k)) {
			return 0, l.errAt(start, "'\\%c' escape needs %d hex digits", kind, want)
		}
	}
	v, err := strconv.ParseUint(string(l.src[l.i:l.i+want]), 16, 32)
	if err != nil {
		return 0, l.errAt(start, "malformed '\\%c' escape", kind)
	}
	l.i += want
	return rune(v), nil
}

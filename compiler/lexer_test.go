package compiler

import (
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

// shape returns "kind@line:col" for each token, without the trailing EOF.
func shape(t *testing.T, src string) []string {
	t.Helper()
	toks, err := Tokenize(src, "a.tsv")
	if err != nil {
		t.Fatalf("Tokenize(%q) failed unexpectedly: %v", src, err)
	}
	out := make([]string, 0, len(toks)-1)
	for _, tk := range toks[:len(toks)-1] {
		out = append(out, tk.Kind.String()+"@"+strconv.Itoa(tk.Line)+":"+strconv.Itoa(tk.Col))
	}
	return out
}

// only tokenizes a source expected to produce exactly one token.
func only(t *testing.T, src string) Token {
	t.Helper()
	toks, err := Tokenize(src, "a.tsv")
	if err != nil {
		t.Fatalf("Tokenize(%q) failed: %v", src, err)
	}
	if len(toks) != 2 {
		t.Fatalf("Tokenize(%q) gave %d tokens, want 1 + eof", src, len(toks)-1)
	}
	return toks[0]
}

// failure requires the source to fail and returns the full message.
func failure(t *testing.T, src string) string {
	t.Helper()
	_, err := Tokenize(src, "a.tsv")
	if err == nil {
		t.Fatalf("Tokenize(%q) should have failed", src)
	}
	if _, ok := err.(*Error); !ok {
		t.Fatalf("error is not *compiler.Error: %T", err)
	}
	return err.Error()
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("tokens:\n  got  %v\n  want %v", got, want)
	}
}

func TestPositions(t *testing.T) {
	eq(t, shape(t, "let x = 5;\nx = x + 1;"), []string{
		"let@1:1", "identifier@1:5", "=@1:7", "number literal@1:9", ";@1:10",
		"identifier@2:1", "=@2:3", "identifier@2:5", "+@2:7", "number literal@2:9", ";@2:10",
	})
}

func TestColumnsResetPerLine(t *testing.T) {
	eq(t, shape(t, "\n\n  ;"), []string{";@3:3"})
}

func TestEOFPosition(t *testing.T) {
	toks, err := Tokenize("let\n", "a.tsv")
	if err != nil {
		t.Fatal(err)
	}
	last := toks[len(toks)-1]
	if last.Kind != TokEOF || last.Line != 2 || last.Col != 1 {
		t.Errorf("eof = %v@%d:%d, want eof@2:1", last.Kind, last.Line, last.Col)
	}
}

func TestCRLFDoesNotShiftColumns(t *testing.T) {
	eq(t, shape(t, "let\r\nx"), []string{"let@1:1", "identifier@2:1"})
}

func TestColumnsCountRunesNotBytes(t *testing.T) {
	// "é" is 2 bytes in UTF-8; the ';' column must be 8, not 9.
	eq(t, shape(t, `"café" ;`), []string{"string literal@1:1", ";@1:8"})
	eq(t, shape(t, "// aé\n;"), []string{";@2:1"})
}

func TestAllKeywordsRecognized(t *testing.T) {
	for text, want := range Keywords {
		tok := only(t, text)
		if tok.Kind != want {
			t.Errorf("%q gave kind %v, want %v", text, tok.Kind, want)
		}
	}
}

func TestAllPunctuatorsRecognized(t *testing.T) {
	src := strings.Join(Punctuators(), " ")
	toks, err := Tokenize(src, "a.tsv")
	if err != nil {
		t.Fatal(err)
	}
	toks = toks[:len(toks)-1]
	if len(toks) != len(punctuators) {
		t.Fatalf("got %d tokens for %d punctuators", len(toks), len(punctuators))
	}
	for i, p := range punctuators {
		if toks[i].Kind != p.Kind || toks[i].Text != p.Text {
			t.Errorf("punctuator %d = %q/%v, want %q/%v", i, toks[i].Text, toks[i].Kind, p.Text, p.Kind)
		}
	}
}

// TestMaximalMunch: "===" must win over "==" and "=", or strict equality would
// lex as an assignment followed by an equals.
func TestMaximalMunch(t *testing.T) {
	eq(t, shape(t, "a===b"), []string{"identifier@1:1", "===@1:2", "identifier@1:5"})
	eq(t, shape(t, "a!==b"), []string{"identifier@1:1", "!==@1:2", "identifier@1:5"})
	eq(t, shape(t, "a=-b"), []string{"identifier@1:1", "=@1:2", "-@1:3", "identifier@1:4"})
	eq(t, shape(t, "a<=b"), []string{"identifier@1:1", "<=@1:2", "identifier@1:4"})
	eq(t, shape(t, "a??b"), []string{"identifier@1:1", "??@1:2", "identifier@1:4"})
	eq(t, shape(t, "a=>b"), []string{"identifier@1:1", "=>@1:2", "identifier@1:4"})
	eq(t, shape(t, "!x"), []string{"!@1:1", "identifier@1:2"})
	eq(t, shape(t, "a?.b"), []string{"identifier@1:1", "?.@1:2", "identifier@1:4"})
	eq(t, shape(t, "a**=b"), []string{"identifier@1:1", "**=@1:2", "identifier@1:5"})
	eq(t, shape(t, "a**b"), []string{"identifier@1:1", "**@1:2", "identifier@1:4"})
	eq(t, shape(t, "a&&=b"), []string{"identifier@1:1", "&&=@1:2", "identifier@1:5"})
	eq(t, shape(t, "a||=b"), []string{"identifier@1:1", "||=@1:2", "identifier@1:5"})
	eq(t, shape(t, "a??=b"), []string{"identifier@1:1", "??=@1:2", "identifier@1:5"})
	eq(t, shape(t, "a+=-b"), []string{"identifier@1:1", "+=@1:2", "-@1:4", "identifier@1:5"})
	eq(t, shape(t, "a%=b/=c"), []string{"identifier@1:1", "%=@1:2", "identifier@1:4", "/=@1:5", "identifier@1:7"})
}

// TestQuestionDotBeforeDigitIsConditional: `a?.5:b` is `a ? .5 : b` in JS,
// so "?." is not taken when a digit follows.
func TestQuestionDotBeforeDigitIsConditional(t *testing.T) {
	eq(t, shape(t, "a?.5:b"), []string{
		"identifier@1:1", "?@1:2", "number literal@1:3", ":@1:5", "identifier@1:6",
	})
}

func TestBigIntLiterals(t *testing.T) {
	cases := []struct{ src, want string }{
		{"0n", "0"}, {"123n", "123"}, {"1_000n", "1000"},
		{"0xFFn", "255"}, {"0o17n", "15"}, {"0b1010n", "10"},
		{"123456789012345678901234567890n", "123456789012345678901234567890"},
	}
	for _, c := range cases {
		tok := only(t, c.src)
		if tok.Kind != TokBigInt || tok.Str != c.want || tok.Text != c.src {
			t.Errorf("%q gave %v %q %q, want bigint %q", c.src, tok.Kind, tok.Str, tok.Text, c.want)
		}
	}
}

func TestBigIntLiteralErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"1.5n", "a.tsv:1:4: a bigint literal must be an integer"},
		{"1e3n", "a.tsv:1:4: a bigint literal must be an integer"},
		{"1nx", `a.tsv:1:3: unexpected character 'x' after numeric literal`},
	}
	for _, c := range cases {
		if got := failure(t, c.src); got != c.want {
			t.Errorf("Tokenize(%q):\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

// tmpl renders template-related tokens as kind:"cooked" and the rest by kind.
func tmpl(t *testing.T, src string) []string {
	t.Helper()
	toks, err := Tokenize(src, "a.tsv")
	if err != nil {
		t.Fatalf("Tokenize(%q) failed: %v", src, err)
	}
	var out []string
	for _, tk := range toks[:len(toks)-1] {
		switch tk.Kind {
		case TokTemplate, TokTemplateHead, TokTemplateMiddle, TokTemplateTail:
			out = append(out, tk.Kind.String()+":"+strconv.Quote(tk.Str))
		default:
			out = append(out, tk.Kind.String())
		}
	}
	return out
}

func TestTemplateLiterals(t *testing.T) {
	eq(t, tmpl(t, "`abc`"), []string{`template literal:"abc"`})
	eq(t, tmpl(t, "``"), []string{`template literal:""`})
	eq(t, tmpl(t, "`a${x}b`"), []string{`template head:"a"`, "identifier", `template tail:"b"`})
	eq(t, tmpl(t, "`${x}${y}`"), []string{
		`template head:""`, "identifier", `template middle:""`, "identifier", `template tail:""`,
	})
	// Braces inside a substitution do not close it.
	eq(t, tmpl(t, "`${ {} }`"), []string{`template head:""`, "{", "}", `template tail:""`})
	// Nested templates.
	eq(t, tmpl(t, "`a${`b${c}`}d`"), []string{
		`template head:"a"`, `template head:"b"`, "identifier", `template tail:""`, `template tail:"d"`,
	})
	// Escapes, a lone '$', and a lone '{' are plain text.
	eq(t, tmpl(t, "`\\` \\${ $ { \\u0041 \\n`"), []string{"template literal:\"` ${ $ { A \\n\""})
	// Multi-line: CRLF cooks to LF, and backslash-newline is a continuation.
	eq(t, tmpl(t, "`a\r\nb\\\nc`"), []string{`template literal:"a\nbc"`})
}

func TestTemplatePositions(t *testing.T) {
	eq(t, shape(t, "`a\nb` x"), []string{"template literal@1:1", "identifier@2:4"})
	eq(t, shape(t, "`a${x}b`"), []string{"template head@1:1", "identifier@1:5", "template tail@1:6"})
}

func TestTemplateErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"`abc", "a.tsv:1:1: unterminated template literal"},
		{"x `a${b", "a.tsv:1:3: unterminated template literal"},
		{"`a${b}c", "a.tsv:1:1: unterminated template literal"},
		{"`\\q`", `a.tsv:1:2: invalid escape sequence '\q'`},
	}
	for _, c := range cases {
		if got := failure(t, c.src); got != c.want {
			t.Errorf("Tokenize(%q):\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

// TestLooseEqualityIsRefusedWithAFix: `==` is the single most common habit to
// break, so the message names the replacement instead of saying "unexpected".
func TestLooseEqualityIsRefused(t *testing.T) {
	cases := []struct{ src, want string }{
		{"a == b", "a.tsv:1:3: use '===' instead of '=='; TSX-VM has no loose equality"},
		{"a != b", "a.tsv:1:3: use '!==' instead of '!='; TSX-VM has no loose equality"},
	}
	for _, c := range cases {
		if got := failure(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
	// `===` and `!==` must not be caught by that check.
	eq(t, shape(t, "a===b"), []string{"identifier@1:1", "===@1:2", "identifier@1:5"})
}

// TestOmittedConstructsExplainThemselves: a construct the language leaves out
// should say so, not fail later as "undefined variable".
func TestOmittedConstructsExplainThemselves(t *testing.T) {
	cases := []struct{ src, want string }{
		{"let x = undefined;", "a.tsv:1:9: there is no 'undefined' in TSX-VM; use 'null'"},
		{"let x: any = 1;", "a.tsv:1:8: 'any' is not available; use a union, a generic, or 'never'"},
		{"let x: unknown = 1;", "a.tsv:1:8: 'unknown' is not available; use a tagged union"},
		{"typeof x", "a.tsv:1:1: 'typeof' is not available; types are static"},
		{"var x = 1;", "a.tsv:1:1: 'var' is not available; use 'let' or 'const'"},
		{"eval(\"1\")", "a.tsv:1:1: 'eval' is not available; there is no runtime compiler"},
		{"class A {}", "a.tsv:1:1: classes are not available yet (stage 9)"},
		{"try {}", "a.tsv:1:1: 'try' is not available yet (stage 10)"},
		{"await x", "a.tsv:1:1: 'await' is not available yet (stage 12)"},
		{"import x from \"y\";", "a.tsv:1:1: 'import' is not available yet (stage 13)"},
	}
	for _, c := range cases {
		if got := failure(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestKeywordPrefixIsIdent(t *testing.T) {
	for _, src := range []string{"lettuce", "_if2", "iffy", "returned", "numbers", "$x"} {
		tok := only(t, src)
		if tok.Kind != TokIdent || tok.Str != src {
			t.Errorf("%q gave %v/%q, want identifier", src, tok.Kind, tok.Str)
		}
	}
}

// TestNumericLiteralsAreAllOneKind: `number` is float64, so 1 and 1.0 produce
// the same token and the same value. There is no integer literal.
func TestNumericLiterals(t *testing.T) {
	cases := map[string]float64{
		"0":         0,
		"7":         7,
		"1.5":       1.5,
		"1.0":       1,
		".5":        0.5,
		"10.25":     10.25,
		"1e3":       1000,
		"1E3":       1000,
		"1e-3":      0.001,
		"1.5e2":     150,
		"0xFF":      255,
		"0xff":      255,
		"0o17":      15,
		"0b1010":    10,
		"1_000_000": 1000000,
		"0xFF_FF":   65535,
		// Past 2^53 a `number` loses precision, and that is the honest
		// behaviour of float64 rather than something to hide.
		"9007199254740993": 9007199254740992,
	}
	for src, want := range cases {
		tok := only(t, src)
		if tok.Kind != TokNumber {
			t.Errorf("%q gave kind %v, want number literal", src, tok.Kind)
			continue
		}
		if tok.Num != want {
			t.Errorf("%q gave %v, want %v", src, tok.Num, want)
		}
	}
}

func TestIntegerAndFloatLiteralsAreIndistinguishable(t *testing.T) {
	// This is what makes 7 / 2 equal 3.5: the literals carry no integer-ness.
	a, b := only(t, "1"), only(t, "1.0")
	if a.Kind != b.Kind || a.Num != b.Num {
		t.Errorf("1 and 1.0 differ: %v/%v vs %v/%v", a.Kind, a.Num, b.Kind, b.Num)
	}
}

func TestNumericLiteralErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"1e", "a.tsv:1:3: expected a digit in the exponent"},
		{"1e+", "a.tsv:1:3: expected a digit in the exponent"},
		{"0x", "a.tsv:1:3: expected a hexadecimal digit"},
		{"0b", "a.tsv:1:3: expected a binary digit"},
		{"0o", "a.tsv:1:3: expected a octal digit"},
		{"12abc", `a.tsv:1:3: unexpected character 'a' after numeric literal`},
		{"0xFFg", `a.tsv:1:5: unexpected character 'g' in hexadecimal literal`},
		{"1e999", "a.tsv:1:1: number literal out of range for float64: 1e999"},
	}
	for _, c := range cases {
		if got := failure(t, c.src); got != c.want {
			t.Errorf("Tokenize(%q):\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

// TestTrailingDotIsAMemberAccess: `1.` used to be an error, but with member
// access in the language the '.' is a separate token.
func TestNumberFollowedByDot(t *testing.T) {
	eq(t, shape(t, "1.5"), []string{"number literal@1:1"})
	// "1." lexes as the number 1. followed by nothing, which ParseFloat
	// accepts; the parser then reports the missing member.
	if tok := only(t, "1."); tok.Num != 1 {
		t.Errorf("1. gave %v", tok.Num)
	}
}

func TestStringLiterals(t *testing.T) {
	// Both quote styles, since TypeScript code uses both.
	if tok := only(t, `"double"`); tok.Str != "double" {
		t.Errorf("double quotes gave %q", tok.Str)
	}
	if tok := only(t, `'single'`); tok.Str != "single" {
		t.Errorf("single quotes gave %q", tok.Str)
	}
	if tok := only(t, `""`); tok.Str != "" {
		t.Errorf(`"" gave %q`, tok.Str)
	}
	// A quote of the other style needs no escape.
	if tok := only(t, `"it's"`); tok.Str != "it's" {
		t.Errorf("mixed quotes gave %q", tok.Str)
	}
}

func TestStringEscapes(t *testing.T) {
	tok := only(t, `"a\n\t\r\0\b\f\v\\\"\/b"`)
	want := "a\n\t\r\x00\b\f\v\\\"/b"
	if tok.Kind != TokString || tok.Str != want {
		t.Errorf("escapes gave %q, want %q", tok.Str, want)
	}
}

func TestUnicodeEscapes(t *testing.T) {
	cases := map[string]string{
		`"\x41"`:       "A",
		`"\u0041"`:     "A",
		`"\u00e9"`:     "é",
		`"\u{1F600}"`:  "\U0001F600",
		`"\u{41}"`:     "A",
		`"caf\u00e9!"`: "café!",
	}
	for src, want := range cases {
		if tok := only(t, src); tok.Str != want {
			t.Errorf("%s gave %q, want %q", src, tok.Str, want)
		}
	}
}

func TestUnicodeEscapeErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{`"\u12"`, `a.tsv:1:2: '\u' escape needs 4 hex digits`},
		{`"\u1"`, `a.tsv:1:2: '\u' escape needs 4 hex digits`},
		{`"\xZZ"`, `a.tsv:1:2: '\x' escape needs 2 hex digits`},
		{`"\u{}"`, `a.tsv:1:2: malformed '\u{...}' escape`},
		{`"\u{110000}"`, `a.tsv:1:2: code point out of range in '\u{...}' escape`},
	}
	for _, c := range cases {
		if got := failure(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestStringKeepsRawLexeme(t *testing.T) {
	tok := only(t, `"a\nb"`)
	if tok.Text != `"a\nb"` {
		t.Errorf("Text = %q, want the raw lexeme", tok.Text)
	}
}

func TestLineComment(t *testing.T) {
	eq(t, shape(t, "1 // note ; ;\n2"), []string{"number literal@1:1", "number literal@2:1"})
	eq(t, shape(t, "1 // no trailing newline"), []string{"number literal@1:1"})
}

func TestBlockComment(t *testing.T) {
	eq(t, shape(t, "1 /* a\nb */ 2"), []string{"number literal@1:1", "number literal@2:6"})
	eq(t, shape(t, "/* /* */ 1"), []string{"number literal@1:10"}) // does not nest
}

func TestSlashIsDivisionNotComment(t *testing.T) {
	eq(t, shape(t, "a / b"), []string{"identifier@1:1", "/@1:3", "identifier@1:5"})
}

// TestNewlineBefore feeds semicolon insertion: the parser needs to know where
// a line break fell without re-deriving line boundaries.
func TestNewlineBefore(t *testing.T) {
	toks, err := Tokenize("a\nb c\n/* x\ny */ d", "a.tsv")
	if err != nil {
		t.Fatal(err)
	}
	want := []bool{false, true, false, true, false}
	for i, w := range want {
		if toks[i].NewlineBefore != w {
			t.Errorf("token %d (%s): NewlineBefore = %v, want %v",
				i, toks[i].Text, toks[i].NewlineBefore, w)
		}
	}
}

func TestLexErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"let x = #;", `a.tsv:1:9: unexpected character '#'`},
		{`let s = "abc`, "a.tsv:1:9: unterminated string literal"},
		{"let s = \"abc\nx", "a.tsv:1:9: unterminated string literal"},
		{"let s = 'abc", "a.tsv:1:9: unterminated string literal"},
		{"1\n/* open\nmore", "a.tsv:2:1: unterminated block comment"},
		{`"a\q"`, `a.tsv:1:3: invalid escape sequence '\q'`},
	}
	for _, c := range cases {
		if got := failure(t, c.src); got != c.want {
			t.Errorf("Tokenize(%q):\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestErrorFieldsArePopulated(t *testing.T) {
	_, err := Tokenize("let x = #;", "dir/a.tsv")
	ce, ok := err.(*Error)
	if !ok {
		t.Fatalf("error = %T", err)
	}
	if ce.File != "dir/a.tsv" || ce.Line != 1 || ce.Col != 9 {
		t.Errorf("fields = %s:%d:%d", ce.File, ce.Line, ce.Col)
	}
}

func TestNoLiteralIsSilentlyInfinite(t *testing.T) {
	// A literal that overflows float64 must be refused, not turned into Inf.
	if got := failure(t, "1e400"); !strings.Contains(got, "out of range") {
		t.Errorf("1e400 gave %q", got)
	}
	// The largest finite double still lexes.
	src := strconv.FormatFloat(math.MaxFloat64, 'g', -1, 64)
	if tok := only(t, src); math.IsInf(tok.Num, 0) {
		t.Errorf("%s became Inf", src)
	}
}

func TestTokenizeRealExamples(t *testing.T) {
	entries, err := os.ReadDir("../examples")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".tsv") {
			continue
		}
		src, err := os.ReadFile("../examples/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		toks, err := Tokenize(string(src), e.Name())
		if err != nil {
			t.Fatalf("%s failed to tokenize: %v", e.Name(), err)
		}
		if toks[len(toks)-1].Kind != TokEOF {
			t.Errorf("%s: last token is not eof", e.Name())
		}
	}
}

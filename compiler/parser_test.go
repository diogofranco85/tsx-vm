package compiler

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

// sexpr renders a node as a parenthesized form, so tests can assert the exact
// tree shape (and therefore precedence and associativity) in one string.
func sexpr(n Node) string {
	switch x := n.(type) {
	case *NumberLit:
		return strconv.FormatFloat(x.Value, 'g', -1, 64)
	case *NullLit:
		return "null"
	case *BoolLit:
		return strconv.FormatBool(x.Value)
	case *StringLit:
		return strconv.Quote(x.Value)
	case *BigIntLit:
		return x.Value + "n"
	case *TemplateLit:
		parts := []string{"tmpl", strconv.Quote(x.Quasis[0])}
		for i, e := range x.Exprs {
			parts = append(parts, sexpr(e), strconv.Quote(x.Quasis[i+1]))
		}
		return "(" + strings.Join(parts, " ") + ")"
	case *Ident:
		return x.Name
	case *Unary:
		return "(" + x.Op.String() + " " + sexpr(x.Operand) + ")"
	case *Binary:
		return "(" + x.Op.String() + " " + sexpr(x.Left) + " " + sexpr(x.Right) + ")"
	case *Assign:
		return "(= " + x.Target.Name + " " + sexpr(x.Value) + ")"
	case *Call:
		parts := []string{"call", x.Callee.Name}
		for _, a := range x.Args {
			parts = append(parts, sexpr(a))
		}
		return "(" + strings.Join(parts, " ") + ")"

	case *VarDecl:
		kw := "let"
		if x.IsConst {
			kw = "const"
		}
		ty := ""
		if x.Declared != TypeInvalid {
			ty = ":" + x.Declared.String()
		}
		return "(" + kw + " " + x.Name + ty + " " + sexpr(x.Value) + ")"
	case *Block:
		parts := []string{"block"}
		for _, s := range x.Stmts {
			parts = append(parts, sexpr(s))
		}
		return "(" + strings.Join(parts, " ") + ")"
	case *If:
		s := "(if " + sexpr(x.Cond) + " " + sexpr(x.Then)
		if x.Else != nil {
			s += " else " + sexpr(x.Else)
		}
		return s + ")"
	case *While:
		return "(while " + sexpr(x.Cond) + " " + sexpr(x.Body) + ")"
	case *For:
		return "(for " + optional(x.Init) + " " + optional(x.Cond) + " " +
			optional(x.Post) + " " + sexpr(x.Body) + ")"
	case *Return:
		if x.Value == nil {
			return "(return)"
		}
		return "(return " + sexpr(x.Value) + ")"
	case *Break:
		return "(break)"
	case *Continue:
		return "(continue)"
	case *ExprStmt:
		return sexpr(x.Expr)

	case *FuncDecl:
		params := make([]string, len(x.Params))
		for i, pm := range x.Params {
			params[i] = pm.Name + ":" + pm.Type.String()
		}
		return "(fn " + x.Name + "(" + strings.Join(params, ",") + "):" +
			x.Result.String() + " " + sexpr(x.Body) + ")"
	default:
		return fmt.Sprintf("<?%T>", n)
	}
}

func optional(n Node) string {
	if n == nil {
		return "_"
	}
	return sexpr(n)
}

// parseExpr parses a bare expression by wrapping it in a minimal function.
func parseExpr(t *testing.T, src string) Expr {
	t.Helper()
	f := parseOK(t, "function main(): void { "+src+"; }")
	stmt, ok := f.Funcs[0].Body.Stmts[0].(*ExprStmt)
	if !ok {
		t.Fatalf("%q did not parse as an expression statement", src)
	}
	return stmt.Expr
}

func parseOK(t *testing.T, src string) *File {
	t.Helper()
	f, err := Parse(src, "a.tsv")
	if err != nil {
		t.Fatalf("Parse failed for:\n%s\nerror: %v", src, err)
	}
	return f
}

// parseErr requires a parse failure and returns the full message.
func parseErr(t *testing.T, src string) string {
	t.Helper()
	_, err := Parse(src, "a.tsv")
	if err == nil {
		t.Fatalf("Parse should have failed for:\n%s", src)
	}
	if _, ok := err.(*Error); !ok {
		t.Fatalf("error is not *compiler.Error: %T", err)
	}
	return err.Error()
}

// stmts parses statements inside main and renders each one.
func stmts(t *testing.T, src string) []string {
	t.Helper()
	f := parseOK(t, "function main(): void {\n"+src+"\n}")
	out := make([]string, 0, len(f.Funcs[0].Body.Stmts))
	for _, s := range f.Funcs[0].Body.Stmts {
		out = append(out, sexpr(s))
	}
	return out
}

func TestPrecedence(t *testing.T) {
	cases := map[string]string{
		"1 + 2 * 3":        "(+ 1 (* 2 3))",
		"1 * 2 + 3":        "(+ (* 1 2) 3)",
		"(1 + 2) * 3":      "(* (+ 1 2) 3)",
		"1 + 2 - 3":        "(- (+ 1 2) 3)",
		"8 / 4 / 2":        "(/ (/ 8 4) 2)",
		"1 + 2 < 3 + 4":    "(< (+ 1 2) (+ 3 4))",
		"a < b === c < d":  "(=== (< a b) (< c d))",
		"a && b || c":      "(|| (&& a b) c)",
		"a || b && c":      "(|| a (&& b c))",
		"!a && b":          "(&& (! a) b)",
		"!(a && b)":        "(! (&& a b))",
		"-a * b":           "(* (- a) b)",
		"a + b % c":        "(+ a (% b c))",
		"x === 1 || y > 2": "(|| (=== x 1) (> y 2))",
	}
	for src, want := range cases {
		if got := sexpr(parseExpr(t, src)); got != want {
			t.Errorf("%s:\n  got  %s\n  want %s", src, got, want)
		}
	}
}

func TestExponent(t *testing.T) {
	cases := map[string]string{
		"2 ** 3 ** 2":   "(** 2 (** 3 2))", // right-associative
		"2 * 3 ** 2":    "(* 2 (** 3 2))",
		"2 ** 3 * 2":    "(* (** 2 3) 2)",
		"(-2) ** 2":     "(** -2 2)",
		"2 ** -1":       "(** 2 -1)",
		"a ** b ** c":   "(** a (** b c))",
		"-(a ** b)":     "(- (** a b))",
		"x = 2 ** 2":    "(= x (** 2 2))",
		"2 ** 2 === 4":  "(=== (** 2 2) 4)",
		"1 + 2 ** 3":    "(+ 1 (** 2 3))",
		"f(a) ** f(b)":  "(** (call f a) (call f b))",
		"(a + b) ** 2":  "(** (+ a b) 2)",
		"a ** (b ** c)": "(** a (** b c))",
	}
	for src, want := range cases {
		if got := sexpr(parseExpr(t, src)); got != want {
			t.Errorf("%s:\n  got  %s\n  want %s", src, got, want)
		}
	}
}

// TestCompoundAssignmentDesugars: `x op= e` is `x = x op e`, with the
// right-hand side grouped as a whole.
func TestCompoundAssignmentDesugars(t *testing.T) {
	cases := map[string]string{
		"x += 1":         "(= x (+ x 1))",
		"x -= 1":         "(= x (- x 1))",
		"x *= 2 + 3":     "(= x (* x (+ 2 3)))",
		"x /= 2":         "(= x (/ x 2))",
		"x %= 2":         "(= x (% x 2))",
		"x **= 2":        "(= x (** x 2))",
		"b &&= c":        "(= b (&& b c))",
		"b ||= c":        "(= b (|| b c))",
		"b ??= c":        "(= b (?? b c))",
		"x += y -= 1":    "(= x (+ x (= y (- y 1))))",
		"x = y += 1":     "(= x (= y (+ y 1)))",
		"x -= 1 - 2 - 3": "(= x (- x (- (- 1 2) 3)))",
	}
	for src, want := range cases {
		if got := sexpr(parseExpr(t, src)); got != want {
			t.Errorf("%s:\n  got  %s\n  want %s", src, got, want)
		}
	}
}

func TestTemplates(t *testing.T) {
	cases := map[string]string{
		"`abc`":                `(tmpl "abc")`,
		"`a${x}b`":             `(tmpl "a" x "b")`,
		"`${x}`":               `(tmpl "" x "")`,
		"`${a}-${b + 1}!`":     `(tmpl "" a "-" (+ b 1) "!")`,
		"`n=${f(1)}`":          `(tmpl "n=" (call f 1) "")`,
		"`o${`i${x}`}`":        `(tmpl "o" (tmpl "i" x "") "")`,
		"`a` + `b`":            `(+ (tmpl "a") (tmpl "b"))`,
		"x = `${y = 1}`":       `(= x (tmpl "" (= y 1) ""))`,
		"`${x}${y}`":           `(tmpl "" x "" y "")`,
		"`${ `${ `deep` }` }`": `(tmpl "" (tmpl "" (tmpl "deep") "") "")`,
	}
	for src, want := range cases {
		if got := sexpr(parseExpr(t, src)); got != want {
			t.Errorf("%s:\n  got  %s\n  want %s", src, got, want)
		}
	}
}

func TestBigIntLiteralParses(t *testing.T) {
	if got := sexpr(parseExpr(t, "0xFFn")); got != "255n" {
		t.Errorf("0xFFn gave %s", got)
	}
}

// TestSemicolonInsertion follows the restricted rule in spec/grammar.ebnf: a
// ';' may be omitted before a line break, a '}' or end of file.
func TestSemicolonInsertion(t *testing.T) {
	eq(t, stmts(t, "let x = 1\nx = 2\nf()"), []string{"(let x 1)", "(= x 2)", "(call f)"})
	eq(t, stmts(t, "{ f() }"), []string{"(block (call f))"})
	eq(t, stmts(t, "for (;;) { break }"), []string{"(for _ _ _ (block (break)))"})
	eq(t, stmts(t, "while (a) { continue\n}"), []string{"(while a (block (continue)))"})
	// An expression continues across lines when it is not complete.
	eq(t, stmts(t, "let x = 1 +\n2"), []string{"(let x (+ 1 2))"})
	// `return` followed by a line break returns nothing, as in JavaScript.
	eq(t, stmts(t, "return\nf()"), []string{"(return)", "(call f)"})
	eq(t, stmts(t, "if (a) { return }"), []string{"(if a (block (return)))"})
	// The `for` header keeps its own semicolons.
	eq(t, stmts(t, "for (let i = 0; i < 3; i += 1) f()"),
		[]string{"(for (let i 0) (< i 3) (= i (+ i 1)) (call f))"})
}

func TestAssociativity(t *testing.T) {
	// Assignment is right-associative; arithmetic is left-associative.
	if got := sexpr(parseExpr(t, "a = b = c")); got != "(= a (= b c))" {
		t.Errorf("a = b = c gave %s", got)
	}
	if got := sexpr(parseExpr(t, "a = b + c")); got != "(= a (+ b c))" {
		t.Errorf("a = b + c gave %s", got)
	}
	if got := sexpr(parseExpr(t, "1 - 2 - 3")); got != "(- (- 1 2) 3)" {
		t.Errorf("1 - 2 - 3 gave %s", got)
	}
}

func TestUnaryChains(t *testing.T) {
	if got := sexpr(parseExpr(t, "!!a")); got != "(! (! a))" {
		t.Errorf("!!a gave %s", got)
	}
	// -(-x) is not folded because x is not a literal.
	if got := sexpr(parseExpr(t, "- -x")); got != "(- (- x))" {
		t.Errorf("- -x gave %s", got)
	}
}

func TestNegativeLiteralIsFolded(t *testing.T) {
	// Folding `-literal` into the literal means codegen emits one constant
	// instead of a constant plus NEG_NUM.
	e := parseExpr(t, "-5")
	lit, ok := e.(*NumberLit)
	if !ok {
		t.Fatalf("expected NumberLit, got %T", e)
	}
	if lit.Value != -5 {
		t.Errorf("value = %v", lit.Value)
	}
	if got := sexpr(parseExpr(t, "-1.5")); got != "-1.5" {
		t.Errorf("-1.5 gave %s", got)
	}
	// Unary plus on a literal is the identity and leaves no node behind.
	if got := sexpr(parseExpr(t, "+5")); got != "5" {
		t.Errorf("+5 gave %s", got)
	}
	// Negating something that is not a literal still needs the operator.
	if got := sexpr(parseExpr(t, "-x")); got != "(- x)" {
		t.Errorf("-x gave %s", got)
	}
}

func TestCalls(t *testing.T) {
	cases := map[string]string{
		"f()":                 "(call f)",
		"f(1)":                "(call f 1)",
		"f(1, 2 + 3)":         "(call f 1 (+ 2 3))",
		"f(g(1), h())":        "(call f (call g 1) (call h))",
		"f(1) + f(2)":         "(+ (call f 1) (call f 2))",
		`console.log("a", 1)`: `(call console.log "a" 1)`,
		"fib(n - 1)":          "(call fib (- n 1))",
		"-f(1)":               "(- (call f 1))",
		"f(a = 1)":            "(call f (= a 1))",
		"f(true, false)":      "(call f true false)",
	}
	for src, want := range cases {
		if got := sexpr(parseExpr(t, src)); got != want {
			t.Errorf("%s:\n  got  %s\n  want %s", src, got, want)
		}
	}
}

func TestLiterals(t *testing.T) {
	cases := map[string]string{
		"0":       "0",
		"3.5":     "3.5",
		"true":    "true",
		"false":   "false",
		`"hi\n"`:  `"hi\n"`,
		"x":       "x",
		"(((1)))": "1",
	}
	for src, want := range cases {
		if got := sexpr(parseExpr(t, src)); got != want {
			t.Errorf("%s gave %s, want %s", src, got, want)
		}
	}
}

func TestStatements(t *testing.T) {
	cases := []struct{ src, want string }{
		{"let x = 5;", "(let x 5)"},
		{"let x: number = 5;", "(let x:number 5)"},
		{"const y: number = 1.5;", "(const y:number 1.5)"},
		{"x = 1;", "(= x 1)"},
		{"f();", "(call f)"},
		{"return;", "(return)"},
		{"return 1 + 2;", "(return (+ 1 2))"},
		{"break;", "(break)"},
		{"continue;", "(continue)"},
		{"{ let x = 1; }", "(block (let x 1))"},
		{"{}", "(block)"},
		{"if (a) f();", "(if a (call f))"},
		{"if (a) f(); else g();", "(if a (call f) else (call g))"},
		{"while (a) { f(); }", "(while a (block (call f)))"},
		{"for (let i = 0; i < 3; i = i + 1) f();",
			"(for (let i 0) (< i 3) (= i (+ i 1)) (call f))"},
		{"for (;;) break;", "(for _ _ _ (break))"},
		{"for (i = 0; ; i = i + 1) f();", "(for (= i 0) _ (= i (+ i 1)) (call f))"},
		{"for (; i < 3;) f();", "(for _ (< i 3) _ (call f))"},
	}
	for _, c := range cases {
		got := stmts(t, c.src)
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("%s:\n  got  %v\n  want [%s]", c.src, got, c.want)
		}
	}
}

func TestDanglingElseBindsToNearestIf(t *testing.T) {
	got := stmts(t, "if (a) if (b) f(); else g();")
	want := "(if a (if b (call f) else (call g)))"
	if len(got) != 1 || got[0] != want {
		t.Errorf("dangling else:\n  got  %v\n  want [%s]", got, want)
	}

	// Braces move the else out to the outer if.
	got = stmts(t, "if (a) { if (b) f(); } else g();")
	want = "(if a (block (if b (call f))) else (call g))"
	if len(got) != 1 || got[0] != want {
		t.Errorf("braced else:\n  got  %v\n  want [%s]", got, want)
	}
}

func TestFunctionDecls(t *testing.T) {
	f := parseOK(t, `
function fib(n: number): number {
  if (n < 2) { return n; }
  return fib(n - 1) + fib(n - 2);
}
function main(): void { console.log(fib(10)); }
`)
	if len(f.Funcs) != 2 {
		t.Fatalf("got %d functions", len(f.Funcs))
	}
	want := "(fn fib(n:number):number (block (if (< n 2) (block (return n)))" +
		" (return (+ (call fib (- n 1)) (call fib (- n 2))))))"
	if got := sexpr(f.Funcs[0]); got != want {
		t.Errorf("fib:\n  got  %s\n  want %s", got, want)
	}
	if got := sexpr(f.Funcs[1]); got != "(fn main():void (block (call console.log (call fib 10))))" {
		t.Errorf("main: %s", got)
	}
}

func TestMultipleParams(t *testing.T) {
	f := parseOK(t,
		"function add(a: number, b: i32, c: i64, d: boolean, e: string): number { return 0; }")
	fn := f.Funcs[0]
	if len(fn.Params) != 5 {
		t.Fatalf("got %d params", len(fn.Params))
	}
	wantTypes := []Type{TypeNumber, TypeI32, TypeI64, TypeBool, TypeString}
	for i, w := range wantTypes {
		if fn.Params[i].Type != w {
			t.Errorf("param %d type = %v, want %v", i, fn.Params[i].Type, w)
		}
	}
}

func TestPositionsAreRecorded(t *testing.T) {
	f := parseOK(t, "function main(): void {\n  let x = 5;\n  x = x + 1;\n}")
	body := f.Funcs[0].Body
	decl := body.Stmts[0].(*VarDecl)
	if decl.Pos.Line != 2 || decl.Pos.Col != 3 {
		t.Errorf("let at %d:%d, want 2:3", decl.Pos.Line, decl.Pos.Col)
	}
	if decl.NamePos.Col != 7 {
		t.Errorf("name col = %d, want 7", decl.NamePos.Col)
	}
	assign := body.Stmts[1].(*ExprStmt).Expr.(*Assign)
	if assign.Pos.Line != 3 || assign.Pos.Col != 5 {
		t.Errorf("'=' at %d:%d, want 3:5", assign.Pos.Line, assign.Pos.Col)
	}
	add := assign.Value.(*Binary)
	if add.Pos.Line != 3 || add.Pos.Col != 9 {
		t.Errorf("'+' at %d:%d, want 3:9", add.Pos.Line, add.Pos.Col)
	}
}

func TestSyntaxErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"let x = 1;",
			"a.tsv:1:1: expected a function declaration at top level, found 'let'"},
		{"function main(): void { let x = 1 2; }",
			"a.tsv:1:35: expected ';', found number literal 2"},
		{"function main(): void { let x; }",
			"a.tsv:1:30: 'let' 'x' must be initialized with '=', found ';'"},
		{"function main(): void { let = 1; }",
			"a.tsv:1:29: expected 'identifier', found '='"},
		{"function main(): void { let x: nope = 1; }",
			"a.tsv:1:32: expected a type ('number', 'i32', 'i64', 'boolean', 'string', 'null' or 'void'), found identifier 'nope'"},
		{"function main(): void { let x: void = 1; }",
			"a.tsv:1:29: variable 'x' cannot have type 'void'"},
		{"function main(): void { 1 + ; }",
			"a.tsv:1:29: expected an expression, found ';'"},
		{"function main(): void { f() g() }",
			"a.tsv:1:29: expected ';', found identifier 'g'"},
		{"function main(): void { 2 ** -1 ** 2; }",
			"a.tsv:1:33: unary '-' cannot be the left operand of '**'; add parentheses"},
		{"function main(): void { -a ** 2; }",
			"a.tsv:1:28: unary '-' cannot be the left operand of '**'; add parentheses"},
		{"function main(): void { 1 += 2; }",
			"a.tsv:1:27: left side of an assignment must be a variable"},
		{"function main(): void { a?.b; }",
			"a.tsv:1:26: optional chaining is not available yet (stage 9)"},
		{"function main(): void { `a${1 2}`; }",
			"a.tsv:1:31: expected '}' to close the template substitution, found number literal 2"},
		{"function main(): void { `a${}`; }",
			"a.tsv:1:29: expected an expression, found '}`'"},
		{"function main(): void { (1; }",
			"a.tsv:1:27: expected ')', found ';'"},
		{"function main(): void { 1 = 2; }",
			"a.tsv:1:27: left side of an assignment must be a variable"},
		{"function main(): void { f(1)(2); }",
			"a.tsv:1:29: only functions can be called"},
		{"function main(): void { f(1,); }",
			"a.tsv:1:29: expected an expression, found ')'"},
		{"function main(): void { if a { } }",
			"a.tsv:1:28: expected '(', found identifier 'a'"},
		{"function main(): void { while (a) }",
			"a.tsv:1:35: expected an expression, found '}'"},
		{"function main(): void { for (let i = 0) {} }",
			"a.tsv:1:39: expected ';', found ')'"},
		{"function main(): void { function inner(): void {} }",
			"a.tsv:1:25: nested functions are not supported; declare 'function' at top level"},
		{"function main(): void {",
			"a.tsv:1:23: unterminated block, missing '}'"},
		{"function main(): void",
			"a.tsv:1:22: expected '{' to open the function body, found end of file"},
		{"function main() { }",
			"a.tsv:1:17: expected ':', found '{'"},
		{"function (): void {}",
			"a.tsv:1:10: expected 'identifier', found '('"},
		{"function f(a): void {}",
			"a.tsv:1:13: expected ':', found ')'"},
		{"function f(a: void): void {}",
			"a.tsv:1:12: parameter 'a' cannot have type 'void'"},
		{"function f(: number): void {}",
			"a.tsv:1:12: expected 'identifier', found ':'"},
		{"42;", "a.tsv:1:1: expected a function declaration at top level, found number literal 42"},
	}
	for _, c := range cases {
		if got := parseErr(t, c.src); got != c.want {
			t.Errorf("Parse(%q):\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

// An empty file is syntactically valid; a missing `main` is a checker error.
func TestEmptyFileParses(t *testing.T) {
	f := parseOK(t, "")
	if len(f.Funcs) != 0 {
		t.Errorf("empty file gave %d functions", len(f.Funcs))
	}
	if g := parseOK(t, "// only a comment\n"); len(g.Funcs) != 0 {
		t.Errorf("comment-only file gave %d functions", len(g.Funcs))
	}
}

func TestLexErrorsSurfaceThroughParse(t *testing.T) {
	want := "a.tsv:1:1: unexpected character '#'"
	if got := parseErr(t, "# function"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestParseRealExample(t *testing.T) {
	src, err := os.ReadFile("../examples/fib.tsv")
	if err != nil {
		t.Fatalf("reading example: %v", err)
	}
	f, err := Parse(string(src), "fib.tsv")
	if err != nil {
		t.Fatalf("fib.tsv failed to parse: %v", err)
	}
	if len(f.Funcs) != 2 || f.Funcs[0].Name != "fib" || f.Funcs[1].Name != "main" {
		t.Errorf("unexpected top level: %+v", f.Funcs)
	}
}

package compiler

import (
	"os"
	"strings"
	"testing"
)

// checkSrc parses and checks a source, returning the error message or "".
func checkSrc(t *testing.T, src string) string {
	t.Helper()
	f, err := Parse(src, "a.tsv")
	if err != nil {
		t.Fatalf("Parse failed (expected a check error, not a parse error):\n%s\n%v", src, err)
	}
	if _, err := Check(f); err != nil {
		if _, ok := err.(*Error); !ok {
			t.Fatalf("error is not *compiler.Error: %T", err)
		}
		return err.Error()
	}
	return ""
}

// inMain wraps statements in a main function.
func inMain(body string) string {
	return "function main(): void {\n" + body + "\n}"
}

// checkOK requires the program to type check and returns the Info.
func checkOK(t *testing.T, src string) (*File, *Info) {
	t.Helper()
	f, err := Parse(src, "a.tsv")
	if err != nil {
		t.Fatalf("Parse failed:\n%s\n%v", src, err)
	}
	info, err := Check(f)
	if err != nil {
		t.Fatalf("Check failed:\n%s\n%v", src, err)
	}
	return f, info
}

func TestChecksValidPrograms(t *testing.T) {
	bodies := []string{
		`const x = 5; console.log(x);`,
		`let x: number = 5; x = 6; console.log(x);`,
		`const c = 1.5; console.log(c);`,
		`const a = 1; const b = 2; console.log(a + b * 3 - 1);`,

		// Integral and decimal literals mix freely, because both are `number`.
		// In v1 this was a type error.
		`console.log(1 + 1.5);`,
		`console.log(1 / 2);`,
		`console.log(2.5 * 2);`,

		// % works on number, unlike v1 where it was integer-only.
		`console.log(7 % 2, 7.5 % 2);`,

		`const s = "a"; console.log(s + "b");`,
		`console.log(1 === 1, 1.5 !== 2.5, true === false, "a" === "b");`,
		`console.log(1 < 2, 1.0 >= 0.5);`,
		`console.log("a" < "b");`,
		`console.log(!true && false || true);`,
		`if (true) { console.log(1); } else { console.log(2); }`,
		`while (false) { break; }`,
		`for (let i = 0; i < 3; i = i + 1) { console.log(i); }`,
		`for (;;) { break; }`,
		`let i = 0; while (i < 3) { i = i + 1; if (i === 2) { continue; } console.log(i); }`,
		`{ const x = 1; { const x = 2; console.log(x); } console.log(x); }`, // shadowing
		`const x = 1; if (true) { const x = 2; console.log(x); } console.log(x);`,
		`console.log(1); console.log(1, 2, 3); console.log("a", 1, true);`,
		`console.error("to stderr"); console.warn("also stderr");`,
		`return;`,

		// null is a type of its own, and the only empty value.
		`const n = null; console.log(n === null);`,
		`const n = null; console.log(n !== null);`,

		// Unary plus and minus
		`console.log(-1, +1, -1.5);`,
	}
	for _, b := range bodies {
		if msg := checkSrc(t, inMain(b)); msg != "" {
			t.Errorf("%s\n  unexpected error: %s", b, msg)
		}
	}
}

func TestChecksValidFunctions(t *testing.T) {
	programs := []string{
		`function f(): number { return 1; }
		 function main(): void { console.log(f()); }`,

		// Recursion and use before declaration.
		`function main(): void { console.log(fib(5)); }
		 function fib(n: number): number {
		   if (n < 2) { return n; }
		   return fib(n-1) + fib(n-2);
		 }`,

		// Mutual recursion.
		`function even(n: number): boolean { if (n === 0) { return true; } return odd(n - 1); }
		 function odd(n: number): boolean { if (n === 0) { return false; } return even(n - 1); }
		 function main(): void { console.log(even(4)); }`,

		// Every param type.
		`function g(a: number, b: i32, c: i64, d: boolean, e: string): void {
		   console.log(a, b, c, d, e);
		 }
		 function main(): void { }`,

		// if/else covering all paths satisfies the return check.
		`function sign(n: number): number { if (n < 0) { return -1; } else { return 1; } }
		 function main(): void { console.log(sign(-5)); }`,

		// A parameter is assignable like any local.
		`function f(n: number): number { n = n + 1; return n; }
		 function main(): void { console.log(f(1)); }`,
	}
	for _, p := range programs {
		if msg := checkSrc(t, p); msg != "" {
			t.Errorf("%s\n  unexpected error: %s", p, msg)
		}
	}
}

// TestNumberIsTheInferredNumericType is the headline semantic change: a plain
// literal is `number` (float64), so division is true division.
func TestNumberIsTheInferredNumericType(t *testing.T) {
	_, info := checkOK(t, inMain(`const a = 1; const b = 1.5; console.log(a / b);`))
	for expr, got := range info.Types {
		if _, isNum := expr.(*NumberLit); isNum && got != TypeNumber {
			t.Errorf("a numeric literal was inferred as %s, want number", got)
		}
	}
}

func TestInferenceRejectsMismatch(t *testing.T) {
	cases := []struct{ body, want string }{
		{`const x: boolean = 1;`,
			`a.tsv:2:20: cannot assign a value of type number to "x" of type boolean`},
		{`const x: string = true;`,
			`a.tsv:2:19: cannot assign a value of type boolean to "x" of type string`},
		{`let x = 1; x = "a";`,
			`a.tsv:2:16: cannot assign a value of type string to "x" of type number`},

		// The integer types are opt-in, so a `number` does not flow into them.
		{`const x: i32 = 1;`,
			`a.tsv:2:16: cannot assign a value of type number to "x" of type i32`},
		{`const x: i64 = 1;`,
			`a.tsv:2:16: cannot assign a value of type number to "x" of type i64`},

		// null is not assignable to a non-nullable type; unions arrive later.
		{`const x: number = null;`,
			`a.tsv:2:19: cannot assign a value of type null to "x" of type number`},
	}
	for _, c := range cases {
		if got := checkSrc(t, inMain(c.body)); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.body, got, c.want)
		}
	}
}

// TestNoImplicitConversion: what remains banned in v2 is mixing *different*
// types. Integral and decimal literals are both `number`, so they mix freely;
// `number` and `i32` do not.
func TestNoImplicitConversion(t *testing.T) {
	cases := []struct{ body, want string }{
		{`console.log("a" + 1);`,
			"a.tsv:2:17: operator '+' cannot be applied to string and number"},
		{`console.log(1 === true);`,
			"a.tsv:2:15: operator '===' cannot be applied to number and boolean"},
		{`console.log(true && 1);`,
			"a.tsv:2:18: operator '&&' cannot be applied to boolean and number"},
		{`console.log("a" < 1);`,
			"a.tsv:2:17: operator '<' cannot be applied to string and number"},

		// number and i32 are distinct types, and neither promotes. There is no
		// way to produce an i32 yet, which is exactly what this asserts: the
		// type exists and is unreachable until conversions land in stage 8.
		{`const a: i32 = 0;`,
			`a.tsv:2:16: cannot assign a value of type number to "a" of type i32`},
	}
	for _, c := range cases {
		if got := checkSrc(t, inMain(c.body)); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.body, got, c.want)
		}
	}
}

func TestOperatorTypeRules(t *testing.T) {
	cases := []struct{ body, want string }{
		{`console.log(true + true);`,
			"a.tsv:2:18: operator '+' requires a numeric type or string, found boolean"},
		{`console.log("a" - "b");`,
			"a.tsv:2:17: operator '-' requires a numeric type, found string"},
		{`console.log("a" * "b");`,
			"a.tsv:2:17: operator '*' requires a numeric type, found string"},
		{`console.log("a" % "b");`,
			"a.tsv:2:17: operator '%' requires a numeric type, found string"},
		{`console.log(true < false);`,
			"a.tsv:2:18: operator '<' requires a numeric type or string, found boolean"},
		{`console.log(1 && 2);`,
			"a.tsv:2:15: operator '&&' requires boolean, found number"},
		{`console.log(!1);`,
			"a.tsv:2:13: operator '!' requires boolean, found number"},
		{`console.log(-true);`,
			"a.tsv:2:13: operator '-' requires a numeric type, found boolean"},
		{`console.log(-"a");`,
			"a.tsv:2:13: operator '-' requires a numeric type, found string"},
		{`console.log("a" ** "b");`,
			"a.tsv:2:17: operator '**' requires number, found string"},
		{`let s = "a"; s -= "b";`,
			"a.tsv:2:16: operator '-' requires a numeric type, found string"},
		{`let n = 1; n += "b";`,
			"a.tsv:2:14: operator '+' cannot be applied to number and string"},
		{`let b = true; b &&= 1;`,
			"a.tsv:2:17: operator '&&' cannot be applied to boolean and number"},
		{`let n = 1; n ??= 2;`,
			"a.tsv:2:14: operator '??' needs nullable types, which are not available yet"},
		{`console.log(1n);`,
			"a.tsv:2:13: bigint is not available yet (stage 8)"},
		{"console.log(`${console.log(1)}`);",
			"a.tsv:2:27: a void value cannot be used in a template"},
	}
	for _, c := range cases {
		if got := checkSrc(t, inMain(c.body)); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.body, got, c.want)
		}
	}
}

func TestNewOperatorsCheck(t *testing.T) {
	for _, body := range []string{
		`let n = 2; n **= 3; n += 1; n -= 1; n *= 2; n /= 2; n %= 5;`,
		`let s = "a"; s += "b";`,
		`let b = true; b &&= false; b ||= true;`,
		"const n = 1; const s: string = `n=${n} ${true} ${null} ${\"s\"}`;",
		"const s: string = `plain`;",
	} {
		if got := checkSrc(t, inMain(body)); got != "" {
			t.Errorf("%s\n  unexpected error: %s", body, got)
		}
	}
}

// TestConditionsMustBeBoolean: there is no truthiness, so `if (xs.length)` is
// an error rather than a silent coercion.
func TestConditionsMustBeBoolean(t *testing.T) {
	cases := []struct{ body, want string }{
		{`if (1) { }`, "a.tsv:2:5: 'if' condition must be boolean, found number"},
		{`while (1) { }`, "a.tsv:2:8: 'while' condition must be boolean, found number"},
		{`for (; 1 ;) { }`, "a.tsv:2:8: 'for' condition must be boolean, found number"},
		{`if ("a") { }`, "a.tsv:2:5: 'if' condition must be boolean, found string"},
		{`if (null) { }`, "a.tsv:2:5: 'if' condition must be boolean, found null"},
	}
	for _, c := range cases {
		if got := checkSrc(t, inMain(c.body)); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.body, got, c.want)
		}
	}
}

func TestScopes(t *testing.T) {
	cases := []struct{ body, want string }{
		{`console.log(y);`, `a.tsv:2:13: undefined variable "y"`},
		{`y = 1;`, `a.tsv:2:1: undefined variable "y"`},
		{`const x = 1; const x = 2;`, `a.tsv:2:20: "x" is already declared in this scope`},
		{`{ const x = 1; } console.log(x);`, `a.tsv:2:30: undefined variable "x"`},
		{`for (let i = 0; i < 1; i = i + 1) { } console.log(i);`,
			`a.tsv:2:51: undefined variable "i"`},
		{`if (true) { const z = 1; } console.log(z);`, `a.tsv:2:40: undefined variable "z"`},
	}
	for _, c := range cases {
		if got := checkSrc(t, inMain(c.body)); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.body, got, c.want)
		}
	}
}

func TestConstIsNotAssignable(t *testing.T) {
	want := `a.tsv:2:14: cannot assign to constant "c"`
	if got := checkSrc(t, inMain(`const c = 1; c = 2;`)); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestBreakContinueRequireLoop(t *testing.T) {
	cases := []struct{ body, want string }{
		{`break;`, "a.tsv:2:1: 'break' outside of a loop"},
		{`continue;`, "a.tsv:2:1: 'continue' outside of a loop"},
		{`if (true) { break; }`, "a.tsv:2:13: 'break' outside of a loop"},
		{`while (true) { } break;`, "a.tsv:2:18: 'break' outside of a loop"},
	}
	for _, c := range cases {
		if got := checkSrc(t, inMain(c.body)); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.body, got, c.want)
		}
	}
}

func TestReturnRules(t *testing.T) {
	cases := []struct{ src, want string }{
		{`function f(): number { }
		  function main(): void { console.log(f()); }`,
			`a.tsv:1:10: function "f" must return a value of type number on every path`},

		// A return inside an if without else does not cover every path.
		{`function f(n: number): number { if (n > 0) { return 1; } }
		  function main(): void { console.log(f(1)); }`,
			`a.tsv:1:10: function "f" must return a value of type number on every path`},

		// while(true) is not proven to loop forever: the rule is syntactic,
		// because proving otherwise needs constant propagation.
		{`function f(): number { while (true) { return 1; } }
		  function main(): void { console.log(f()); }`,
			`a.tsv:1:10: function "f" must return a value of type number on every path`},

		{`function f(): number { return; }
		  function main(): void { console.log(f()); }`,
			`a.tsv:1:24: function "f" must return a value of type number`},

		{`function f(): number { return "a"; }
		  function main(): void { console.log(f()); }`,
			`a.tsv:1:31: cannot return a value of type string from function "f" of type number`},

		{`function f(): void { return 1; }
		  function main(): void { f(); }`,
			`a.tsv:1:29: function "f" returns void and cannot return a value`},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestVoidFunctionNeedsNoReturn(t *testing.T) {
	if msg := checkSrc(t, `function f(): void { console.log(1); }
	function main(): void { f(); }`); msg != "" {
		t.Errorf("unexpected error: %s", msg)
	}
}

func TestCallRules(t *testing.T) {
	cases := []struct{ src, want string }{
		{inMain(`nope();`), `a.tsv:2:1: undefined function "nope"`},

		{`function f(a: number): number { return a; }
		  function main(): void { console.log(f()); }`,
			`a.tsv:2:42: function "f" expects 1 argument(s), found 0`},

		{`function f(a: number): number { return a; }
		  function main(): void { console.log(f(1, 2)); }`,
			`a.tsv:2:42: function "f" expects 1 argument(s), found 2`},

		{`function f(a: number): number { return a; }
		  function main(): void { console.log(f("a")); }`,
			`a.tsv:2:43: argument 1 of "f" expects number, found string`},

		{`function f(a: number, b: string): void { console.log(a, b); }
		  function main(): void { f(1, 2); }`,
			`a.tsv:2:34: argument 2 of "f" expects string, found number`},

		// A void call cannot be a value.
		{`function f(): void { }
		  function main(): void { console.log(f()); }`,
			`a.tsv:2:42: argument 1 of "console.log" is void and cannot be printed`},

		{`function f(): void { }
		  function main(): void { const x = f(); }`,
			`a.tsv:2:40: cannot initialize "x" with a void value`},

		// A variable is not callable; a function is not a value.
		{inMain(`const x = 1; x();`), `a.tsv:2:14: "x" is a variable of type number, not a function`},

		{`function f(): number { return 1; }
		  function main(): void { console.log(f); }`,
			`a.tsv:2:41: "f" is a function and cannot be used as a value`},

		{`function f(): number { return 1; }
		  function main(): void { f = 1; }`,
			`a.tsv:2:29: cannot assign to function "f"`},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestBuiltinRules(t *testing.T) {
	cases := []struct{ body, want string }{
		{`console.log();`, `a.tsv:2:12: "console.log" expects at least one argument`},
		{`console.error();`, `a.tsv:2:14: "console.error" expects at least one argument`},
	}
	for _, c := range cases {
		if got := checkSrc(t, inMain(c.body)); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.body, got, c.want)
		}
	}
}

func TestUnknownBuiltinIsExplained(t *testing.T) {
	// Member access on user types arrives in stage 9, so an unknown dotted
	// name says that rather than "unexpected '.'". This is caught in the
	// parser, which is where the dotted name is resolved.
	_, err := Parse(inMain(`console.table(1);`), "a.tsv")
	if err == nil {
		t.Fatal("an unknown builtin should be rejected")
	}
	want := "a.tsv:2:8: unknown builtin 'console.table'; member access on your own types arrives in stage 9"
	if err.Error() != want {
		t.Errorf("got  %s\nwant %s", err, want)
	}
}

func TestEntryPointRules(t *testing.T) {
	cases := []struct{ src, want string }{
		{`function f(): void { }`,
			"a.tsv:1:1: missing entry point: declare 'function main(): void'"},
		{``, "a.tsv:1:1: missing entry point: declare 'function main(): void'"},
		{`function main(): number { return 1; }`,
			"a.tsv:1:10: 'main' must have signature '(): void'"},
		{`function main(a: number): void { console.log(a); }`,
			"a.tsv:1:10: 'main' must have signature '(): void'"},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%q\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestDeclarationConflicts(t *testing.T) {
	cases := []struct{ src, want string }{
		{`function f(): void { }
		  function f(): void { }
		  function main(): void { }`,
			`a.tsv:2:14: function "f" is already declared at line 1`},

		{`function f(a: number, a: number): void { console.log(a); }
		  function main(): void { }`,
			`a.tsv:1:23: duplicate parameter "a"`},

		{`function f(): void { }
		  function main(): void { const f = 1; console.log(f); }`,
			`a.tsv:2:35: "f" is already declared as a function`},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestDeclarationCannotBeBranchBody(t *testing.T) {
	cases := []struct{ body, want string }{
		{`if (true) const x = 1;`,
			"a.tsv:2:11: a declaration cannot be the body of 'if', 'while' or 'for'; use a block"},
		{`while (false) const x = 1;`,
			"a.tsv:2:15: a declaration cannot be the body of 'if', 'while' or 'for'; use a block"},
	}
	for _, c := range cases {
		if got := checkSrc(t, inMain(c.body)); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.body, got, c.want)
		}
	}
}

func TestSlotsAndLocalCount(t *testing.T) {
	f, info := checkOK(t, `function f(a: number, b: number): number { const c = a + b; return c; }
function main(): void { console.log(f(1, 2)); }`)

	fn := f.Funcs[0]
	if got := info.LocalCount[fn]; got != 3 {
		t.Errorf("f needs %d locals, want 3 (a, b, c)", got)
	}
	// Parameters occupy the first slots, in declaration order.
	if s := info.Slots[&fn.Params[0]]; s != 0 {
		t.Errorf("param a slot = %d, want 0", s)
	}
	if s := info.Slots[&fn.Params[1]]; s != 1 {
		t.Errorf("param b slot = %d, want 1", s)
	}
	decl := fn.Body.Stmts[0].(*VarDecl)
	if s := info.Slots[decl]; s != 2 {
		t.Errorf("local c slot = %d, want 2", s)
	}

	main := f.Funcs[1]
	if got := info.LocalCount[main]; got != 0 {
		t.Errorf("main needs %d locals, want 0", got)
	}
}

func TestFuncIndexAndEntry(t *testing.T) {
	_, info := checkOK(t, `function a(): void { }
function main(): void { a(); }
function b(): void { }`)

	if info.FuncIndex["a"] != 0 || info.FuncIndex["main"] != 1 || info.FuncIndex["b"] != 2 {
		t.Errorf("FuncIndex = %v, want declaration order", info.FuncIndex)
	}
	if info.Entry != 1 {
		t.Errorf("Entry = %d, want 1", info.Entry)
	}
	if len(info.Sigs) != 3 || info.Sigs[info.Entry].Name != "main" {
		t.Errorf("Sigs = %+v", info.Sigs)
	}
}

func TestShadowingUsesDistinctSlots(t *testing.T) {
	f, info := checkOK(t, inMain(`const x = 1; { const x = 2; console.log(x); } console.log(x);`))
	fn := f.Funcs[0]
	outer := fn.Body.Stmts[0].(*VarDecl)
	inner := fn.Body.Stmts[1].(*Block).Stmts[0].(*VarDecl)
	if info.Slots[outer] == info.Slots[inner] {
		t.Errorf("shadowed declarations share slot %d", info.Slots[outer])
	}
}

func TestChecksRealExamples(t *testing.T) {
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
		f, err := Parse(string(src), e.Name())
		if err != nil {
			t.Fatalf("%s: parse: %v", e.Name(), err)
		}
		if _, err := Check(f); err != nil {
			t.Fatalf("%s failed to type check: %v", e.Name(), err)
		}
	}
}

func TestErrorMessagesAreEnglishAndLocated(t *testing.T) {
	// Every diagnostic must start with file:line:col and read as English.
	msg := checkSrc(t, inMain(`console.log("a" + 1);`))
	if !strings.HasPrefix(msg, "a.tsv:2:") {
		t.Errorf("message is not located: %s", msg)
	}
	if strings.ContainsAny(msg, "áãçéê") {
		t.Errorf("message is not in English: %s", msg)
	}
}

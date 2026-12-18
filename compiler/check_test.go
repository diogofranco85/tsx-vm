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
		{`const x: string | null = 1;`,
			`a.tsv:2:26: cannot assign a value of type number to "x" of type string | null`},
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
			"a.tsv:2:17: operator '**' requires number or bigint, found string"},
		{`let s = "a"; s -= "b";`,
			"a.tsv:2:16: operator '-' requires a numeric type, found string"},
		{`let n = 1; n += "b";`,
			"a.tsv:2:14: operator '+' cannot be applied to number and string"},
		{`let b = true; b &&= 1;`,
			"a.tsv:2:17: operator '&&' cannot be applied to boolean and number"},
		{`let n = 1; n ??= 2;`,
			"a.tsv:2:14: the left side of '??' has type number, which is never null; '??' would never use its right side"},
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
		{`break;`, "a.tsv:2:1: 'break' outside of a loop or switch"},
		{`continue;`, "a.tsv:2:1: 'continue' outside of a loop"},
		{`if (true) { break; }`, "a.tsv:2:13: 'break' outside of a loop or switch"},
		{`while (true) { } break;`, "a.tsv:2:18: 'break' outside of a loop or switch"},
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

		// A loop on the literal `true` (or `for (;;)`) with no break of its own
		// never falls through, as in TS; a break that leaves it keeps the error.
		{`function f(): number { while (true) { if (g()) { break; } } }
		  function g(): boolean { return true; }`,
			`a.tsv:1:10: function "f" must return a value of type number on every path`},
		{`function f(): number { for (;;) { while (g()) { break; } switch (1) { case 1: break; } } }
		  function g(): boolean { return true; }
		  function h(): number { do { if (g()) { break; } } while (true); }`,
			`a.tsv:3:14: function "h" must return a value of type number on every path`},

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
		  function main(): void { const g: () => string = f; }`,
			`a.tsv:2:53: cannot assign a value of type () => number to "g" of type () => string`},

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
	cases := []struct{ body, want string }{
		{`console.table(1);`, "a.tsv:2:9: property 'table' does not exist on console"},
		{`console.log;`, `a.tsv:2:9: "console.log" is a builtin function and cannot be used as a value`},
		{`console;`, `a.tsv:2:1: "console" is a namespace and cannot be used as a value`},
	}
	for _, c := range cases {
		if got := checkSrc(t, inMain(c.body)); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.body, got, c.want)
		}
	}
}

// TestMainIsAnOrdinaryFunction: the entry point is the module's top-level
// code, so `main` needs no particular signature and need not exist.
func TestMainIsAnOrdinaryFunction(t *testing.T) {
	for _, src := range []string{
		``,
		`function f(): void { }`,
		`function main(): number { return 1; } console.log(main());`,
		`function main(a: number): void { console.log(a); } main(1);`,
	} {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%q\n  unexpected error: %s", src, got)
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
	if s := info.Refs[&fn.Params[0]].Slot; s != 0 {
		t.Errorf("param a slot = %d, want 0", s)
	}
	if s := info.Refs[&fn.Params[1]].Slot; s != 1 {
		t.Errorf("param b slot = %d, want 1", s)
	}
	decl := fn.Body.Stmts[0].(*VarDecl)
	if s := info.Refs[decl].Slot; s != 2 {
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

	// The module function is index 0; declarations follow in order.
	if info.FuncIndex[ModuleName] != 0 || info.FuncIndex["a"] != 1 ||
		info.FuncIndex["main"] != 2 || info.FuncIndex["b"] != 3 {
		t.Errorf("FuncIndex = %v, want the module then declaration order", info.FuncIndex)
	}
	if len(info.Sigs) != 4 || info.Sigs[0].Name != ModuleName {
		t.Errorf("Sigs = %+v", info.Sigs)
	}
}

func TestShadowingUsesDistinctSlots(t *testing.T) {
	f, info := checkOK(t, inMain(`const x = 1; { const x = 2; console.log(x); } console.log(x);`))
	fn := f.Funcs[0]
	outer := fn.Body.Stmts[0].(*VarDecl)
	inner := fn.Body.Stmts[1].(*Block).Stmts[0].(*VarDecl)
	if info.Refs[outer] == info.Refs[inner] {
		t.Errorf("shadowed declarations share storage %+v", info.Refs[outer])
	}
}

func TestChecksRealExamples(t *testing.T) {
	entries, err := os.ReadDir("../examples")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".tsv") || e.Name() == "error.tsv" { // error.tsv is a deliberately invalid sample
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

// --- stage 4: top-level code, nullable types, narrowing, aliases ---

func TestTopLevelCodeIsChecked(t *testing.T) {
	for _, src := range []string{
		`let x = 1; x += 1; console.log(x);`,
		`const limit = 3; function f(): number { return limit; } console.log(f());`,
		`let n = 0; function inc(): void { n += 1; } inc();`,
		`for (let i = 0; i < 3; i += 1) { console.log(i); }`,
		`{ const local = 1; console.log(local); }`,
	} {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%s\n  unexpected error: %s", src, got)
		}
	}
}

func TestTopLevelDeclarationsBecomeGlobals(t *testing.T) {
	f, info := checkOK(t, `const a = 1; { const b = 2; console.log(b); } let c = "x";`)
	if got := strings.Join(info.Globals, ","); got != "a,c" {
		t.Errorf("globals = %s, want a,c (a block-scoped b is a local)", got)
	}
	if r := info.Refs[f.Stmts[0]]; !r.Global || r.Slot != 0 {
		t.Errorf("a = %+v, want global 0", r)
	}
	if got := info.LocalCount[info.Module]; got != 1 {
		t.Errorf("module needs %d locals, want 1 (b)", got)
	}
}

func TestNullableTypes(t *testing.T) {
	for _, src := range []string{
		`let s: string | null = null; s = "a"; s = null;`,
		`let s: null | string = "a";`,
		`type Name = string | null; let n: Name = null; n = "a";`,
		`type Id = number; type MaybeId = Id | null; let i: MaybeId = 1;`,
		`function f(x: number | null): void { } f(1); f(null);`,
		`function f(): string | null { return null; }`,
		`function f(): string | null { return "a"; }`,
		`const n = null; console.log(n);`,
		"function f(x: number | null): string { return `${x}`; }",
		`function f(x: number | null): void { console.log(x); }`,
		`type A = string; type B = A;`,     // aliases may chain
		`let x: B = "a"; type B = string;`, // and be used before they are declared
	} {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%s\n  unexpected error: %s", src, got)
		}
	}
}

func TestNullableRules(t *testing.T) {
	cases := []struct{ src, want string }{
		{`function f(x: string | null): string { return x + "a"; }`,
			"a.tsv:1:47: 'x' is possibly null; check it with '!== null' or use '??' before '+'"},
		{`function f(x: number | null): number { return -x; }`,
			"a.tsv:1:48: 'x' is possibly null; check it with '!== null' or use '??' before '-'"},
		{`function f(x: boolean | null): boolean { return !x; }`,
			"a.tsv:1:50: 'x' is possibly null; check it with '!== null' or use '??' before '!'"},
		{`function f(x: boolean | null): void { if (x) { } }`,
			"a.tsv:1:43: 'if' condition must be boolean, found boolean | null; compare with '!== null'"},
		{`function f(x: string | null): string { return x; }`,
			`a.tsv:1:47: cannot return a value of type string | null from function "f" of type string`},
		{`function g(s: string): void { } function f(x: string | null): void { g(x); }`,
			`a.tsv:1:72: argument 1 of "g" expects string, found string | null`},
		{`function f(x: string | null): boolean { return x === "a"; }`,
			"a.tsv:1:50: 'x' is possibly null; check it with '!== null' before comparing with '==='"},
		{`const n = 1; console.log(n === null);`,
			"a.tsv:1:28: this comparison is always false: a value of type number is never null"},
		{`const n = 1; console.log(n !== null);`,
			"a.tsv:1:28: this comparison is always true: a value of type number is never null"},
		{`let x = null;`,
			`a.tsv:1:5: cannot infer a type for "x" from null alone; annotate it, e.g. 'let x: string | null = null'`},
		{`let x: number | i32 = 1;`,
			`a.tsv:1:8: union type 'number | i32' is not supported: number and i32 are both "number" to typeof, so nothing could tell them apart`},
		{`let x: string | void = "a";`,
			"a.tsv:1:17: 'void' cannot be part of a union"},
		{`let x: Missing = 1;`, `a.tsv:1:8: unknown type "Missing"`},
		{`type T = T;`, `a.tsv:1:6: type "T" refers to itself`},
		{`type A = B; type B = A;`, `a.tsv:1:6: type "A" refers to itself`},
		{`type T = number; type T = string;`, `a.tsv:1:23: type "T" is already declared at line 1`},
		{`type number = string;`, `a.tsv:1:6: cannot redeclare the built-in type "number"`},
		{`return;`, "a.tsv:1:1: 'return' is only allowed inside a function"},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestNullish(t *testing.T) {
	for _, src := range []string{
		`function f(x: string | null): string { return x ?? "default"; }`,
		`function f(x: number | null, y: number | null): number { return x ?? y ?? 0; }`,
		`function f(x: number | null, y: number | null): number | null { return x ?? y; }`,
		`let s: string | null = null; s ??= "set"; console.log(s + "!");`,
		`const n = null; console.log(n ?? 1);`,
	} {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%s\n  unexpected error: %s", src, got)
		}
	}
	cases := []struct{ src, want string }{
		{`const n = 1; console.log(n ?? 2);`,
			"a.tsv:1:28: the left side of '??' has type number, which is never null; '??' would never use its right side"},
		{`function f(x: string | null): string { return x ?? 1; }`,
			"a.tsv:1:49: operator '??' cannot be applied to string | null and number"},
		{`function f(x: number | null, y: number | null): number { return x ?? y; }`,
			`a.tsv:1:67: cannot return a value of type number | null from function "f" of type number`},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

// TestNarrowing covers the forms that refine `T | null` to `T`, each paired
// with a near miss that must stay an error. A wrong refinement would let a
// null reach a typed opcode, so the misses matter as much as the hits.
func TestNarrowing(t *testing.T) {
	ok := []string{
		`function f(x: string | null): string { if (x !== null) { return x; } return ""; }`,
		`function f(x: string | null): string { if (null !== x) { return x; } return ""; }`,
		`function f(x: string | null): string { if (x === null) { return ""; } return x; }`,
		`function f(x: string | null): string { if (x === null) { return ""; } else { return x; } }`,
		`function f(x: string | null): string { if (!(x === null)) { return x; } return ""; }`,
		`function f(x: string | null, y: string | null): string { if (x !== null && y !== null) { return x + y; } return ""; }`,
		`function f(x: string | null): boolean { return x !== null && x === "a"; }`,
		`function f(x: string | null): boolean { return x === null || x === "a"; }`,
		`function f(x: string | null): string { while (x !== null) { return x; } return ""; }`,
		`function f(x: string | null): void { for (; x !== null; ) { console.log(x + "!"); x = null; } }`,
		`function f(x: string | null): string { x = "a"; return x; }`,
		`let s: string | null = "a"; console.log(s + "b");`,
		`let g: number | null = 1; if (g !== null) { console.log(g + 1); }`,
		`function f(): void { let i = 0; while (i < 3) { i += 1; } }`,
	}
	for _, src := range ok {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%s\n  unexpected error: %s", src, got)
		}
	}

	bad := []struct{ src, want string }{
		// A refinement ends with its branch.
		{`function f(x: string | null): string { if (x !== null) { } return x; }`,
			`a.tsv:1:67: cannot return a value of type string | null from function "f" of type string`},
		// || proves nothing about x on the true side.
		{`function f(x: string | null, b: boolean): string { if (x !== null || b) { return x; } return ""; }`,
			`a.tsv:1:82: cannot return a value of type string | null from function "f" of type string`},
		// Reassigning to null undoes the refinement.
		{`function f(x: string | null): string { if (x !== null) { x = null; return x; } return ""; }`,
			`a.tsv:1:75: cannot return a value of type null from function "f" of type string`},
		// A loop body that resets the variable invalidates the condition's
		// refinement on the next iteration.
		{`function f(x: number | null): void { for (let i = 0; i < 2; i += 1) { if (x !== null) { } console.log(x + 1); x = null; } }`,
			"a.tsv:1:103: 'x' is possibly null; check it with '!== null' or use '??' before '+'"},
		{`function f(x: number | null): void { if (x !== null) { while (true) { console.log(x + 1); x = null; } } }`,
			"a.tsv:1:83: 'x' is possibly null; check it with '!== null' or use '??' before '+'"},
		// An early exit narrows only if the branch cannot fall through.
		{`function f(x: string | null, b: boolean): string { if (x === null) { if (b) { return ""; } } return x; }`,
			`a.tsv:1:101: cannot return a value of type string | null from function "f" of type string`},
		// After `if (x === null) { x = ... }` only an assignment that kept x
		// non-null would do; assigning null does not.
		{`function f(x: string | null): string { if (x === null) { return ""; } x = null; return x; }`,
			`a.tsv:1:88: cannot return a value of type null from function "f" of type string`},
		// A call may reassign a global.
		{`let g: number | null = 1; function clear(): void { g = null; } if (g !== null) { clear(); console.log(g + 1); }`,
			"a.tsv:1:103: 'g' is possibly null; check it with '!== null' or use '??' before '+'"},
		// What the module proved does not hold inside a function.
		{`let g: number | null = 1; function f(): number { return g; }`,
			`a.tsv:1:57: cannot return a value of type number | null from function "f" of type number`},
		// The right side of && cannot undo what the left side proved.
		{`function f(x: string | null): boolean { return x !== null && (x = null) === null && x === "a"; }`,
			"a.tsv:1:87: 'x' is possibly null; check it with '!== null' before comparing with '==='"},
	}
	for _, c := range bad {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

// --- stage 8: arrays, strings, bigint, library, conversions ---

func TestStage8Accepts(t *testing.T) {
	for _, src := range []string{
		`const xs = [1, 2, 3]; const n: number = xs[0] + xs.length;`,
		`let xs: number[] = []; xs.push(1); xs[0] = 2; xs[0] += 1; xs[0]++; --xs[0];`,
		`const xs: Array<string> = ["a"]; const s: string = xs.join(",");`,
		`const m = [[1], [2, 3]]; const k: number[][] = m; const v: number = m[1][0];`,
		`const xs = [1, null]; const ys: (number | null)[] = xs;`,
		`const ys: (number | null)[] = [1, 2];`,
		`let maybe: number[] | null = null; maybe = [1];`,
		`const xs = [1]; const p: number | null = xs.pop(); const q: number | null = xs.at(-1);`,
		`const s = "abc"; const n: number = s.length; const c: string = s[0];`,
		`const parts: string[] = "a,b".split(","); const all: string[] = "ab".split();`,
		`const s = "abc"; const t: string = s.slice(1) + s.slice(0, 1) + s.padStart(5) + s.padStart(5, "-");`,
		`const i: number = "abc".indexOf("b"); const j: number = "abc".indexOf("b", 1);`,
		`const a: string | null = "x".at(0); const b: number | null = "x".codePointAt(0);`,
		`console.log("a" < "b", "a" <= "b", "a" > "b", "a" >= "b");`,
		`const a = 10n; const b: bigint = a * 2n + a ** 2n - a / 3n % 2n; console.log(-a, a < b, a >= b, a === b);`,
		"const a = 10n; console.log(`${a}`);",
		`const xs = [1]; const ys = xs; console.log(xs === ys, xs !== ys);`,
		`function f(xs: number[] | null, ys: number[]): boolean { return xs === ys || xs === null; }`,
		`const n: number = Math.max(1, 2, 3) + Math.min() + Math.floor(1.5) + Math.PI + Math.random();`,
		`const n: number = Number.MAX_SAFE_INTEGER + Number.EPSILON + NaN + Infinity;`,
		`const b: boolean = isNaN(1) || isFinite(1) || Number.isInteger(1);`,
		`const n: number = parseInt("10") + parseInt("ff", 16) + parseFloat("1.5");`,
		`const x: number = Number("1") + Number(10n) + Number(i32(1)) + Number(i64(1)) + Number(1);`,
		`const s: string = String(1) + String(null) + String(true) + String(1n) + String("a");`,
		`const b: bigint = BigInt(1) + BigInt("2") + BigInt(i32(3)) + BigInt(i64(4));`,
		`const i: i32 = i32(1.0) + i32(i64(2)) + i32(3n); const j: i64 = i64(1) + i64(i) + i64(2n);`,
		`const s: string = (1).toString() + true.toString() + "a".toString() + (1.5).toFixed(1) + (2).toFixed();`,
		`const c = true; const n: number = c ? 1 : 2; const m: number | null = c ? null : 1;`,
		`function f(x: string | null): string { return x !== null ? x : ""; }`,
		`function f(x: string | null): string { return x === null ? "" : x; }`,
		`let i = 0; i++; ++i; i--; --i; const j: number = i++ + ++i;`,
		`let k: i32 = i32(0); k++; let l: i64 = i64(0); l--;`,
		`const xs = [1, 2]; let sum = 0; for (const x of xs) { sum += x; if (x > 1) { break; } continue; }`,
		`for (let s of ["a"]) { s = s + "!"; console.log(s); }`,
		`console.log([1, 2], 1n);`,
		`const xs = [3, 1]; xs.sort(); const ss = ["b"]; const sorted: string[] = ss.sort();`,
		`const xs = [1]; const n: number = xs.unshift(0) + xs.indexOf(1) + xs.lastIndexOf(1); const b: boolean = xs.includes(1);`,
		`const xs = [1]; const ys: number[] = xs.slice().concat(xs.slice(1)).reverse().fill(0);`,
		`const Math = 1; console.log(Math + 1);`, // a variable shadows the namespace
		`function f(xs: number[]): number[] { return xs; } f([]);`,
		`const s: string = [1, 2].toString();`,
	} {
		if got := checkSrc(t, src); got != "" {
			t.Errorf("%s\n  unexpected error: %s", src, got)
		}
	}
}

func TestStage8Rejects(t *testing.T) {
	cases := []struct{ src, want string }{
		{`const xs = [];`,
			"a.tsv:1:12: cannot infer the element type of an empty array; annotate it, e.g. 'let xs: number[] = []'"},
		{`const xs = [null];`, "a.tsv:1:12: cannot infer the element type of an array of nulls; annotate it"},
		{`const xs = [1, "a"];`,
			"a.tsv:1:16: array elements must share one type: found string after number; annotate the array to mix them"},
		{`const xs: number[] = [1, "a"];`, "a.tsv:1:26: array element 2 expects number, found string"},
		{`const xs: string[] = ["a"]; const ys: (string | null)[] = xs;`,
			`a.tsv:1:59: cannot assign a value of type string[] to "ys" of type (string | null)[]`},
		{`const xs = [1]; const s: string = xs[0];`,
			`a.tsv:1:37: cannot assign a value of type number to "s" of type string`},
		{`const xs = [1]; xs[0] = "a";`, "a.tsv:1:25: cannot assign a value of type string to an element of type number"},
		{`const xs = [1]; xs["0"];`, "a.tsv:1:20: an index must be number, found string"},
		{`const n = 1; n[0];`, "a.tsv:1:15: type number cannot be indexed; only arrays, strings and Uint8Array can"},
		{`let s = "a"; s[0] = "b";`, "a.tsv:1:15: cannot assign to a character of a string; strings are immutable"},
		{`const s = "a"; s.foo();`, "a.tsv:1:18: property 'foo' does not exist on type string"},
		{`const s = "a"; s.foo;`, "a.tsv:1:18: property 'foo' does not exist on type string"},
		{`const xs = [1]; xs.size;`, "a.tsv:1:20: property 'size' does not exist on type number[]"},
		{`const n = 1; n.length;`, "a.tsv:1:16: property 'length' does not exist on type number"},
		{`const s = "a"; s.length();`, "a.tsv:1:18: property 'length' of string is not a method"},
		{`const s = "a"; const f = s.trim;`, "a.tsv:1:28: method 'trim' must be called; wrap it in an arrow function to pass it as a value"},
		{`const xs = [1]; xs.map(1);`, `a.tsv:1:24: argument 1 of "map" must be a function taking up to (number, number, number[]), found number`},
		{`const xs = [1]; xs.forEach();`, `a.tsv:1:27: "forEach" expects 1 argument(s), found 0`},
		{`const xs = [1]; xs.sort(1);`, `a.tsv:1:25: argument 1 of "sort" must be a function taking up to (number, number), found number`},
		{`const xs = [true]; xs.sort();`,
			"a.tsv:1:23: 'sort' without a comparator needs number[] or string[], found boolean[]; pass a comparator"},
		{`const s = "a"; s.slice();`, `a.tsv:1:23: "slice" expects 1 to 2 argument(s), found 0`},
		{`const s = "a"; s.trim(1);`, `a.tsv:1:22: "trim" expects 0 argument(s), found 1`},
		{`const s = "a"; s.repeat("2");`, `a.tsv:1:25: argument 1 of "repeat" expects number, found string`},
		{`const xs = [1]; xs.push("a");`, `a.tsv:1:25: argument 1 of "push" expects number, found string`},
		{`const xs = [1]; const n: number = xs.pop();`,
			`a.tsv:1:41: cannot assign a value of type number | null to "n" of type number`},
		{`Math.max("a");`, `a.tsv:1:10: argument 1 of "Math.max" expects number, found string`},
		{`Math.nope(1);`, "a.tsv:1:6: property 'nope' does not exist on Math"},
		{`Math.PI();`, "a.tsv:1:6: property 'PI' does not exist on Math"},
		{`isNaN("x");`, `a.tsv:1:7: argument 1 of "isNaN" expects number, found string`},
		{`const x = Number(true);`, "a.tsv:1:18: cannot convert boolean to number with Number()"},
		{`const x = String([1]);`, "a.tsv:1:18: cannot convert number[] to string with String()"},
		{`const x = BigInt(true);`, "a.tsv:1:18: cannot convert boolean to bigint with BigInt()"},
		{`const x = i32("1");`, "a.tsv:1:15: cannot convert string to i32 with i32()"},
		{`const x = Number(1, 2);`, `a.tsv:1:17: "Number" expects 1 argument(s), found 2`},
		{`function f(m: number | null): void { const x = i32(m); }`,
			"a.tsv:1:52: 'm' is possibly null; check it with '!== null' or use '??' before 'i32()'"},
		{`const s = "a"; const x = s.toFixed(1);`, "a.tsv:1:28: property 'toFixed' does not exist on type string"},
		{`console.log(1n + 1);`, "a.tsv:1:16: operator '+' cannot be applied to bigint and number"},
		{`console.log(+1n);`, "a.tsv:1:13: operator '+' cannot be applied to bigint; use Number(x)"},
		{`const t = true; console.log(t < t);`, "a.tsv:1:31: operator '<' requires a numeric type or string, found boolean"},
		{"const xs = [1]; console.log(`${xs}`);", `a.tsv:1:32: an array cannot be used in a template; convert it with '.join(",")'`},
		{`const c = true; const x = c ? 1 : "a";`, "a.tsv:1:29: the branches of '?:' must have one type, found number and string"},
		{`const x = 1 ? 1 : 2;`, "a.tsv:1:11: '?:' condition must be boolean, found number"},
		{`let s = "a"; s++;`, "a.tsv:1:15: operator '++' requires number, i32 or i64, found string"},
		{`const i = 0; i++;`, `a.tsv:1:14: cannot assign to constant "i"`},
		{`const b = 1n; let c = b; c++;`, "a.tsv:1:27: operator '++' requires number, i32 or i64, found bigint"},
		{`for (const x of 1) { }`, "a.tsv:1:17: 'for...of' needs an array, a string or an iterable (a value with an 'iterator()' method), found number"},
		{`for (const x of [1]) { x = 2; }`, `a.tsv:1:24: cannot assign to constant "x"`},
		{`function f(xs: number[] | null): void { xs.length; }`,
			"a.tsv:1:41: 'xs' is possibly null; check it with '!== null' or use '??' before reading 'length'"},
		{`function f(xs: number[] | null): void { xs[0]; }`,
			"a.tsv:1:41: 'xs' is possibly null; check it with '!== null' or use '??' before indexing"},
		{`let xs: void[] = [];`, "a.tsv:1:9: 'void' cannot be an array element type"},
		{`let xs: Array = [];`, "a.tsv:1:9: 'Array' needs an element type, e.g. 'Array<number>'"},
		{`function parseInt(s: string): number { return 1; }`, `a.tsv:1:10: cannot redeclare the builtin function "parseInt"`},
		{`const x = parseInt;`, `a.tsv:1:11: "parseInt" is a builtin function and cannot be used as a value`},
		{`const s: string = null.toString();`, "a.tsv:1:24: property 'toString' does not exist on type null"},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

// TestElementsAreNotNarrowed: a check on `xs[0]` proves nothing about the
// next read, because another reference to the same array may write it.
// Narrowing stays on plain variables.
func TestElementsAreNotNarrowed(t *testing.T) {
	bad := []struct{ src, want string }{
		{`function f(xs: (number | null)[]): number { if (xs[0] !== null) { return xs[0]; } return 0; }`,
			`a.tsv:1:76: cannot return a value of type number | null from function "f" of type number`},
		{`function f(xs: (number | null)[]): number { return xs[0] + 1; }`,
			"a.tsv:1:54: the element is possibly null; check it with '!== null' or use '??' before '+'"},
	}
	for _, c := range bad {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
	// Copying the element into a variable is the idiom that narrows.
	if got := checkSrc(t, `function f(xs: (number | null)[]): number { const x = xs[0]; if (x !== null) { return x; } return 0; }`); got != "" {
		t.Errorf("unexpected error: %s", got)
	}
	// An assignment nested in an element write still ends the narrowing.
	if got := checkSrc(t, `function f(x: number | null, xs: number[]): number { if (x !== null) { xs[0] = (x = null) ?? 0; return x; } return 0; }`); got !=
		`a.tsv:1:104: cannot return a value of type null from function "f" of type number` {
		t.Errorf("got %s", got)
	}
}

func TestLocalNames(t *testing.T) {
	f, info := checkOK(t, `function f(a: number, b: number): number { const c = a + b; { const d = c; } return c; }
{ const m = 1; for (const x of [m]) { console.log(x); } }`)
	if got := strings.Join(info.LocalNames[f.Funcs[0]], ","); got != "a,b,c,d" {
		t.Errorf("f locals = %s, want a,b,c,d", got)
	}
	if got := strings.Join(info.LocalNames[info.Module], ","); got != "m,x" {
		t.Errorf("module locals = %s, want m,x", got)
	}
}

// TestAlwaysNullVariableIsExplained: a nullable variable the flow knows is
// null is reported as such, not as a missing member of the type null.
func TestAlwaysNullVariableIsExplained(t *testing.T) {
	cases := []struct{ src, want string }{
		{"const s: string | null = null\nconsole.log(s.length)",
			"a.tsv:2:13: 's' is always null here; assign it a value or use '??' before reading 'length'"},
		{"let n: number | null = null\nconsole.log(n + 1)",
			"a.tsv:2:13: 'n' is always null here; assign it a value or use '??' before '+'"},
	}
	for _, c := range cases {
		if got := checkSrc(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

package compiler

import "testing"

const using43 = `class R { dispose(): void { console.log("d") } }
class A { async asyncDispose(): Promise<void> { } }
class B { close(): void { } }
`

func TestStage43Reject(t *testing.T) {
	cases := []struct{ src, want string }{
		{using43 + `function f(): void { using x = new B() }`,
			`a.tsv:4:32: 'using x' needs a value with a dispose(): void method (a Disposable), found B`},
		{using43 + `function f(): void { using x = new A() }`,
			`a.tsv:4:32: 'using' needs a value with dispose(): void, but A only has asyncDispose(): Promise<void>; write 'await using x = ...'`},
		{using43 + `function f(): void { await using x = new A() }`,
			`a.tsv:4:22: 'await using' is only allowed in an async function or at the top level of the module`},
		{using43 + `async function f(): Promise<void> { await using x = new B() }`,
			`a.tsv:4:53: 'await using x' needs a value with a dispose(): void method (a Disposable), found B`},
		{using43 + `function f(): void { using x = 5 }`,
			`a.tsv:4:32: 'using x' needs a value with a dispose(): void method (a Disposable), found number`},
		{using43 + `function f(): void { using x = new R()` + "\n" + ` x = new R() }`,
			`a.tsv:5:2: cannot assign to constant "x"`},
		{using43 + `using x = new R()`, `a.tsv:4:1: 'using' is only allowed directly in a block ({ ... }), not at the top level of a file or as the body of if, for or while`},
	}
	for _, c := range cases {
		if got := checkOrParse(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestStage43Check(t *testing.T) {
	for _, src := range []string{
		using43 + `function f(r: R | null): void { using x = r; const using = 1; console.log(using) }`,
		using43 + `async function f(): Promise<void> { await using x = new R(); await using y = new A() }`,
		`const using = 1; const y = using; console.log(y)`,
	} {
		checkOK(t, src)
	}
}

const catch70 = `class A extends Error {}
class B extends A {}
`

func TestTypedCatchReject(t *testing.T) {
	cases := []struct{ src, want string }{
		{catch70 + "function f(): void {\n try { } catch (e) { } catch (e: A) { } }",
			`a.tsv:4:24: this catch clause is unreachable: an earlier catch clause without a type (or typed 'Error') catches everything; put it last`},
		{catch70 + "function f(): void {\n try { } catch { } catch (e: A) { } }",
			`a.tsv:4:20: this catch clause is unreachable: an earlier catch clause without a type (or typed 'Error') catches everything; put it last`},
		{catch70 + "function f(): void {\n try { } catch (e: Error) { } catch (e: A) { } }",
			`a.tsv:4:31: this catch clause is unreachable: an earlier catch clause without a type (or typed 'Error') catches everything; put it last`},
		{catch70 + "function f(): void {\n try { } catch (e: A) { } catch (e: B) { } }",
			`a.tsv:4:37: this catch clause is unreachable: B is already caught by an earlier clause`},
		{catch70 + "function f(): void {\n try { } catch (e: string) { } }",
			`a.tsv:4:20: a catch variable can only be typed as an Error class or a union of them, found string`},
		{catch70 + "function f(): void {\n try { } catch (e: A | null) { } }",
			`a.tsv:4:20: a catch variable can only be typed as an Error class or a union of them, found A | null`},
	}
	for _, c := range cases {
		if got := checkOrParse(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestTypedCatchCheck(t *testing.T) {
	checkOK(t, catch70+`function f(): number {
 try { return 1 } catch (e: B) { return 2 } catch (e: A) { return e.message.length } catch (e) { return 3 } }`)
	checkOK(t, catch70+`function f(): void { try { } catch (e: A | B) { console.log(e.message) } catch { } }`)
}

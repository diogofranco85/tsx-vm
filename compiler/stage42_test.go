package compiler

import "testing"

const gen42 = `function run<R>(fn: (n: number) => Promise<R>): Promise<R> { return fn(1) }
function pick<T>(xs: T[]): T { return xs[0] }
function none<T>(): T[] { return [] }
extension<T> T[] { first2(d: T): T { return this.length > 0 ? this[0] : d } }
`

func TestStage42Check(t *testing.T) {
	for _, src := range []string{
		gen42 + `async function main(): Promise<void> { const n: number = await run(async (x) => x + 1); console.log(n) }`,
		gen42 + `async function main(): Promise<void> { const s: string = await run(async (x: number) => "a"); console.log(s) }`,
		gen42 + `function main(): void { const xs: number[][] = [none(), [1]]; const y = pick([none(), [1]]); console.log(xs, y) }`,
		gen42 + `function main(): void { const x: string = ["a"].first2("b"); const n: number = [1].first2(2); console.log(x, n) }`,
	} {
		checkOK(t, src)
	}
}

func TestStage42Reject(t *testing.T) {
	cases := []struct{ src, want string }{
		{gen42 + `function main(): void { const a = [none(), none()]; console.log(a) }`,
			`a.tsv:5:40: cannot infer type argument "T" of "none" from the arguments; write the type arguments explicitly`},
		{gen42 + `function main(): void { const s = "a".first2("b"); console.log(s) }`,
			`a.tsv:5:39: property 'first2' does not exist on type string`},
		{gen42 + `function main(): void { const s = [1].first2("b"); console.log(s) }`,
			`a.tsv:5:46: argument 2 of "ext$T[]$first2" expects number, found string`},
		{`extension<T> { }`, `a.tsv:1:17: expected '{', found end of file`},
	}
	for _, c := range cases {
		if got := checkOrParse(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

// checkOrParse is checkSrc for sources that may fail to parse.
func checkOrParse(t *testing.T, src string) string {
	t.Helper()
	f, err := Parse(src, "a.tsv")
	if err != nil {
		return err.Error()
	}
	if _, err := Check(f); err != nil {
		return err.Error()
	}
	return ""
}

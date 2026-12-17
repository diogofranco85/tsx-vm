package compiler

import "testing"

func TestPromiseCatchAndRejectTypes(t *testing.T) {
	for _, src := range []string{
		`const a: Promise<number> = Promise.reject<number>(new Error("x")).catch((e) => 0)`,
		`const a: Promise<string | number> = Promise.resolve("a").catch((e) => 0)`,
		`const a: Promise<string | null> = Promise.resolve("a").catch((e) => { console.log(e.message) })`,
		`const a: Promise<string> = Promise.reject<number>(new Error("x")).then((v: number): string => "v")`,
		`const a: Promise<never> = Promise.reject(new Error("x"))`,
	} {
		checkOK(t, src)
	}
	for _, c := range []struct{ src, want string }{
		{"const p = Promise.resolve(\"a\").catch((e) => { })\nconst s: string = p", `a.tsv:2:19: cannot assign a value of type Promise<string | null> to "s" of type string`},
		{"const p: Promise<string> = Promise.reject<number>(new Error(\"x\"))", ""},
		{"const p = Promise.reject<void>(new Error(\"x\"))", "a.tsv:1:26: 'Promise.reject' cannot have type argument void"},
	} {
		got := checkSrc(t, c.src)
		if c.want == "" {
			if got == "" {
				t.Errorf("%q: want an error", c.src)
			}
		} else if got != c.want {
			t.Errorf("%q\n got  %s\n want %s", c.src, got, c.want)
		}
	}
}

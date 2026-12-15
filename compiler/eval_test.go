package compiler

import (
	"strings"
	"testing"
)

const evalSrc = `class P { constructor(public x: number) {} }
function f(a: number): number { return a }
console.log(f(1))
`

func TestEvalProgram(t *testing.T) {
	p, err := EvalProgram("e.tsv", evalSrc, "this.x + f(a)", []EvalParam{{"this", "P"}, {"a", "number"}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, fn := range p.Functions {
		found = found || fn.Name == EvalFunc
	}
	if !found {
		t.Fatalf("no %s function in the program", EvalFunc)
	}
}

func TestEvalProgramErrorsPointInsideTheExpression(t *testing.T) {
	for _, c := range []struct{ expr, want string }{
		{"a + zzz", "<expr>:1:5:"},
		{"a = 3", "<expr>:1:3: evaluation is read-only"},
		{"a++", "evaluation is read-only"},
		{`a + "s"`, "<expr>:1:"},
	} {
		_, err := EvalProgram("e.tsv", evalSrc, c.expr, []EvalParam{{"a", "number"}})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: got %v, want %q", c.expr, err, c.want)
		}
	}
}

func TestGeneratorReturnCarriesTheClosingLine(t *testing.T) {
	p, err := BuildSource("g.tsv", "function* g(): Generator<number> {\n  yield 1\n}\nfor (const x of g()) { console.log(x) }\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range p.Functions {
		if f.Name == "g" && f.Gen {
			if last := f.Lines[len(f.Lines)-1]; last.Line != 3 {
				t.Errorf("the final return is on line %d, want 3 (the closing brace)", last.Line)
			}
			return
		}
	}
	t.Fatal("no generator body")
}

func TestEvalParseErrorAtTheEndIsRemapped(t *testing.T) {
	_, err := EvalProgram("e.tsv", evalSrc, "a +", []EvalParam{{"a", "number"}})
	if err == nil || !strings.Contains(err.Error(), "<expr>:1:4:") {
		t.Errorf("got %v", err)
	}
}

func TestEvalProgramSpread(t *testing.T) {
	if _, err := EvalProgram("e.tsv", evalSrc, "[...xs, 1].length", []EvalParam{{"xs", "number[]"}}); err != nil {
		t.Fatal(err)
	}
}

func TestEvalProgramTaggedTemplate(t *testing.T) {
	src := "function tag(s: string[], v: number[]): number { return v.length }\nfunction main(): void { const xs: number[] = [1]; console.log(xs.length) }\n"
	if _, err := EvalProgram("e.tsv", src, "tag`a${xs[0]}b`", []EvalParam{{"xs", "number[]"}}); err != nil {
		t.Fatal(err)
	}
}

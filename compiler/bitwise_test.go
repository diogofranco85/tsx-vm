package compiler

import (
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func TestBitwiseDiagnostics(t *testing.T) {
	cases := []struct{ src, want string }{
		{"const a = 1n & 1", "a.tsv:1:14: operator '&' cannot be applied to bigint and number"},
		{"const a = 1 << 1n", "a.tsv:1:13: operator '<<' cannot be applied to number and bigint"},
		{"const a = 1n >>> 1n", "a.tsv:1:14: BigInts have no unsigned right shift, use >> instead"},
		{`const a = "x" | "y"`, "a.tsv:1:15: operator '|' requires a numeric type, found string"},
		{"const a = true ^ false", "a.tsv:1:16: operator '^' requires a numeric type, found boolean"},
		{`const a = ~"s"`, "a.tsv:1:11: operator '~' requires a numeric type, found string"},
		{"let a = 1\na >>>= 1n", "a.tsv:2:3: operator '>>>' cannot be applied to number and bigint"},
		{"const a = 1 > > 1", "a.tsv:1:15: expected an expression, found '>'"},
	}
	for _, c := range cases {
		if got := checkOrParse(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestBitwiseBytecode(t *testing.T) {
	src := `type G = Array<Array<number>>
function f(a: number, b: number): number { return (a & b) >>> 1 | ~a << 2 >> 1 ^ b }
function g(a: bigint): bigint { return a << 2n | ~a }
let z = 1
z >>>= 1
console.log(f(5, 3), g(1n), z)
`
	p, err := Build(src, "a.tsv")
	if err != nil {
		t.Fatal(err)
	}
	if err := vm.Verify(p); err != nil {
		t.Fatal(err)
	}
	image, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	q, err := vm.Unmarshal(image)
	if err != nil {
		t.Fatal(err)
	}
	if err := vm.Verify(q); err != nil {
		t.Fatal(err)
	}
	dis := q.Disassemble()
	for _, op := range []string{"BIT_AND", "BIT_OR", "BIT_XOR", "BIT_NOT", "SHL", "SHR", "USHR"} {
		if !strings.Contains(dis, op) {
			t.Errorf("disassembly lacks %s", op)
		}
	}
}

func TestShiftsStayGenericBrackets(t *testing.T) {
	if got := checkOrParse(t, "let m: Map<string, Array<Array<number>>> = new Map<string, Array<Array<number>>>()\nconst a = 8 >> 1 >>> 1 << 2\nlet x = 1\nx <<= 1"); got != "" {
		t.Error(got)
	}
}

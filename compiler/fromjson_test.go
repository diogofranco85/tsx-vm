package compiler

import "testing"

// fromJson<C> and toJson<C> are refused where the type cannot be built (or
// written) field by field, at the instantiation site, naming the field.
func TestFromJsonReject(t *testing.T) {
	imp := `import { fromJson, toJson } from "tsv:decorators"` + "\n"
	cases := []struct{ src, want string }{
		{"class P { x: number = 0\n private y: number = 1 }\nconst p = fromJson<P>(JSON.parse(\"{}\"))",
			`a.tsv:4:19: P cannot be read or written as JSON: P.y is private: a class is built from JSON without its constructor, so every instance field must be public (use a record, or parse into an interface and construct the class from it)`},
		{"class B { private s: string = \"\" }\nclass P extends B { x: number = 0 }\nconst p = fromJson<P>(JSON.parse(\"{}\"))",
			`a.tsv:4:19: P cannot be read or written as JSON: B.s is private: a class is built from JSON without its constructor, so every instance field must be public (use a record, or parse into an interface and construct the class from it)`},
		{"class A { x: bigint = 1n }\nconst p = fromJson<A>(JSON.parse(\"{}\"))",
			`a.tsv:3:19: A cannot be read or written as JSON: x: the type bigint cannot be read from JSON`},
		{"class A { d: Date = new Date() }\nconst p = fromJson<A>(JSON.parse(\"{}\"))",
			`a.tsv:3:19: A cannot be read or written as JSON: d: a class cannot be built from JSON; parse into an interface, a record or a type with the same fields and construct the class from it`},
		{"class A { next: A | null = null }\nconst p = fromJson<A>(JSON.parse(\"{}\"))",
			`a.tsv:3:19: A cannot be read or written as JSON: next: recursive types are not supported`},
		{"class A { x: number = 0\n private m: Map<string, number> = new Map<string, number>() }\nconst p = toJson<A>(new A())\nconst q = fromJson<A>(JSON.parse(\"{}\"))",
			`a.tsv:5:19: A cannot be read or written as JSON: A.m is private: a class is built from JSON without its constructor, so every instance field must be public (use a record, or parse into an interface and construct the class from it)`},
	}
	for _, c := range cases {
		if got := checkOrParse(t, imp+c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

func TestFromJsonAccepts(t *testing.T) {
	checkOK(t, `import { fromJson, toJson } from "tsv:decorators"
class A { x: number = 0; tags: string[] = []; n: string | null = null }
class B extends A { a: A = new A() }
record R(a: A, b: B[])
const r = fromJson<R>(JSON.parse("{}"))
const j = toJson<B>(r.b[0])
const c = JSON.parse<B>("{}")`)
}

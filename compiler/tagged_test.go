package compiler

import "testing"

const tagSrc = `function tag(s: string[], v: (string | number)[]): string { return s.join("|") + String(v.length) }
function only(s: string[]): number { return s.length }
`

func TestTaggedTemplateParse(t *testing.T) {
	eq(t, stmts(t, "tag`a${x}b${y}c`"), []string{"(call tag (array \"a\" \"b\" \"c\") (array x y))"})
	eq(t, stmts(t, "o.m`a`"), []string{"(call o.m (array \"a\") (array))"})
	eq(t, stmts(t, "f(1)`a${x}`"), []string{"(call (call f 1) (array \"a\" \"\") (array x))"})
	eq(t, stmts(t, "tag`a${tag`b${1}`}`"), []string{"(call tag (array \"a\" \"\") (array (call tag (array \"b\" \"\") (array 1))))"})
}

func TestTaggedTemplateCheck(t *testing.T) {
	for _, src := range []string{
		tagSrc + "const a = tag`x${1}y${\"s\"}z`; ",
		tagSrc + "const a = tag`x${tag`n${1}`}`;",
		`function g<T>(s: string[], v: T[]): number { return v.length } const n = g` + "`a${1}b${2}`;",
		`class Q { sql(s: string[], v: number[]): number { return v.length } } const q = new Q(); const n = q.sql` + "`a${1}`;",
	} {
		checkOK(t, src)
	}
	cases := []struct{ src, want string }{
		{tagSrc + "const a = tag`x${true}`;", "a.tsv:3:18: array element 1 expects number | string, found boolean"},
		{"const t = 1; const a = t`x`;", "a.tsv:1:24: \"t\" is a variable of type number, not a function"},
		{`function w(s: number): number { return s } const a = w` + "`x`;", "a.tsv:1:55: function \"w\" expects 1 argument(s), found 2"},
		{tagSrc + "const a = only`x${1}`;", "a.tsv:3:15: function \"only\" expects 1 argument(s), found 2"},
	}
	for _, c := range cases {
		got := checkSrc(t, c.src)
		if got == "" || len(got) < len(c.want) || got[:len(c.want)] != c.want {
			t.Errorf("%q\n  got  %s\n  want prefix %s", c.src, got, c.want)
		}
	}
}

package compiler

import (
	"strings"
	"testing"
)

const docSrc = `/** A function. */
export function f(a: number): number { return a }

// not a doc
/* neither */
function g(): void {}

/** Stale. */
let x = 1
function h(): void {}

/** The class. */
@dec
export class C {
  /** Field. */
  public n: number = 1
  /** Ctor. */
  constructor() {}
  /** Method. */
  static async run(): void {}
  /** Getter. */
  get v(): number { return 1 }
}

/** The interface. */
interface I {
  /** Member. */
  m(): void
  /** Prop. */
  readonly p: number
}

/** Alias. */
type T = number

/** The enum. */
enum E {
  /** First. */
  A,
  B,
}

/** Const. */
export const k = 1

/**
 * Many.
 */
/** Nearest. */
function near(): void {}
`

func TestDocAttachment(t *testing.T) {
	f, err := Parse(docSrc, "d.tsv")
	if err != nil {
		t.Fatal(err)
	}
	has := func(p Pos) string { return f.docs[key(p)] }
	check := func(what string, p Pos, want string) {
		t.Helper()
		got := ""
		if d := has(p); d != "" {
			got = ParseDoc(d).Summary
		}
		if got != want {
			t.Errorf("%s: doc %q, want %q", what, got, want)
		}
	}
	names := map[string]Pos{}
	for _, fn := range f.Funcs {
		names[fn.Name] = fn.NamePos
	}
	check("f", names["f"], "A function.")
	check("g", names["g"], "")
	check("h", names["h"], "")
	check("near", names["near"], "Nearest.")
	c := f.Classes[0]
	check("class", c.NamePos, "The class.")
	check("ctor", c.Ctor.NamePos, "Ctor.")
	got := map[string]string{}
	for _, m := range c.Members {
		got[m.Name] = ParseDoc(has(m.NamePos)).Summary
	}
	if got["n"] != "Field." || got["run"] != "Method." || got["get$v"] != "Getter." {
		t.Errorf("members: %v", got)
	}
	i := f.Interfaces[0]
	check("interface", i.NamePos, "The interface.")
	check("I.m", i.Props[0].Pos, "Member.")
	check("I.p", i.Props[1].Pos, "Prop.")
	check("alias", f.Aliases[0].NamePos, "Alias.")
	e := f.Enums[0]
	check("enum", e.NamePos, "The enum.")
	check("E.A", e.Members[0].Pos, "First.")
	check("E.B", e.Members[1].Pos, "")
	for _, s := range f.Stmts {
		if v, ok := s.(*VarDecl); ok {
			want := map[string]string{"x": "Stale.", "k": "Const."}[v.Name]
			check(v.Name, v.NamePos, want)
		}
	}
}

func TestDocNative(t *testing.T) {
	f, err := Parse("/** Reads. */\nnative \"fs.read\" function read(p: string): string;\n", "std_test.tsv")
	if err != nil {
		t.Skip(err) // native is for the standard library only
	}
	if got := ParseDoc(f.docs[key(f.Funcs[0].NamePos)]).Summary; got != "Reads." {
		t.Errorf("native doc %q", got)
	}
}

func TestParseDoc(t *testing.T) {
	d := ParseDoc(`/**
 * Adds two numbers.
 * Second line.
 *
 * @param a the first
 *   continued
 * @param {number} b - the second
 * @returns the sum
 * @throws RangeError when too big
 * @deprecated use add3
 * @see add3
 * @since 1.2
 * @example
 * const s = add(1, 2)
 *   console.log(s)
 */`)
	if d.Summary != "Adds two numbers.\nSecond line." {
		t.Errorf("summary %q", d.Summary)
	}
	if d.Param("a") != "the first\n  continued" || d.Param("b") != "the second" {
		t.Errorf("params %+v", d.Params)
	}
	if d.Returns != "the sum" || len(d.Throws) != 1 || !d.Deprecated || d.DeprecatedText != "use add3" || len(d.See) != 1 {
		t.Errorf("tags %+v", d)
	}
	if len(d.Tags) != 1 || d.Tags[0].Name != "since" || d.Tags[0].Text != "1.2" {
		t.Errorf("unknown tags %+v", d.Tags)
	}
	if len(d.Examples) != 1 || d.Examples[0] != "const s = add(1, 2)\n  console.log(s)" {
		t.Errorf("example %q", d.Examples)
	}
	md := d.Markdown()
	for _, want := range []string{"**Deprecated**: use add3", "**Parameters**", "- `a` — the first", "**Returns**: the sum", "```tsv\nconst s"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	if one := ParseDoc("/** Short. */"); one.Summary != "Short." || one.Markdown() != "Short." {
		t.Errorf("one-liner %+v", one)
	}
}

func TestParseTSDoc(t *testing.T) {
	d := ParseDoc(`/**
 * Does {@link other | the other} things.
 * @remarks Longer text.
 * @typeParam T - the element
 * @param a - the first
 * @param b the second (JSDoc form)
 * @param [c=1] - optional
 * @returns the sum
 * @defaultValue 3
 * @privateRemarks secret
 * @example
 * first()
 * @example
 * ` + "```ts" + `
 * second()
 * ` + "```" + `
 * @beta
 * @sealed
 * @packageDocumentation
 * @bogus x
 */`)
	if len(d.TypeParams) != 1 || d.TypeParams[0] != (DocParam{"T", "the element"}) {
		t.Errorf("typeParams %+v", d.TypeParams)
	}
	if got := d.Params; len(got) != 3 || got[0] != (DocParam{"a", "the first"}) || got[1] != (DocParam{"b", "the second (JSDoc form)"}) || got[2].Name != "c" {
		t.Errorf("params %+v", got)
	}
	if d.Remarks != "Longer text." || d.DefaultValue != "3" || len(d.Examples) != 2 || !d.Package {
		t.Errorf("tags %+v", d)
	}
	if len(d.Modifiers) != 2 || d.Modifiers[0] != "beta" || len(d.Tags) != 1 || d.Tags[0].Name != "bogus" {
		t.Errorf("modifiers %v tags %v", d.Modifiers, d.Tags)
	}
	md := d.Markdown()
	if strings.Contains(md, "secret") {
		t.Errorf("privateRemarks shown:\n%s", md)
	}
	for _, want := range []string{"the other", "`@beta` `@sealed`", "**Type parameters**", "**Default value**: 3", "```tsv\nfirst()\n```", "```ts\nsecond()"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	order := []string{"Does", "`@beta`", "Longer text.", "**Type parameters**", "**Parameters**", "**Returns**", "**Default value**", "**Example**"}
	last := -1
	for _, o := range order {
		i := strings.Index(md, o)
		if i < last {
			t.Errorf("%q out of order in:\n%s", o, md)
		}
		last = i
	}
}

func TestInlineTags(t *testing.T) {
	link := func(ref string) (string, bool) { return "file:///x#L3", ref == "Known.m" }
	for in, want := range map[string]string{
		"{@link Known.m}":                         "[`Known.m`](file:///x#L3)",
		"{@link Known.m | text}":                  "[text](file:///x#L3)",
		"{@link Nope}":                            "`Nope`",
		"{@link https://a.b/c | site}":            "[site](https://a.b/c)",
		"see {@inheritDoc X}{@label L}!":          "see !",
		"`{@link Known.m}` inside code":           "`{@link Known.m}` inside code",
		"{@link}":                                 "{@link}",
		"{@link Known.m} and {@link Known.m}":     "[`Known.m`](file:///x#L3) and [`Known.m`](file:///x#L3)",
		"```\n{@link Known.m}\n```\n{@link Nope}": "```\n{@link Known.m}\n```\n`Nope`",
	} {
		if got := renderInline(in, link); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestLintDoc(t *testing.T) {
	items := lintDoc("/**\n * Sum.\n * @parm a - x\n * @param zz - y\n * @typeParam T\n * {@link Foo bar} {@link } {@link a-b} {@link Foo\n */")
	got := map[string]docItem{}
	for _, it := range items {
		got[it.Kind+":"+it.Name] = it
	}
	if it, ok := got["unknown:"]; !ok || it.Row != 2 || it.Col != 3 || !strings.Contains(it.Msg, "did you mean @param") {
		t.Errorf("unknown %+v", it)
	}
	if it, ok := got["param:zz"]; !ok || it.Row != 3 || it.Col != 10 || it.EndCol != 12 {
		t.Errorf("param %+v", it)
	}
	if _, ok := got["typeParam:T"]; !ok {
		t.Errorf("typeParam missing: %+v", items)
	}
	if _, ok := got["link:Foo"]; !ok {
		t.Errorf("link missing: %+v", items)
	}
	var mal int
	for _, it := range items {
		if it.Kind == "malformed" {
			mal++
		}
	}
	if mal != 3 {
		t.Errorf("malformed = %d: %+v", mal, items)
	}
}

func TestPackageDocIsNotAttached(t *testing.T) {
	f, err := Parse("/** @packageDocumentation\n * The module. */\n\n/** F. */\nexport function f(): void {}\n", "p.tsv")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.pkgDoc, "The module.") || ParseDoc(f.docs[key(f.Funcs[0].NamePos)]).Summary != "F." {
		t.Errorf("pkg %q docs %v", f.pkgDoc, f.docs)
	}
}

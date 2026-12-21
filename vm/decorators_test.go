package vm_test

import (
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

const decPrelude = `import { MetadataKey, metadataOf, ClassDecorator, MethodDecorator, FieldDecorator, ParameterDecorator } from "tsv:decorators"
const Tag = new MetadataKey<string>("tag")
const Count = new MetadataKey<number>("count")
function log(label: string): (ctx: ClassDecorator) => void {
  return (ctx: ClassDecorator): void => { console.log("class", label, ctx.name, ctx.kind, ctx.static) }
}
function m(label: string): (ctx: MethodDecorator) => void {
  return (ctx: MethodDecorator): void => { console.log("method", label, ctx.name, ctx.static) }
}
function f(label: string): (ctx: FieldDecorator) => void {
  return (ctx: FieldDecorator): void => { console.log("field", label, ctx.name, ctx.static) }
}
function p(label: string): (ctx: ParameterDecorator) => void {
  return (ctx: ParameterDecorator): void => { console.log("param", label, ctx.method, ctx.index, ctx.name, ctx.static) }
}
`

func decRun(t *testing.T, src string) (string, error) {
	t.Helper()
	return runHost(t, decPrelude+src, &vm.Host{})
}

func TestDecoratorsRunInTC39OrderBeforeModuleCode(t *testing.T) {
	out, err := decRun(t, `
console.log("before")
@log("a") @log("b")
class A {
  @f("1") x: number = 1
  constructor(@p("c1") a: number, @p("c2") b: number) {}
  @m("1") @m("2") run(@p("r0") q: string): void {}
  @m("s") static make(): void {}
  @f("s") static count: number = 0
  @f("2") y: number = 2
}
console.log("after")
`)
	if err != nil {
		t.Fatal(err)
	}
	// Statics first, then the members and parameters in source order; stacked decorators bottom-up; the class's own last. All of it
	// runs where the class is declared, ahead of the code that follows it,
	// and the module's earlier code runs first.
	want := strings.Join([]string{
		"before",
		"method s make true",
		"field s count true",
		"field 1 x false",
		"param c1 constructor 0 a false",
		"param c2 constructor 1 b false",
		"method 2 run false",
		"method 1 run false",
		"param r0 run 0 q false",
		"field 2 y false",
		"class b A class false",
		"class a A class false",
		"after",
	}, "\n") + "\n"
	if out != want {
		t.Errorf("order:\n got %q\nwant %q", out, want)
	}
}

func TestMetadataRoundTripAndInheritance(t *testing.T) {
	out, err := decRun(t, `
function tag(v: string): (ctx: ClassDecorator) => void {
  return (ctx: ClassDecorator): void => { ctx.metadata.set(Tag, v) }
}
function mtag(v: string): (ctx: MethodDecorator) => void {
  return (ctx: MethodDecorator): void => { ctx.metadata.set(Tag, v); ctx.metadata.set(Count, 7) }
}
function ptag(ctx: ParameterDecorator): void { ctx.metadata.set(Tag, ctx.name) }
@tag("base") class Base { @mtag("m") go(@ptag a: number): void {} }
@tag("child") class Child extends Base {}
class Plain extends Base {}
class Bare {}
const b = metadataOf(Base)
const c = metadataOf(Child)
console.log(b.get(Tag), c.get(Tag), metadataOf(Plain).get(Tag), metadataOf(Bare).get(Tag))
console.log(c.getAll(Tag))
console.log(c.member("go").get(Tag), c.member("go").get(Count), c.member("nope").get(Tag))
console.log(c.param("go", 0).get(Tag), c.param("go", 1).get(Tag))
console.log(c.memberNames(Tag, false), c.memberNames(Tag, true))
`)
	if err != nil {
		t.Fatal(err)
	}
	want := "base child base null\n[ 'base', 'child' ]\nm 7 null\na null\n[ 'go' ] []\n"
	if out != want {
		t.Errorf("metadata:\n got %q\nwant %q", out, want)
	}
}

func TestTypeRefsDescribeConstructorParameters(t *testing.T) {
	out, err := decRun(t, `
interface Store { get(k: string): string | null }
class Dep {}
final class Box<T> { v: T | null = null }
type Cb = (n: number) => void
@log("x")
class Svc {
  constructor(a: Dep, b: Store, c: Dep | null, d: Box<number>, e: Dep[], f: Map<string, Store[]>, g: string, h: Cb, i: Promise<Dep>, j: (number | string)) {}
}
for (const r of metadataOf(Svc).constructorParams()) {
  const ref = r.classRef
  console.log(r.name, r.kind, r.nullable, r.args.length, ref !== null ? ref.name : "-", r.toString())
}
const refs = metadataOf(Svc).constructorParams()
console.log(refs[3].args[0].name, refs[5].args[1].args[0].kind, refs[0].classRef === metadataOf(Svc).constructorParams()[2].classRef)
`)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"class x Svc class false",
		"Dep class false 0 Dep Dep",
		"Store interface false 0 - Store",
		"Dep class true 0 Dep Dep | null",
		"Box class false 1 Box<number> Box<number>",
		"Array array false 1 - Array<Dep>",
		"Map class false 2 Map<string, Store[]> Map<string, Array<Store>>",
		"string primitive false 0 - string",
		"Function function false 2 - Function<number, void>",
		"Promise class false 1 - Promise<Dep>",
		"union union false 2 - number | string",
		"number interface true",
	}, "\n") + "\n"
	if out != want {
		t.Errorf("type refs:\n got %q\nwant %q", out, want)
	}
}

func TestADecoratorThatThrowsStopsTheProgramNamingItsSite(t *testing.T) {
	out, err := decRun(t, `
function boom(ctx: MethodDecorator): void { throw new Error("no good") }
console.log("start")
class A {
  @boom run(): void {}
}
console.log("unreachable")
`)
	if out != "start\n" {
		t.Errorf("output %q", out)
	}
	if err == nil || !strings.Contains(err.Error(), "decorator @boom on A.run") || !strings.Contains(err.Error(), "t.tsv:") ||
		!strings.Contains(err.Error(), "threw Error: no good") {
		t.Errorf("error %v does not name the decorator site", err)
	}
}

func TestClassHandleIsAnIdentityUsableAsAMapKey(t *testing.T) {
	out, err := decRun(t, `
const seen = new Map<ClassHandle, string>()
function reg(ctx: ClassDecorator): void { seen.set(ctx.class, ctx.name) }
function reg2(ctx: MethodDecorator): void { console.log(seen.has(ctx.class)) }
@reg class A { @reg2 m(): void {} }
@reg class B {}
console.log(seen.size, seen.get(metadataOf(A).handle), seen.get(metadataOf(B).handle), metadataOf(A).handle === metadataOf(A).handle)
`)
	if err != nil {
		t.Fatal(err)
	}
	if want := "false\n2 A B true\n"; out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

func TestRecordComponentDecoratorsAreFieldDecorators(t *testing.T) {
	out, err := decRun(t, `
function tag(v: string): (ctx: FieldDecorator) => void {
  return (ctx: FieldDecorator): void => { ctx.metadata.set(Tag, v); console.log("tag", v, ctx.name) }
}
@log("c")
record P(@f("1") @tag("one") x: number, y: string, @tag("three") @f("3") z: boolean) {
  show(): string { return this.y }
}
const md = metadataOf(P)
console.log(md.member("x").get(Tag), md.member("y").get(Tag), md.member("z").get(Tag))
console.log(md.memberNames(Tag, false))
const r = new P(1, "a", true)
const q = r.copy(2)
console.log(r.equals(new P(1, "a", true)), q.x, q.y, q.z, r.equals(q), r.toString())
`)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"tag one x",
		"field 1 x false",
		"field 3 z false",
		"tag three z",
		"class c P class false",
		"one null three",
		"[ 'x', 'z' ]",
		"true 2 a true false P { x: 1, y: 'a', z: true }",
	}, "\n") + "\n"
	if out != want {
		t.Errorf("record decorators:\n got %q\nwant %q", out, want)
	}
}

func TestClassMetadataFieldsListsPublicFieldsInheritedFirst(t *testing.T) {
	out, err := decRun(t, `
import { FieldInfo } from "tsv:decorators"
function peek(ctx: FieldDecorator): void {
  const names: string[] = []
  for (const x of metadataOf(ctx.class).fields()) { names.push(x.name) }
  console.log("at decoration", ctx.name, names.join(","))
}
class Base { readonly id: number = 0; private secret: string = "s"; static n: number = 1 }
class Sub extends Base {
  @peek a: string = ""
  tags: string[] = []
  next: Sub | null = null
  b?: number
}
record R(x: number, @peek y: string[]) {}
function show(fs: FieldInfo[]): void {
  console.log(fs.map((f: FieldInfo): string => f.name + (f.isReadonly ? "!" : "") + ":" + f.type.toString()).join(" "))
}
show(metadataOf(Sub).fields())
show(metadataOf(Base).fields())
show(metadataOf(R).fields())
`)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"at decoration a id,a,tags,next,b",
		"at decoration y x,y",
		"id!:number a:string tags:Array<string> next:Sub | null b:number | null",
		"id!:number",
		"x!:number y!:Array<string>",
	}, "\n") + "\n"
	if out != want {
		t.Errorf("fields:\n got %q\nwant %q", out, want)
	}
}

// typeRefOf<T>() lets a decorator factory compare T with the field's type and
// throw while the class is declared.
func TestTypeRefOfCompareAndThrowAtDeclaration(t *testing.T) {
	const src = `import { typeRefOf, metadataOf, FieldDecorator } from "tsv:decorators"
function Transform<T>(f: (v: T) => T): (ctx: FieldDecorator) => void {
  return (ctx: FieldDecorator): void => {
    const want = typeRefOf<T>()
    for (const fi of metadataOf(ctx.class).fields()) {
      if (fi.name === ctx.name && !fi.type.equals(want)) {
        throw new Error("@Transform on " + ctx.class.name + "." + ctx.name + ": field is " + fi.type.toString() + ", expects " + want.toString())
      }
    }
  }
}
function trim(s: string): string { return s }
record Ok(@Transform<string>(trim) nome: string)
console.log("declared")
record Bad(@Transform<string>(trim) idade: number)
console.log("unreachable")
`
	out, err := runHost(t, src, &vm.Host{})
	if err == nil || !strings.Contains(err.Error(), "@Transform on Bad.idade: field is number, expects string") {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(out, "unreachable") {
		t.Errorf("ran past the bad declaration: %q", out)
	}
}

package vm_test

import (
	"testing"
	"time"
)

func TestSpreadKinds(t *testing.T) {
	expect(t, `
const xs = [1, 2, 3]
const ys = [...xs, 4]
ys[0] = 9
console.log(xs.join(","), ys.join(","))
const mixed: (number | string)[] = [...xs, "x", ...xs]
console.log(mixed.join(","))
console.log([..."aé😀"].length)
const set = new Set<string>(["a", "b", "a"])
console.log([...set].join(","))
const m = new Map<string, number>()
m.set("k", 1)
const es = [...m]
console.log(es[0][0], es[0][1])
function* g(): IterableIterator<number> { yield 1; yield 2 }
console.log([0, ...g(), 3].join(","))
const t: [number, string] = [1, "a"]
console.log([...t].length)
const e: number[] = []
console.log([...e, ...e].length, [...[...[1]], ...[3]].join(","))
const nested = [[1], ...[[2, 3], e]]
console.log(nested.length)
const ro: readonly number[] = [5, 6]
console.log([...ro].join(","))
`, "1,2,3 9,2,3,4\n1,2,3,x,1,2,3\n3\na,b\nk 1\n0,1,2,3\n2\n0 1,3\n3\n5,6\n")
}

func TestSpreadGenericAndCompact(t *testing.T) {
	expect(t, `
function cp<T>(l: T[]): T[] { return [...l] }
function cat<T>(a: T[], b: T[]): T[] { return [...a, ...b] }
console.log(cp([1, 2]).join(","), cp(["a"]).join(","), cat(["a"], ["b"]).join(","))
const nums = [1, 2, 3]
const mix: (number | string | null)[] = [...nums, "s", null, ...nums]
console.log(mix.join(","), mix.length)
let big = [...nums, 4.5]
big.push(7)
console.log(big.join(","))
`, "1,2 a a,b\n1,2,3,s,,1,2,3 8\n1,2,3,4.5,7\n")
}

func TestSpreadEvaluationOrder(t *testing.T) {
	expect(t, `
function* g(tag: string): IterableIterator<number> { console.log("iter", tag); yield 1; console.log("done", tag) }
function v(tag: string, n: number): number { console.log("el", tag); return n }
const r = [v("a", 1), ...g("x"), v("b", 2), ...g("y"), v("c", 3)]
console.log(r.join(","))
`, "el a\niter x\ndone x\nel b\niter y\ndone y\nel c\n1,1,2,1,3\n")
}

func TestSpreadLargeIsLinear(t *testing.T) {
	start := time.Now()
	expect(t, `
const a: number[] = []
for (let i = 0; i < 1000000; i++) { a.push(i) }
const b = [...a, ...a]
console.log(b.length, b[1999999])
`, "2000000 999999\n")
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("spread of 2e6 elements took %v", d)
	}
}

func TestSpreadInsideExpressions(t *testing.T) {
	expect(t, `
function side(tag: string, n: number): number { console.log("s", tag); return n }
function* g(tag: string): IterableIterator<number> { console.log("g", tag); yield 1; yield 2 }
function show(a: number, b: number[], c: number): string { return String(a) + ":" + b.join(",") + ":" + String(c) }
class Box { constructor(public a: number, public b: number[]) {} }
function viaGeneric<T>(x: T, it: Iterable<T>): T[] { return [x, ...it, x] }

console.log(show(side("a", 1), [...new Set<number>([5, 5, 6])], side("z", 9)))
console.log(side("l", 1) + [side("m", 2), ...g("b")].length)
console.log([[side("n", 1)], [...g("c")], [...new Set<number>([7])]].length)
console.log(`+"`t${side(\"t\", 1)}-${[...g(\"d\")].length}-${[...new Map<string, number>([[\"k\", 1]])].length}`"+`)
const bx = new Box(side("b1", 3), [...new Set<number>([4])])
console.log(bx.a, bx.b.join(","))
console.log(viaGeneric(0, new Set<number>([1])).join(","), viaGeneric("a", new Set<string>(["b"])).join(","))
console.log(1, [...g("e")], [...new Map<string, number>([["k", 1]])].length)
console.log(true ? [...g("f")].length : 0)
`, "s a\ns z\n1:5,6:9\n"+
		"s l\ns m\ng b\n4\n"+
		"s n\ng c\n3\n"+
		"s t\ng d\nt1-2-1\n"+
		"s b1\n3 4\n"+
		"0,1,0 a,b,a\n"+
		"g e\n1 [ 1, 2 ] 1\n"+
		"g f\n2\n")
}

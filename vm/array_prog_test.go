package vm_test

import "testing"

// TestNumberArrayReferenceProgram pins the output a number[] program had
// before arrays went compact: NaN, -0, sort, JSON and emptying to zero.
func TestNumberArrayReferenceProgram(t *testing.T) {
	expect(t, `const a: number[] = [1, 2, NaN]
console.log(a.includes(NaN), a.includes(2), a.indexOf(NaN), a.indexOf(2), a.join("-"), a[2])
console.log(JSON.stringify(a), a)
const p = JSON.parse<number[]>("[1,2,3]")
console.log(p.length, p.pop(), p.slice(0).concat([3]).slice(1), a.push(4))
const z: number[] = [-0]
const e = z.pop()
console.log(JSON.stringify(z), z.length === 0, e, z.pop(), z.length)
const s: number[] = [3, 1, 2]
console.log(s.slice(0).sort(), [1, 2, 3].reverse(), s.lastIndexOf(1) + 1, [1, 2].reverse(), [0, 0].fill(7))
z.push(1)
console.log(z)
`, "true true -1 1 1-2-NaN NaN\n[1,2,null] [ 1, 2, NaN ]\n3 3 [ 2, 3 ] 4\n[] true -0 null 0\n[ 1, 2, 3 ] [ 3, 2, 1 ] 2 [ 2, 1 ] [ 7, 7 ]\n[ 1 ]\n")
}

func TestJSONParseNumberArrayRuns(t *testing.T) {
	expect(t, `const p = JSON.parse<number[]>("[1,2]")
console.log(p.includes(2), JSON.stringify(p))
`, "true [1,2]\n")
}

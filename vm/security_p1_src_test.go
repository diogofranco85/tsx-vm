package vm_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

func runLimited(t *testing.T, src string, limit int) (string, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "t.tsv")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := compiler.BuildFile(file)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var out, errOut strings.Builder
	err = vm.RunWith(p, &out, &errOut, vm.Options{Clock: vm.NewVirtualClock(), Host: &vm.Host{}, MemoryLimit: limit})
	return out.String(), err
}

// Finding 5: `7n ** 4000000000n` ran Exp for minutes, ignoring --max-memory
// and any interrupt.
func TestP1BigintPowFailsFast(t *testing.T) {
	start := time.Now()
	for _, limit := range []int{10_000_000, 0} {
		_, err := runLimited(t, `const x: bigint = 7n ** 4000000000n;
console.log("done");`, limit)
		if err == nil || !strings.Contains(err.Error(), "RangeError") && !strings.Contains(err.Error(), "BigInt size") && !strings.Contains(err.Error(), "memory") {
			t.Fatalf("limit %d: got %v", limit, err)
		}
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestP1BigintPowBelowTheCapStillWorks(t *testing.T) {
	out, err := runLimited(t, `console.log(String(2n ** 100n), String((0n - 3n) ** 5n), String(0n ** 0n), String(1n ** 1000000000n), String(10n ** 30n * 10n ** 30n));`, 0)
	if err != nil || out != "1267650600228229401496703205376 -243 1 1 1000000000000000000000000000000000000000000000000000000000000\n" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestP1BigintMulHonoursTheMemoryLimit(t *testing.T) {
	_, err := runLimited(t, `let x: bigint = 2n ** 1000000n;
for (let i = 0; i < 10; i++) { x = x * x; }
console.log("done");`, 5_000_000)
	if err == nil {
		t.Fatal("the product ignored the limit")
	}
}

// Finding 6: deep nesting made JSON.stringify quadratic and, past a few
// million levels, overflowed the host stack.
func TestP1StringifyDeepNestingIsRejected(t *testing.T) {
	start := time.Now()
	_, err := runLimited(t, `class N { c: N | null = null; }
const root: N = new N();
let x: N = root;
for (let i = 0; i < 100000; i++) {
  const n: N = new N();
  x.c = n;
  x = n;
}
const s: string = JSON.stringify(root);
console.log(s.length);`, 0)
	if err == nil || !strings.Contains(err.Error(), "maximum nesting depth exceeded") {
		t.Fatalf("got %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestP1StringifyWideAndNestedStillWorks(t *testing.T) {
	out, err := runLimited(t, `interface Node { next: Node | null }
let n: Node | null = null
for (let i = 0; i < 5000; i++) { n = { next: n } }
console.log(JSON.stringify(n).length)
const a: number[][] = []
for (let i = 0; i < 3; i++) { a.push([i, i + 1]) }
console.log(JSON.stringify(a), JSON.stringify({ x: [{ y: "q" }], z: "s" }, null, 2))`, 0)
	if err != nil || !strings.HasPrefix(out, "45004\n[[0,1],[1,2],[2,3]] {\n  \"x\": [\n    {\n      \"y\": \"q\"\n    }\n  ],\n  \"z\": \"s\"\n}") {
		t.Fatalf("%q %v", out, err)
	}
}

func TestP1StringifyCycleIsStillDetected(t *testing.T) {
	_, err := runLimited(t, `class N { c: N | null = null; }
const a = new N(); const b = new N(); a.c = b; b.c = a;
console.log(JSON.stringify(a));`, 0)
	if err == nil || !strings.Contains(err.Error(), "circular") {
		t.Fatalf("got %v", err)
	}
}

// Finding 6: console.log on a deep structure is bounded like Node's depth 2.
func TestP1InspectPrintsNodeDepth(t *testing.T) {
	out, err := runLimited(t, `class N { c: N | null = null; v: number = 1; }
let root = new N();
for (let i = 0; i < 100000; i++) { const n = new N(); n.c = root; root = n; }
console.log(root);
interface L { next: L | null }
let l: L | null = null
for (let i = 0; i < 50000; i++) { l = { next: l } }
console.log(l)
console.log({ a: { b: { c: { d: 1 } } } }, [[[[1]]]], { a: { b: { c: {} } } })`, 0)
	want := "N { c: N { c: N { c: [N], v: 1 }, v: 1 }, v: 1 }\n{ next: { next: { next: [Object] } } }\n{ a: { b: { c: [Object] } } } [ [ [ [Array] ] ] ] { a: { b: { c: {} } } }\n"
	if err != nil || out != want {
		t.Fatalf("%q %v", out, err)
	}
}

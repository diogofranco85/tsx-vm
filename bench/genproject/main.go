// Command genproject writes a synthetic TSX-VM project for build benchmarks
// (stage 54): many modules in several directories, inheritance, interfaces,
// generics, records, async functions and stdlib imports across modules.
//
//	go run ./bench/genproject -lines 100000 -out /tmp/proj
//	./bin/tsv build --timings /tmp/proj/main.tsv
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const dirs = 8

func rel(from, to int) string {
	if from%dirs == to%dirs {
		return fmt.Sprintf("./m%d.tsv", to)
	}
	return fmt.Sprintf("../pkg%d/m%d.tsv", to%dirs, to)
}

// module returns the source of module k; reps scales its size (about 20 lines each).
func module(k, reps int) string {
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	if k > 0 {
		w(`import { Base%d, Box%d, Rec%d } from "%s"`, k-1, k-1, k-1, rel(k, k-1))
	}
	if k > 1 {
		w(`import { helper%d_0 } from "%s"`, k-2, rel(k, k-2))
	}
	if k%10 == 0 {
		w(`import { readFileSync } from "tsv:fs"`)
		w(`import { TDBC } from "tsv:tdbc"`)
		w(`import { http } from "tsv:http"`)
	}
	w(`export interface Shape%d { area(): number; label(): string }`, k)
	w(`export class Base%d implements Shape%d {`, k, k)
	w(`  constructor(public n: number) {}`)
	w(`  area(): number { return this.n * %d }`, k+1)
	w("  label(): string { return \x60base%d:${this.n}\x60 }", k)
	w(`}`)
	if k > 0 {
		w(`export class Sub%d extends Base%d {`, k, k-1)
		w(`  override area(): number { return super.area() + %d }`, k)
		w(`}`)
		w(`export class Box%d<T> { constructor(public v: T, public prev: Box%d<number> | null = null) {}  get(): T { return this.v } }`, k, k-1)
	} else {
		w(`export class Box%d<T> { constructor(public v: T) {}  get(): T { return this.v } }`, k)
	}
	w("export record Rec%d(id: number, name: string) { tag(): string { return \x60${this.name}#${this.id}\x60 } }", k)
	for r := 0; r < reps; r++ {
		w(`export function helper%d_%d(xs: number[]): number {`, k, r)
		w(`  const m = new Map<string, number>()`)
		w("  for (let i = 0; i < xs.length; i++) { m.set(\x60k${i}\x60, xs[i] * %d) }", r+1)
		w(`  let s = 0`)
		w(`  for (const [key, v] of m) { if (key.length > 1) { s += v } else { s -= v } }`)
		w(`  const ys = xs.map((x) => x + %d).filter((x) => x %% 2 === 0)`, k)
		w(`  return s + ys.length`)
		w(`}`)
		w(`export async function load%d_%d(n: number): Promise<string> {`, k, r)
		w(`  const r = new Rec%d(n, "r%d")`, k, r)
		w(`  const b = new Box%d<string>(r.tag())`, k)
		w("  return b.get() + \x60/${await Promise.resolve(n)}\x60")
		w(`}`)
		w(`export function shape%d_%d(n: number): Shape%d {`, k, r, k)
		if k > 0 {
			w(`  return n %% 2 === 0 ? new Base%d(n) : new Sub%d(n)`, k, k)
		} else {
			w(`  return new Base%d(n)`, k)
		}
		w(`}`)
	}
	w(`export function run%d(): number {`, k)
	w(`  const s = shape%d_0(%d)`, k, k)
	w(`  console.log(s.label())`)
	w(`  return s.area() + helper%d_0([1, 2, 3, 4])`, k)
	w(`}`)
	return b.String()
}

func main() {
	lines := flag.Int("lines", 50000, "approximate total lines")
	out := flag.String("out", "", "output directory (required)")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "usage: genproject -lines N -out dir")
		os.Exit(2)
	}
	const reps = 6 // functions per module: about 90 lines
	per := strings.Count(module(1, reps), "\n")
	n := *lines / per
	if n < 2 {
		n = 2
	}
	for d := 0; d < dirs; d++ {
		if err := os.MkdirAll(filepath.Join(*out, fmt.Sprintf("pkg%d", d)), 0o755); err != nil {
			panic(err)
		}
	}
	var main strings.Builder
	for k := 0; k < n; k++ {
		p := filepath.Join(*out, fmt.Sprintf("pkg%d", k%dirs), fmt.Sprintf("m%d.tsv", k))
		if err := os.WriteFile(p, []byte(module(k, reps)), 0o644); err != nil {
			panic(err)
		}
		fmt.Fprintf(&main, "import { run%d } from \"./pkg%d/m%d.tsv\"\n", k, k%dirs, k)
	}
	main.WriteString("let total = 0\n")
	for k := 0; k < n; k++ {
		fmt.Fprintf(&main, "total += run%d()\n", k)
	}
	main.WriteString("console.log(total)\n")
	if err := os.WriteFile(filepath.Join(*out, "main.tsv"), []byte(main.String()), 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("%d modules, ~%d lines each\n", n, per)
}

package vm_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
	"github.com/diogofranco85/tsx-vm/vm/sqlite"
)

// Security P3 (integers and resource limits): source-level regression tests.

// runP3 runs src with every permission, a virtual clock and a time cap, and
// fails the test when the run hangs.
func runP3(t *testing.T, src string, limit int) (string, error) {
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
	done := make(chan error, 1)
	go func() {
		done <- vm.RunWith(p, &out, &errOut, vm.Options{Clock: vm.NewVirtualClock(), Host: &vm.Host{Perms: vm.AllowAll()}, MemoryLimit: limit})
	}()
	select {
	case err = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the program hung")
	}
	return out.String(), err
}

func p3Out(t *testing.T, src, want string) {
	t.Helper()
	out, err := runP3(t, src, 0)
	if err != nil || out != want {
		t.Fatalf("got %q, %v; want %q", out, err, want)
	}
}

func TestP3RepeatBadCounts(t *testing.T) {
	p3Out(t, `
for (const n of [1e308, NaN, -1, Infinity, 1e20]) {
  try { "".repeat(n); console.log("ok"); } catch (e) { console.log(e instanceof RangeError); }
}
console.log("ab".repeat(2) + "|" + String("".repeat(0).length));`, "ok\nok\ntrue\ntrue\nok\nabab|0\n")
}

func TestP3MaxBufferValidation(t *testing.T) {
	p3Out(t, `
import { execFileSync } from "tsv:child_process";
for (const n of [-1, NaN]) {
  try { execFileSync("echo", ["hi"], { maxBuffer: n }); console.log("no"); } catch (e) { console.log(e instanceof RangeError); }
}
console.log(execFileSync("echo", ["hi"], { maxBuffer: Infinity }).toString().trim());
console.log(execFileSync("echo", ["hi"], { maxBuffer: 1e300, timeout: 1e300 }).toString().trim());`, "true\ntrue\nhi\nhi\n")
}

func TestP3HugeTimeoutDoesNotSpin(t *testing.T) {
	p3Out(t, `setTimeout(() => console.log("fired"), 1e300);`, "fired\n")
}

// Item 11: natives that build a result from a big input check --max-memory
// before building it.
func TestP3NativesHonourMaxMemory(t *testing.T) {
	for name, src := range map[string]string{
		"json":       `const s = "[" + "[],".repeat(2000000) + "[]]"; try { JSON.parse(s); console.log("built"); } catch (e) { console.log("RangeError"); }`,
		"split":      `const s = "a".repeat(8000000); try { console.log(s.split("").length); } catch (e) { console.log("RangeError"); }`,
		"codepoints": `const s = "a".repeat(8000000); let n = 0; try { for (const c of s) { n++; } console.log("built"); } catch (e) { console.log("RangeError"); }`,
		"toarray":    `import { Buffer } from "tsv:buffer"; try { console.log(Buffer.alloc(20000000).values().length); } catch (e) { console.log("RangeError"); }`,
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		out, err := runP3(t, src, 20_000_000)
		runtime.ReadMemStats(&after)
		if err != nil || out != "RangeError\n" {
			t.Errorf("%s: got %q, %v", name, out, err)
		}
		t.Logf("%s allocated %d MB", name, (after.TotalAlloc-before.TotalAlloc)>>20)
		if after.TotalAlloc-before.TotalAlloc > 150<<20 {
			t.Errorf("%s: allocated %d MB before refusing", name, (after.TotalAlloc-before.TotalAlloc)>>20)
		}
	}
}

// Item 12: bigint parsing is capped and parseInt does not build a bigint.
func TestP3BigintParseCaps(t *testing.T) {
	start := time.Now()
	p3Out(t, `
try { BigInt("9".repeat(1000000)); console.log("no"); } catch (e) { console.log(e instanceof RangeError); }
try { BigInt("0x" + "f".repeat(10000000)); console.log("no"); } catch (e) { console.log(e instanceof RangeError); }
console.log(String(BigInt("0".repeat(1000000) + "12")));
console.log(parseInt("9".repeat(1000000)), parseInt("0x" + "f".repeat(100000)), parseInt("12abc"), Number("0x" + "1".repeat(300)));`, "true\ntrue\n12\nInfinity Infinity 12 Infinity\n")
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

// P2: Date components far out of range give NaN (they wrapped or saturated).
func TestP3DateMakeOutOfRange(t *testing.T) {
	p3Out(t, `
const bad = (y: number, mo: number, d: number, h: number, mi: number, s: number, ms: number): boolean => Number.isNaN(new Date(y, mo, d, h, mi, s, ms).getTime());
console.log(bad(1e18, 0, 1, 0, 0, 0, 0), bad(2020, 1e18, 1, 0, 0, 0, 0), bad(2020, 0, 1e18, 0, 0, 0, 0), bad(2020, 0, 1, 1e18, 0, 0, 0), bad(2020, 0, 1, 0, 0, 0, 1e18));
console.log(new Date(2020, 12, 1).getFullYear(), new Date(2020, 0, 0).getMonth(), new Date(2020, 0, 1, 0, 0, 0, 1000).getSeconds());`, "true true true true true\n2021 11 1\n")
}

// P2: the string concat opcode and template literals refuse a string past the cap.
func TestP3ConcatStringLength(t *testing.T) {
	p3Out(t, `
let s = "x".repeat(400000000);
try { const t = s + s; console.log(t.length); } catch (e) { console.log(e instanceof RangeError); }
try { const t = `+"`${s}${s}`"+`; console.log(t.length); } catch (e) { console.log(e instanceof RangeError); }`, "true\ntrue\n")
}

// Items 9 and 10: maxResultSize NaN no longer lifts the budget, and
// statementTimeout interrupts a runaway query.
func TestP3TdbcLimits(t *testing.T) {
	if !sqlite.Available() {
		t.Skip("built without the sqlite driver")
	}
	p3Out(t, `
import { TDBC } from "tsv:tdbc";
async function main(): Promise<void> {
  try { await TDBC.connect("sqlite::memory:", { maxResultSize: NaN }); console.log("no"); } catch (e) { console.log("rejected"); }
  const small = await TDBC.connect("sqlite::memory:", { maxResultSize: 0.5 });
  try { await small.rows("select zeroblob(300000000)"); console.log("no"); } catch (e) { console.log("too large"); }
  await small.close();
  const db = await TDBC.connect("sqlite::memory:", { statementTimeout: 100 });
  try {
    await db.rows("with recursive c(x) as (select 1 union all select x+1 from c) select count(*) from c");
    console.log("no");
  } catch (e) { console.log(e instanceof Error ? e.message.includes("statementTimeout") : false); }
  console.log((await db.rows("select 7 as n"))[0].num("n"));
  await db.close();
}
main();`, "rejected\ntoo large\ntrue\n7\n")
}

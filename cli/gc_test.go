package main_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// runSrc writes src to a temp file and runs it with extra flags.
func runSrc(t *testing.T, src string, flags ...string) (stdout, stderr string, code int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "p.tsv")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return tsv(t, append(append([]string{"run"}, flags...), path)...)
}

func stat(t *testing.T, stderr, name string) int {
	t.Helper()
	m := regexp.MustCompile(name + `=(\d+)`).FindStringSubmatch(stderr)
	if m == nil {
		t.Fatalf("no %s in %q", name, stderr)
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

const cycles = `class Node { next: Node | null = null; pad: number[] = [1, 2, 3]; }
let n = 0;
for (let i = 0; i < 100000; i++) {
    const a = new Node();
    const b = new Node();
    a.next = b;
    b.next = a;
    n += a.pad.length;
}
console.log(n);
`

func TestGCCollectsCyclesAndStaysBounded(t *testing.T) {
	out, errOut, code := runSrc(t, cycles, "--gc-stats")
	if code != 0 || out != "300000\n" {
		t.Fatalf("exit %d, out %q, err %q", code, out, errOut)
	}
	if stat(t, errOut, "collections") == 0 || stat(t, errOut, "freed") < 100000 {
		t.Errorf("cycles were not collected: %s", errOut)
	}
	if peak := stat(t, errOut, "peak"); peak > 4<<20 {
		t.Errorf("peak %d bytes: live heap is not bounded", peak)
	}
}

func TestGCClosureKeepsItsCapturesAlive(t *testing.T) {
	src := `function make(): () => number {
    const keep: number[] = [10, 20, 30];
    let n = 0;
    return () => { n++; return keep[2] + n; };
}
const f = make();
let junk = 0;
for (let i = 0; i < 50000; i++) { junk += [i, i].length; }
console.log(f(), f(), junk);
`
	out, errOut, code := runSrc(t, src, "--gc-stats", "--max-memory", "20000")
	if code != 0 || out != "31 32 100000\n" {
		t.Fatalf("exit %d, out %q, err %q", code, out, errOut)
	}
	if stat(t, errOut, "collections") == 0 {
		t.Error("expected collections under a small limit")
	}
}

func TestGCSafeAcrossCallbacksAndExceptions(t *testing.T) {
	src := `const kept: string[][] = [];
for (let i = 0; i < 3000; i++) {
    try {
        const parts = "a,b,c".split(",");
        const mapped = parts.map((s) => [s, s]);
        if (i % 2 === 0) { throw new Error("e" + i.toString()); }
        kept.push(parts);
        console.log(mapped.length === 3 ? "" : "bad");
    } catch (e) {
        if (!(e instanceof Error)) { console.log("bad"); }
    }
}
const big = 2n ** 200n;
console.log(kept.length, kept[0].join("-"), big > 0n);
`
	out, errOut, code := runSrc(t, src, "--gc-stats", "--max-memory", "200000")
	if code != 0 || out != strings.Repeat("\n", 1500)+"1500 a-b-c true\n" {
		t.Fatalf("exit %d, out %q, err %q", code, out[max(0, len(out)-60):], errOut)
	}
	if stat(t, errOut, "collections") == 0 {
		t.Error("expected collections")
	}
}

func TestMemoryLimitThrowsCatchableRangeError(t *testing.T) {
	src := `const hold: number[][] = [];
try {
    while (true) { hold.push([1, 2, 3, 4, 5, 6, 7, 8, 9, 10]); }
} catch (e) {
    console.log(e instanceof RangeError, (e as Error).message);
}
console.log(hold.length > 0);
`
	out, errOut, code := runSrc(t, src, "--max-memory", "1000000")
	if code != 0 || out != "true out of memory\ntrue\n" {
		t.Fatalf("exit %d, out %q, err %q", code, out, errOut)
	}
}

func TestMemoryLimitUncaught(t *testing.T) {
	_, errOut, code := runSrc(t, "const a: number[] = [];\nfor (let i = 0; i < 1000; i++) { a.push(i); }\nconsole.log(a.length);\n", "--max-memory", "1000")
	if code == 0 || !strings.Contains(errOut, "out of memory") {
		t.Errorf("exit %d, err %q", code, errOut)
	}
}

func TestMaxMemoryFlagIsValidated(t *testing.T) {
	_, errOut, code := tsv(t, "run", "--max-memory", "x", "examples/fib.tsv")
	if code == 0 || !strings.Contains(errOut, "--max-memory needs a positive number") {
		t.Errorf("exit %d, err %q", code, errOut)
	}
}

func TestMemoryLimitCountsNativeArrayGrowth(t *testing.T) {
	_, errOut, code := runSrc(t, "const a: number[] = [];\nfor (let i = 0; i < 20000; i++) { a.unshift(i); }\nconsole.log(a.length);\n", "--max-memory", "100000")
	if code == 0 || !strings.Contains(errOut, "out of memory") {
		t.Errorf("exit %d, err %q", code, errOut)
	}
}

func TestMemoryLimitCountsStrings(t *testing.T) {
	for name, src := range map[string]string{
		"concat": "let s = \"ab\";\nfor (let i = 0; i < 24; i++) { s = s + s; }\nconsole.log(s.length);\n",
		"repeat": "console.log(\"ab\".repeat(20000000).length);\n",
		"pad":    "console.log(\"ab\".padStart(20000000, \"xy\").length);\n",
	} {
		_, errOut, code := runSrc(t, src, "--max-memory", "100000")
		if code == 0 || !strings.Contains(errOut, "out of memory") {
			t.Errorf("%s: exit %d, err %q", name, code, errOut)
		}
	}
}

func TestGCStatsAreConsistent(t *testing.T) {
	_, errOut, _ := runSrc(t, "const a: number[] = [];\nfor (let i = 0; i < 5000; i++) { a.push(i); }\n", "--gc-stats")
	if stat(t, errOut, "allocated") < stat(t, errOut, "live") {
		t.Errorf("allocated below live: %q", errOut)
	}
}

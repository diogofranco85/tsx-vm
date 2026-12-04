package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const evHead = `import { EventEmitter, once } from "tsv:events"
interface Ev { add: (a: number, b: number) => void; tick: () => void }
const e = new EventEmitter<Ev>()
`

// buildEvents builds a program and returns its error text ("" for none), with
// the temp directory removed from file names.
func buildEvents(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "a.tsv")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := BuildFile(file)
	if err == nil {
		return ""
	}
	return strings.ReplaceAll(err.Error(), dir+string(filepath.Separator), "")
}

func TestEventEmitterAccepts(t *testing.T) {
	for _, body := range []string{
		`e.on("add", (a, b) => { const n: number = a + b }).on("tick", () => { })`,
		`e.emit("add", 1, 2); e.emit("tick")`,
		`const p = once(e, "add"); const q: Promise<[number, number]> = p`,
		`const x: boolean = e.emit("tick"); const n: number = e.listenerCount("tick")`,
	} {
		if got := buildEvents(t, evHead+body); got != "" {
			t.Errorf("%s\n  %s", body, got)
		}
	}
}

func TestEventEmitterRejects(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`e.on("nope", () => { })`, `a.tsv:4:5: type "nope" does not satisfy the constraint "add" | "tick" of type parameter "K" in method "on"`},
		{`e.emit("nope")`, `a.tsv:4:7: type "nope" does not satisfy the constraint "add" | "tick" of type parameter "K" in method "emit"`},
		{`e.on("add", (a: string, b: number) => { })`, `a.tsv:4:13: argument 2 of "on" expects (number, number) => void, found (string, number) => void`},
		{`e.on("tick", (x: number) => { })`, `a.tsv:4:14: argument 2 of "on" expects () => void, found (number) => void`},
		{`e.emit("add", 1, "b")`, `a.tsv:4:18: argument 3 of "emit" expects number, found string`},
		{`e.emit("add", 1)`, `a.tsv:4:7: "emit" expects 3 argument(s), found 2`},
		{`e.emit("tick", 1)`, `a.tsv:4:7: "emit" expects 1 argument(s), found 2`},
		{`const s: string = "tick"; e.on(s, () => { })`, `a.tsv:4:31: type parameter "K" of method "on" must be a string literal that is a key of Events ("add" | "tick"); a value of type string cannot be proved to be one`},
		{`const p: Promise<[string]> = once(e, "add")`, `a.tsv:4:34: cannot assign a value of type Promise<[number, number]> to "p" of type Promise<[string]>`},
	} {
		got := buildEvents(t, evHead+c.body)
		if got != c.want {
			t.Errorf("%s\n  got  %q\n  want %q", c.body, got, c.want)
		}
	}
}

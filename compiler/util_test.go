package compiler

import "testing"

const utilHead = `import { promisify } from "tsv:util"; function read(p: string, cb: (err: Error | null, d: string) => void): void {} function nap(cb: (err: Error | null) => void): void {} `

func TestPromisifyTypes(t *testing.T) {
	for _, src := range []string{
		`const f: (p: string) => Promise<string> = promisify(read);`,
		`const f: () => Promise<void> = promisify(nap);`,
		`const f = promisify((a: number, b: string, cb: (e: RangeError | null, v: number, w: string) => void): void => {}); const p: Promise<number> = f(1, "a");`,
	} {
		if got := checkSrc(t, utilHead+src); got != "" {
			t.Errorf("%s\n  %s", src, got)
		}
	}
}

func TestPromisifyCustomExec(t *testing.T) {
	src := `import { promisify } from "tsv:util"; import { exec } from "tsv:child_process"; const f = promisify(exec); const p: Promise<{ stdout: string; stderr: string }> = f("ls"); const q = f("ls", { cwd: "/" });`
	if got := checkSrc(t, src); got != "" {
		t.Errorf("%s", got)
	}
}

func TestPromisifyRejects(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`promisify((a: number): number => a);`, `a.tsv:1:181: type (number) => number does not satisfy the constraint a function whose last parameter is a callback (err: Error | null, value) => void of type parameter "F" in function "promisify"`},
		{`promisify((cb: (e: string | null) => void): void => {});`, `a.tsv:1:181: type ((string | null) => void) => void does not satisfy the constraint a function whose last parameter is a callback (err: Error | null, value) => void of type parameter "F" in function "promisify"`},
		{`promisify((cb: (e: Error | null) => number): void => {});`, `a.tsv:1:181: type ((Error | null) => number) => void does not satisfy the constraint a function whose last parameter is a callback (err: Error | null, value) => void of type parameter "F" in function "promisify"`},
		{`function id<T>(x: T, cb: (e: Error | null, v: T) => void): void {} promisify(id);`, `a.tsv:1:249: generic function "id" cannot be used as a value; call it, e.g. 'id<number>(...)'`},
		{`const s: string = promisify(read)("a");`, `a.tsv:1:205: cannot assign a value of type Promise<string> to "s" of type string`},
		{`promisify(read)(1);`, `a.tsv:1:188: argument 1 of "the function" expects string, found number`},
	} {
		if got := checkSrc(t, utilHead+c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}

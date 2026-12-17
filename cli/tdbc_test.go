package main_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/vm/sqlite"
)

// needSqlite skips a test of a build without the driver.
func needSqlite(t *testing.T) {
	t.Helper()
	if !sqlite.Available() {
		t.Skip("built without the sqlite driver")
	}
}

func TestTdbcExample(t *testing.T) {
	needSqlite(t)
	want := `snowflake <id>
date <now>
driver: sqlite
inserted 1
inserted 2
1 ana 30 true 2026-12-03T14:00:00.000Z
2 bob null true 2026-12-04T09:30:00.000Z
transaction: rolled back on purpose
users: 2
SQLITE_CONSTRAINT - UNIQUE constraint failed: users.name
TDBC_TYPE - row 0: missing column "id"
`
	got := runOK(t, "run", "examples/tdbc/main.tsv")
	got = regexp.MustCompile(`(?m)^snowflake \d+$`).ReplaceAllString(got, "snowflake <id>") // time-based
	got = regexp.MustCompile(`(?m)^date \d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`).ReplaceAllString(got, "date <now>")
	if got != want {
		t.Errorf("output:\n got %q\nwant %q", got, want)
	}
}

// fileProgram opens a database file, writes a row and reads it back.
const fileProgram = `import { TDBC } from "tsv:tdbc"
async function main(): Promise<void> {
  const mode = process.argv[1]
  const db = await TDBC.connect("sqlite:" + process.argv[2] + (mode === "ro" ? "?mode=ro" : ""))
  if (mode !== "ro") {
    await db.execScript("create table if not exists t (a integer); insert into t values (1)")
  }
  console.log((await db.rows("select count(*) as n from t"))[0].num("n"))
  await db.close()
}
main()
`

func TestTdbcFilePermissions(t *testing.T) {
	needSqlite(t)
	dir := t.TempDir()
	prog := filepath.Join(dir, "main.tsv")
	if err := os.WriteFile(prog, []byte(fileProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "app.db")

	// Nothing granted: the one gate refuses the file before sqlite sees it.
	_, stderr, code := tsv(t, "run", prog, "rw", db)
	if code == 0 || !strings.Contains(stderr, "denied") {
		t.Fatalf("an ungranted open must be denied, got code %d: %s", code, stderr)
	}
	// Read alone does not let it write.
	_, stderr, code = tsv(t, "run", "--allow-read="+dir, prog, "rw", db)
	if code == 0 || !strings.Contains(stderr, "write access") {
		t.Fatalf("a write open needs --allow-write, got code %d: %s", code, stderr)
	}
	if _, err := os.Stat(db); err == nil {
		t.Fatal("a denied open created the file")
	}
	// Both granted: works, and the data persists across runs.
	out := runOK(t, "run", "--allow-read="+dir, "--allow-write="+dir, prog, "rw", db)
	if strings.TrimSpace(out) != "1" {
		t.Fatalf("first run printed %q", out)
	}
	out = runOK(t, "run", "--allow-read="+dir, "--allow-write="+dir, prog, "rw", db)
	if strings.TrimSpace(out) != "2" {
		t.Fatalf("second run printed %q", out)
	}
	// mode=ro needs only read.
	out = runOK(t, "run", "--allow-read="+dir, prog, "ro", db)
	if strings.TrimSpace(out) != "2" {
		t.Fatalf("read-only run printed %q", out)
	}
	// A grant for another directory does not cover it.
	_, stderr, code = tsv(t, "run", "--allow-read="+t.TempDir(), prog, "ro", db)
	if code == 0 || !strings.Contains(stderr, "denied") {
		t.Fatalf("a grant for another directory must not cover the file, got %d: %s", code, stderr)
	}
}

// A program that ends with a connection open still exits: the VM closes it.
func TestTdbcOpenConnectionAtExit(t *testing.T) {
	needSqlite(t)
	prog := filepath.Join(t.TempDir(), "main.tsv")
	src := `import { TDBC } from "tsv:tdbc"
async function main(): Promise<void> {
  const db = await TDBC.connect("sqlite::memory:")
  await db.exec("create table t (a)")
  console.log("done")
}
main()
`
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := runOK(t, "run", prog); out != "done\n" {
		t.Fatalf("output %q", out)
	}
}

// A pending query is real I/O: waiting for it is not a deadlock, but waiting
// for a promise nobody can settle is, once the query is done.
func TestTdbcPendingQueryIsNotADeadlock(t *testing.T) {
	needSqlite(t)
	prog := filepath.Join(t.TempDir(), "main.tsv")
	src := `import { TDBC } from "tsv:tdbc"
async function main(): Promise<void> {
  const db = await TDBC.connect("sqlite::memory:")
  const n = (await db.rows("with recursive r(n) as (select 1 union all select n + 1 from r where n < 300000) select count(*) as n from r"))[0].num("n")
  console.log("counted", n)
  await new Promise<void>((resolve, reject) => { })
}
await main()
`
	if err := os.WriteFile(prog, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := tsv(t, "run", prog)
	if !strings.Contains(stdout, "counted 300000") {
		t.Fatalf("the query must finish before the deadlock is reported: %q %q", stdout, stderr)
	}
	if code == 0 || !strings.Contains(strings.ToLower(stderr), "deadlock") {
		t.Fatalf("the unsettled promise must be reported as a deadlock, got %d: %s", code, stderr)
	}
}

func writeProg(t *testing.T, src string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "main.tsv")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A row type that cannot be read from a database is reported where the user
// wrote it, not inside the library.
func TestTdbcRowTypeErrorsPointAtTheCallSite(t *testing.T) {
	cases := []struct{ decl, want string }{
		{"interface Bad { a: number[] }", "row type Bad: a: a column cannot be an array or a tuple"},
		{"class Tagged extends Uint8Array { }\ninterface Bad { a: Tagged }", "a column can only be Uint8Array, not Tagged"},
		{"class Day extends Date { }\ninterface Bad { a: Day }", "cannot extend the final class \"Date\""},
		{"interface Bad { a: Buffer }", "a column can only be Uint8Array, not Buffer"},
	}
	for _, c := range cases {
		src := "import { TDBC } from \"tsv:tdbc\"\n" + c.decl + "\nasync function main(): Promise<void> {\n  const db = await TDBC.connect(\"sqlite::memory:\")\n  await db.query<Bad>(\"select 1\")\n}\nmain()\n"
		_, stderr, code := tsv(t, "run", writeProg(t, src))
		if code == 0 || !strings.Contains(stderr, c.want) {
			t.Errorf("%s: want %q, got code %d: %s", c.decl, c.want, code, stderr)
		}
		if strings.Contains(stderr, "@std") || !strings.Contains(stderr, "main.tsv:") {
			t.Errorf("%s: the error must point at main.tsv, got %s", c.decl, stderr)
		}
	}
}

// A trap ends the run while statements are queued: the running one is
// interrupted and the queued ones never start, so the exit is quick.
func TestTdbcQueuedJobsDoNotDelayExit(t *testing.T) {
	needSqlite(t)
	src := `import { TDBC } from "tsv:tdbc"
const db = await TDBC.connect("sqlite::memory:")
const q = "with recursive c(i) as (select 1 union all select i+1 from c where i<400000000) select count(*) from c"
db.exec(q)
db.exec(q)
db.exec(q)
db.exec(q)
setTimeout(() => { throw new Error("boom") }, 50)
`
	start := time.Now()
	_, stderr, code := tsv(t, "run", writeProg(t, src))
	if code == 0 || !strings.Contains(stderr, "boom") {
		t.Fatalf("the program must fail with boom, got %d: %s", code, stderr)
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Fatalf("exit took %s: the queued statements ran", d)
	}
}

// A "file:" DSN is not a URI here: it is a relative path called file:... and
// the permission gate sees where it really lands, so vfs=, immutable=1 and an
// absolute file:/abs cannot reach outside the grant.
func TestTdbcFileURIsDoNotEscapeTheGrant(t *testing.T) {
	needSqlite(t)
	dir, outside := t.TempDir(), t.TempDir()
	target := filepath.Join(outside, "escape.db")
	for _, dsn := range []string{
		"file:" + target,
		"file:" + target + "?immutable=1&vfs=unix-none",
		"file:" + target + "?mode=ro",
	} {
		src := "import { TDBC } from \"tsv:tdbc\"\nconst db = await TDBC.connect(" + "\"sqlite:" + dsn + "\"" + ")\nawait db.exec(\"create table pwn(x)\")\nconsole.log(\"wrote\")\n"
		p := filepath.Join(dir, "main.tsv")
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		// Granted only for dir: the outside directory must stay untouched.
		_, stderr, code := tsv(t, "run", "--allow-read="+dir, "--allow-write="+dir, p)
		if code == 0 {
			t.Errorf("%s: it must not open anything outside the grant", dsn)
		}
		if _, err := os.Stat(target); err == nil {
			t.Fatalf("%s: wrote %s outside the grant (%s)", dsn, target, stderr)
		}
	}
}

// debug: true writes one line per operation to stderr, and nothing to stdout.
func TestTdbcDebugOutput(t *testing.T) {
	needSqlite(t)
	src := `import { TDBC } from "tsv:tdbc"
const db = await TDBC.connect("sqlite::memory:", { debug: true, logParams: true })
await db.execScript("create table u (name text unique)")
await db.exec("insert into u values (?)", ["ana"])
try { await db.exec("insert into u values (?)", ["ana"]) } catch (e) {}
console.log((await db.query<{ name: string }>("select * from u where name = ?", ["ana"])).length)
await db.close()
`
	p := filepath.Join(t.TempDir(), "main.tsv")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := tsv(t, "run", p)
	if code != 0 || strings.TrimSpace(stdout) != "1" {
		t.Fatalf("code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	norm := regexp.MustCompile(`\[tdbc\] [0-9.]+ms`).ReplaceAllString(stderr, "[tdbc] Xms")
	for _, want := range []string{
		"[tdbc] Xms execScript create table u (name text unique) -> 0 rows\n",
		`[tdbc] Xms exec insert into u values (?) ["ana"] -> 1 row` + "\n",
		`[tdbc] Xms exec insert into u values (?) ["ana"] ERROR SQLITE_CONSTRAINT: `,
		`[tdbc] Xms query select * from u where name = ? ["ana"] -> 1 row` + "\n",
		"[tdbc] Xms close\n",
	} {
		if !strings.Contains(norm, want) {
			t.Errorf("stderr lacks %q:\n%s", want, norm)
		}
	}
}

// poolProgram uses a Pool over a file database: writes go through a pinned
// transaction, reads run concurrently on several connections.
const poolProgram = `import { TDBC } from "tsv:tdbc"
async function main(): Promise<void> {
  const pool = TDBC.pool("sqlite:" + process.argv[1], { max: 3, acquireTimeoutMs: 5000 })
  await pool.exec("create table t (n integer)")
  await pool.transaction(async (tx) => {
    for (let i = 1; i <= 5; i++) { await tx.exec("insert into t values (?)", [i]) }
  })
  const sums = await Promise.all([1, 2, 3, 4, 5, 6].map(async (k) => (await pool.query<{ s: number }>("select sum(n) as s from t"))[0].s))
  console.log(sums.join(","), pool.stats().open <= 3)
  await pool.close()
}
main()
`

func TestTdbcPoolOnAFile(t *testing.T) {
	needSqlite(t)
	dir := t.TempDir()
	prog := filepath.Join(dir, "main.tsv")
	if err := os.WriteFile(prog, []byte(poolProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	out, stderr, code := tsv(t, "run", "--allow-read="+dir, "--allow-write="+dir, prog, filepath.Join(dir, "p.db"))
	if code != 0 || strings.TrimSpace(out) != "15,15,15,15,15,15 true" {
		t.Fatalf("code %d, out %q, stderr %s", code, out, stderr)
	}
}

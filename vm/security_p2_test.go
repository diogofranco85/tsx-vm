package vm_test

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Security P2: resource limits and hardened defaults.

// fetch no longer gunzips on its own (a 200 KB body became 200 MB) and text(),
// json() and bytes() stop at maxResponseSize with EMSGSIZE.
func TestFetchNoTransparentGunzipAndMaxResponseSize(t *testing.T) {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(make([]byte, 5<<20))
	w.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bomb" {
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(gz.Bytes())
			return
		}
		fmt.Fprint(w, strings.Repeat("a", 1000))
	}))
	defer srv.Close()
	src := fmt.Sprintf(`async function main(): Promise<void> {
  const b = await (await fetch(%[1]q + "/bomb")).bytes()
  console.log(b.length < 100000)
  try { await (await fetch(%[1]q + "/big", { maxResponseSize: 999 })).text() } catch (e) { console.log(e instanceof NetError ? e.code : "?", e.message) }
  console.log((await (await fetch(%[1]q + "/big", { maxResponseSize: Infinity })).text()).length)
  console.log((await (await fetch(%[1]q + "/big", { maxResponseSize: 1000 })).bytes()).length)
}
main()
`, srv.URL)
	out, errOut, err := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	if err != nil {
		t.Fatalf("%v %s", err, errOut)
	}
	if want := "true\nEMSGSIZE EMSGSIZE: the response body exceeds maxResponseSize (999 bytes)\n1000\n1000\n"; out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

// A stored hash cannot demand more than verifyPassword's limits; Argon2 memory
// counts against --max-memory; concurrent jobs wait for a slot.
func TestVerifyPasswordLimitsAndMemory(t *testing.T) {
	src := `import { verifyPassword, hashPassword } from "tsv:crypto"
const salt = "$c29tZXNhbHQ$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
async function main(): Promise<void> {
  for (const h of ["m=1000000,t=1,p=1", "m=64,t=11,p=1", "m=64,t=1,p=5"]) {
    try { await verifyPassword("x", "$argon2id$v=19$" + h + salt); console.log("accepted") } catch (e) { console.log(e.name, e.message) }
  }
  console.log(await verifyPassword("x", "$argon2id$v=19$m=64,t=1,p=1" + salt, { maxMemory: 1048576 }))
  try { await verifyPassword("x", "$argon2id$v=19$m=64,t=1,p=1" + salt, { maxMemory: 1024 }) } catch (e) { console.log(e.name) }
  const ps: Promise<string>[] = []
  for (let i = 0; i < 6; i++) { ps.push(hashPassword("p" + String(i))) }
  let n = 0
  for (const p of ps) { n += (await p).length > 40 ? 1 : 0 }
  console.log(n)
}
main()
`
	out, errOut, err := runNet(t, src, vm.Permissions{}, vm.Options{})
	if err != nil {
		t.Fatalf("%v %s", err, errOut)
	}
	want := "RangeError verifyPassword: the hash asks for 1000000 KiB of memory, over maxMemory (67108864 bytes)\n" +
		"RangeError verifyPassword: the hash asks for 11 passes, over maxTime (10)\n" +
		"RangeError verifyPassword: the hash asks for 5 lanes, over maxParallelism (4)\nfalse\nRangeError\n6\n"
	if out != want {
		t.Errorf("got %q want %q", out, want)
	}
	// 19 MiB of Argon2 memory does not fit in a 4 MiB limit: refused before starting.
	out, errOut, err = runNet(t, `import { hashPassword } from "tsv:crypto"
try { await hashPassword("x") } catch (e) { console.log(e.name, e.message) }
`, vm.Permissions{}, vm.Options{MemoryLimit: 4 << 20})
	if err != nil || out != "RangeError Crypto.argon2id: out of memory\n" {
		t.Errorf("max-memory: %q %q %v", out, errOut, err)
	}
}

func TestBlake2bHash(t *testing.T) {
	expect(t, `import { createHash } from "tsv:crypto"
console.log(createHash("blake2b").update("abc").digest("hex").slice(0, 16), createHash("blake2b512").update("abc").digest().length)
`, "ba80a53f981c4d0d 64\n")
}

// A result is cut while it is built: maxResultSize and --max-memory stop the
// step loop with TDBC_TOO_LARGE instead of building 3 million rows first.
func TestTDBCResultBudget(t *testing.T) {
	q := "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c LIMIT 3000000) SELECT x, 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx' AS pad FROM c"
	src := `import { TDBC, Row, TdbcError } from "tsv:tdbc"
const db = await TDBC.connect("sqlite::memory:", { maxResultSize: 100000 })
try { await db.rows(` + "`" + q + "`" + `) ; console.log("no") } catch (e) { console.log((e as TdbcError).code) }
console.log((await db.rows("select 1 as x")).length)
const big = await TDBC.connect("sqlite::memory:", { maxResultSize: Infinity })
console.log((await big.rows("select 1 as x")).length)
`
	out, errOut, err := runNet(t, src, vm.Permissions{}, vm.Options{})
	if err != nil || out != "TDBC_TOO_LARGE\n1\n1\n" {
		t.Errorf("maxResultSize: %q %q %v", out, errOut, err)
	}
	src = `import { TDBC, Row, TdbcError } from "tsv:tdbc"
const db = await TDBC.connect("sqlite::memory:")
try { await db.rows(` + "`" + q + "`" + `) ; console.log("no") } catch (e) { console.log((e as TdbcError).code) }
`
	out, errOut, err = runNet(t, src, vm.Permissions{}, vm.Options{MemoryLimit: 16 << 20})
	if err != nil || out != "TDBC_TOO_LARGE\n" {
		t.Errorf("--max-memory: %q %q %v", out, errOut, err)
	}
}

// SQLite's side files need write permission too: a grant of the one file does
// not cover -journal/-wal/-shm, and a WAL database cannot be read with only a
// read grant (reading it creates -shm).
func TestTDBCSidecarPermissions(t *testing.T) {
	dir := t.TempDir()
	db := dir + "/one.db"
	src := `import { TDBC } from "tsv:tdbc"
const c = await TDBC.connect("sqlite:` + db + `")
await c.exec("create table t (x)")
await c.close()
console.log("ok")
`
	out, _, err := runNet(t, src, vm.Permissions{Read: []string{db}, Write: []string{db}}, vm.Options{})
	if err == nil || !strings.Contains(err.Error(), "-journal") || out != "" {
		t.Errorf("file-scoped write grant: %q %v", out, err)
	}
	if out, errOut, err := runNet(t, src, vm.Permissions{Read: []string{dir}, Write: []string{dir}}, vm.Options{}); err != nil || out != "ok\n" {
		t.Fatalf("directory grant: %q %q %v", out, errOut, err)
	}
	// Turn the database into WAL mode, then open it read-only.
	wal := `import { TDBC } from "tsv:tdbc"
const c = await TDBC.connect("sqlite:` + db + `")
await c.exec("PRAGMA journal_mode = WAL")
await c.close()
`
	if _, errOut, err := runNet(t, wal, vm.Permissions{Read: []string{dir}, Write: []string{dir}}, vm.Options{}); err != nil {
		t.Fatalf("%v %s", err, errOut)
	}
	ro := `import { TDBC } from "tsv:tdbc"
const c = await TDBC.connect("sqlite:` + db + `?mode=ro")
console.log((await c.rows("select 1 as x")).length)
`
	if _, _, err := runNet(t, ro, vm.Permissions{Read: []string{dir}}, vm.Options{}); err == nil || !strings.Contains(err.Error(), "-wal") {
		t.Errorf("WAL database with a read grant: %v", err)
	}
	if out, errOut, err := runNet(t, ro, vm.Permissions{Read: []string{dir}, Write: []string{dir}}, vm.Options{}); err != nil || out != "1\n" {
		t.Errorf("WAL database read-only with write on the directory: %q %q %v", out, errOut, err)
	}
}

// debug: true no longer logs parameter values unless logParams: true.
func TestTDBCDebugHidesParamsAndRegisterDriver(t *testing.T) {
	src := `import { TDBC, Driver, DriverConnection, ConnectOptions, TdbcError } from "tsv:tdbc"
const db = await TDBC.connect("sqlite::memory:", { debug: true })
await db.exec("create table u (name)")
await db.run("insert into u values (?)", ["S3cret!"])
await db.close()
const on = await TDBC.connect("sqlite::memory:", { debug: true, logParams: true })
await on.run("select ?", ["visible"])
await on.close()
const d = new SqliteDriverProbe()
try { TDBC.registerDriver(d); console.log("replaced") } catch (e) { console.log((e as TdbcError).message) }
TDBC.registerDriver(d, { replace: true })
console.log("replaced on purpose")
class SqliteDriverProbe implements Driver {
  readonly name: string = "sqlite"
  async connect(dsn: string, options: ConnectOptions): Promise<DriverConnection> { throw new Error("x") }
}
`
	out, errOut, err := runNet(t, src, vm.Permissions{}, vm.Options{})
	if err != nil {
		t.Fatalf("%v %s", err, errOut)
	}
	if strings.Contains(errOut, "S3cret!") || !strings.Contains(errOut, `["?"]`) || !strings.Contains(errOut, `["visible"]`) {
		t.Errorf("log: %q", errOut)
	}
	if want := "a driver named \"sqlite\" is already registered; pass { replace: true } to replace it\nreplaced on purpose\n"; out != want {
		t.Errorf("registerDriver: %q", out)
	}
}

// replace and replaceAll check the size before building.
func TestStringReplaceChecksSizeFirst(t *testing.T) {
	src := `const s = "a".repeat(30000)
try { s.replaceAll("a", "b".repeat(30000)); console.log("built") } catch (e) { console.log(e.name, e.message) }
try { s.replaceAll("a", "$'"); console.log("built") } catch (e) { console.log(e.name, e.message) }
console.log("abc".replaceAll("b", "$&$&"), "abc".replace("b", "[$` + "`" + `|$']"))
`
	out, errOut, err := runNet(t, src, vm.Permissions{}, vm.Options{MemoryLimit: 3 << 20})
	if err != nil {
		t.Fatalf("%v %s", err, errOut)
	}
	if want := "RangeError String.replaceAll: invalid string length\nRangeError String.replaceAll: invalid string length\nabbc a[a|c]c\n"; out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

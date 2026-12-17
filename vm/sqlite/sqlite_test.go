//go:build cgo && !nosqlite

package sqlite

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func mustOpen(t *testing.T) *DB {
	t.Helper()
	db, err := Open(":memory:", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func TestRoundTripAllKinds(t *testing.T) {
	db := mustOpen(t)
	if _, err := db.Exec("create table t (i integer, f real, s text, b blob, n integer)"); err != nil {
		t.Fatal(err)
	}
	ins, err := db.Prepare("insert into t values (?, ?, ?, ?, ?)")
	if err != nil {
		t.Fatal(err)
	}
	r, err := ins.Run([]Cell{{Kind: Int, I: 1 << 60}, {Kind: Float, F: 1.5}, {Kind: Text, S: ""}, {Kind: Blob, B: []byte{0, 1, 2}}, {}}, nil, 0)
	if err != nil || r.Changes != 1 || r.LastID != 1 {
		t.Fatalf("insert: %+v %v", r, err)
	}
	sel, _ := db.Prepare("select * from t")
	r, err = sel.Run(nil, nil, 0)
	if err != nil || len(r.Rows) != 1 {
		t.Fatalf("select: %+v %v", r, err)
	}
	row := r.Rows[0]
	if row[0].I != 1<<60 || row[1].F != 1.5 || row[2].Kind != Text || row[2].S != "" || string(row[3].B) != "\x00\x01\x02" || row[4].Kind != Null {
		t.Fatalf("row = %+v", row)
	}
	if len(r.Columns) != 5 || r.Columns[3] != "b" {
		t.Fatalf("columns = %v", r.Columns)
	}
}

func TestNamedAndCountErrors(t *testing.T) {
	db := mustOpen(t)
	db.Exec("create table t (a, b)")
	st, _ := db.Prepare("insert into t values (:a, :b)")
	if _, err := st.Run([]Cell{{Kind: Int, I: 1}, {Kind: Int, I: 2}}, []string{":a", "b"}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Run([]Cell{{Kind: Int, I: 1}}, []string{"zzz"}, 0); err == nil {
		t.Fatal("an unknown name must fail")
	}
	if _, err := st.Run([]Cell{{Kind: Int, I: 1}}, nil, 0); err == nil {
		t.Fatal("a wrong count must fail")
	}
}

func TestConstraintCode(t *testing.T) {
	db := mustOpen(t)
	db.Exec("create table t (a integer primary key)")
	_, err := db.Exec("insert into t values (1); insert into t values (1)")
	if e, ok := err.(*Error); !ok || e.Code != "SQLITE_CONSTRAINT" {
		t.Fatalf("err = %v", err)
	}
}

func TestAttachAndExtensionsAreBlocked(t *testing.T) {
	db := mustOpen(t)
	dir := t.TempDir()
	for _, sql := range []string{
		"attach database '" + filepath.Join(dir, "x.db") + "' as x",
		"select load_extension('/nonexistent')",
		"vacuum into '" + filepath.Join(dir, "y.db") + "'",
	} {
		if _, err := db.Exec(sql); err == nil {
			t.Errorf("%q must be refused", sql)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "x.db")); err == nil {
		t.Error("attach created a file")
	}
	if _, err := os.Stat(filepath.Join(dir, "y.db")); err == nil {
		t.Error("vacuum into created a file")
	}
}

func TestReadOnlyAndMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	if _, err := Open(path, true); err == nil {
		t.Fatal("a read-only open must not create the file")
	}
	db, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	db.Exec("create table t (a)")
	db.Close()
	ro, err := Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.Exec("insert into t values (1)"); err == nil {
		t.Fatal("a read-only connection must refuse a write")
	} else if e := err.(*Error); e.Code != "SQLITE_READONLY" {
		t.Fatalf("code = %s", e.Code)
	}
}

func TestClosedAndScripts(t *testing.T) {
	db := mustOpen(t)
	st, _ := db.Prepare("select 1")
	if _, err := db.Prepare("select 1; select 2"); err == nil {
		t.Fatal("two statements must be refused by prepare")
	}
	st.Close()
	st.Close()
	if _, err := st.Run(nil, nil, 0); err == nil {
		t.Fatal("a closed statement must fail")
	}
	db.Close()
	if _, err := db.Exec("select 1"); err == nil {
		t.Fatal("a closed connection must fail")
	}
}

func TestDangerousFunctionsAndPragmasAreRefused(t *testing.T) {
	db := mustOpen(t)
	dir := t.TempDir()
	for _, sql := range []string{
		"select fts3_tokenizer('simple', x'4141414141414141')",
		"select fts3_tokenizer('simple')",
		"pragma writable_schema=1",
		"pragma temp_store_directory='" + dir + "'",
		"pragma data_store_directory='" + dir + "'",
		"pragma temp_store_directory='/nonexistent-dir-for-tdbc'",
	} {
		if _, err := db.Exec(sql); err == nil {
			t.Errorf("%q must be refused", sql)
		}
	}
	// The exploit of the review: with the tokenizer refused, this cannot jump.
	if _, err := db.Exec("create virtual table v using fts3(x, tokenize=simple); insert into v values ('hello')"); err != nil {
		t.Fatalf("the built-in tokenizer must still work: %v", err)
	}
	for _, sql := range []string{"pragma foreign_keys=1", "pragma user_version=3", "pragma table_info(v)"} {
		if _, err := db.Exec(sql); err != nil {
			t.Errorf("%q is allowed: %v", sql, err)
		}
	}
}

func TestDefensiveModeBlocksWritableSchema(t *testing.T) {
	db := mustOpen(t)
	db.Exec("create table t (a)")
	if _, err := db.Exec("update sqlite_master set name='x' where name='t'"); err == nil {
		t.Error("sqlite_master must not be writable")
	}
}

func TestRunChangesIsADeltaAndTrailingCommentsAreAccepted(t *testing.T) {
	db := mustOpen(t)
	db.Exec("create table t (a)")
	ins, _ := db.Prepare("insert into t values (1) -- trailing comment\n; /* more */ ")
	if ins == nil {
		t.Fatal("a trailing comment must be accepted")
	}
	if r, err := ins.Run(nil, nil, 0); err != nil || r.Changes != 1 {
		t.Fatalf("insert: %+v %v", r, err)
	}
	ddl, _ := db.Prepare("create table u (b)")
	if r, err := ddl.Run(nil, nil, 0); err != nil || r.Changes != 0 {
		t.Fatalf("a DDL statement must report 0 changes, got %+v %v", r, err)
	}
	pr, _ := db.Prepare("pragma user_version=2")
	if r, err := pr.Run(nil, nil, 0); err != nil || r.Changes != 0 {
		t.Fatalf("a pragma must report 0 changes, got %+v %v", r, err)
	}
	if _, err := db.Prepare("select 1; select 2 -- x"); err == nil {
		t.Error("a second statement must still be refused")
	}
}

func TestNulBytesAreErrors(t *testing.T) {
	db := mustOpen(t)
	if _, err := db.Prepare("select 1;\x00 drop table x"); err == nil {
		t.Error("prepare must refuse a NUL byte")
	}
	if _, err := db.Exec("select 1;\x00select 2"); err == nil {
		t.Error("exec must refuse a NUL byte")
	}
	if _, err := Open("a\x00b", false); err == nil {
		t.Error("open must refuse a NUL byte")
	}
}

func TestOpenRefusesURIs(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{
		"file:" + filepath.Join(dir, "a.db"),
		"file:" + filepath.Join(dir, "a.db") + "?immutable=1&vfs=unix-none",
	} {
		if db, err := Open(p, false); err == nil {
			db.Close()
			t.Errorf("%q must be refused", p)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "a.db")); err == nil {
		t.Error("a URI open created a file")
	}
}

// Security P3: a cell is sized before it is copied, so one huge value never
// becomes a Go value when the budget is smaller.
func TestHugeCellStopsBeforeTheCopy(t *testing.T) {
	db := mustOpen(t)
	st, err := db.Prepare("select zeroblob(200000000), 1")
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err = st.Run(nil, nil, 1<<20)
	runtime.ReadMemStats(&after)
	var se *Error
	if !errors.As(err, &se) || se.Code != "TDBC_TOO_LARGE" {
		t.Fatalf("got %v", err)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 50<<20 {
		t.Fatalf("copied %d MB before refusing", grew>>20)
	}
	st2, _ := db.Prepare("select hex(zeroblob(1000000))")
	if _, err := st2.Run(nil, nil, 1<<20); err == nil {
		t.Fatal("a 2 MB text passed a 1 MB budget")
	}
}

// A string or blob over the bind limit is refused, not passed as a negative C int.
func TestBindTooBig(t *testing.T) {
	old := maxBindLen
	maxBindLen = 10
	defer func() { maxBindLen = old }()
	db := mustOpen(t)
	st, _ := db.Prepare("select ?")
	for _, c := range []Cell{{Kind: Text, S: "01234567890"}, {Kind: Blob, B: make([]byte, 11)}} {
		_, err := st.Run([]Cell{c}, nil, 0)
		var se *Error
		if !errors.As(err, &se) || se.Code != "SQLITE_TOOBIG" {
			t.Fatalf("got %v", err)
		}
	}
	if _, err := st.Run([]Cell{{Kind: Text, S: "0123456789"}}, nil, 0); err != nil {
		t.Fatal(err)
	}
}

// SQLITE_LIMIT_LENGTH is set: SQL cannot build a value past 1e9 bytes.
func TestLengthLimit(t *testing.T) {
	db := mustOpen(t)
	st, _ := db.Prepare("select zeroblob(2000000000)")
	if _, err := st.Run(nil, nil, 0); err == nil {
		t.Fatal("a 2 GB blob was built")
	}
}

// statementTimeout interrupts a runaway recursive query and the connection
// stays usable.
func TestStatementTimeout(t *testing.T) {
	db := mustOpen(t)
	db.SetTimeout(100 * time.Millisecond)
	const q = "with recursive c(x) as (select 1 union all select x+1 from c) select count(*) from c"
	st, _ := db.Prepare(q)
	start := time.Now()
	_, err := st.Run(nil, nil, 0)
	var se *Error
	if !errors.As(err, &se) || se.Code != "TDBC_TIMEOUT" || time.Since(start) > 5*time.Second {
		t.Fatalf("run: %v after %v", err, time.Since(start))
	}
	if _, err := db.Exec(q); !errors.As(err, &se) || se.Code != "TDBC_TIMEOUT" {
		t.Fatalf("exec: %v", err)
	}
	if r, err := mustPrepare(t, db, "select 7").Run(nil, nil, 0); err != nil || r.Rows[0][0].I != 7 {
		t.Fatalf("after the timeout: %v", err)
	}
}

func mustPrepare(t *testing.T, db *DB, sql string) *Stmt {
	t.Helper()
	st, err := db.Prepare(sql)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestErrorKinds(t *testing.T) {
	db := mustOpen(t)
	db.Exec("pragma foreign_keys = on")
	db.Exec("create table p (id integer primary key, n text not null unique, c integer check (c > 0))")
	db.Exec("create table q (p integer references p(id))")
	db.Exec("insert into p (n, c) values ('a', 1)")
	cases := map[string]string{
		"insert into p (n, c) values ('a', 1)":  "unique",
		"insert into p (id, n) values (1, 'z')": "unique",
		"insert into q values (9)":              "foreignKey",
		"insert into p (c) values (1)":          "notNull",
		"insert into p (n, c) values ('b', 0)":  "check",
		"selec 1":                               "syntax",
		"select * from nope":                    "syntax",
		"pragma writable_schema = on":           "permission",
	}
	for sql, want := range cases {
		_, err := db.Exec(sql)
		var se *Error
		if !errors.As(err, &se) || se.KindName() != want {
			t.Errorf("%s: %v, want kind %s", sql, err, want)
		}
	}
	if (&Error{Code: "TDBC_TIMEOUT"}).KindName() != "timeout" || (&Error{Code: "SQLITE_BUSY"}).KindName() != "timeout" {
		t.Error("timeout kinds")
	}
	if (&Error{Code: "SQLITE_CONSTRAINT", Ext: 2067}).SQLState() != "23505" {
		t.Error("sqlstate")
	}
}

func TestReadOnlyTxAndRunLimit(t *testing.T) {
	db := mustOpen(t)
	db.Exec("create table t (a)")
	if err := db.SetReadOnlyTx(true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("insert into t values (1)"); err == nil {
		t.Fatal("a write must fail in a read-only transaction")
	}
	st, _ := db.Prepare("insert into t values (1)")
	if _, err := st.Run(nil, nil, 0); err == nil {
		t.Fatal("a prepared write must fail")
	}
	db.Exec("pragma query_only = off")
	if _, err := st.Run(nil, nil, 0); err == nil {
		t.Fatal("the check must not depend on the pragma")
	}
	db.SetReadOnlyTx(false)
	if _, err := st.Run(nil, nil, 0); err != nil {
		t.Fatal(err)
	}
	slow, _ := db.Prepare("with recursive r(n) as (select 1 union all select n+1 from r) select count(*) from r")
	_, err := slow.RunLimit(nil, nil, 0, 50*time.Millisecond)
	var se *Error
	if !errors.As(err, &se) || se.Code != "TDBC_TIMEOUT" {
		t.Fatalf("got %v", err)
	}
}

func TestColumnTypes(t *testing.T) {
	for decl, want := range map[string]string{"INTEGER": "int", "BIGINT": "int", "VARCHAR(5)": "text", "DOUBLE": "float", "BOOLEAN": "bool", "DATETIME": "timestamp", "": "unknown", "BLOB": "bytes", "DECIMAL(5,2)": "numeric"} {
		if got := ColumnType(decl); got != want {
			t.Errorf("%q: %s, want %s", decl, got, want)
		}
	}
	if VersionNumber() < 3000000 {
		t.Error("version")
	}
}

func TestCursorBlocks(t *testing.T) {
	db := mustOpen(t)
	db.Exec("create table t (n integer); insert into t values (1),(2),(3),(4),(5)")
	st, _ := db.Prepare("select n from t where n > ? order by n")
	if err := st.OpenCursor([]Cell{{Kind: Int, I: 0}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Run([]Cell{{Kind: Int, I: 0}}, nil, 0); err == nil {
		t.Fatal("a statement with an open cursor must refuse Run")
	}
	var sizes []int
	for {
		r, err := st.Fetch(2, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		sizes = append(sizes, len(r.Rows))
		if len(r.Rows) < 2 {
			break
		}
	}
	if len(sizes) != 3 || sizes[0] != 2 || sizes[2] != 1 {
		t.Fatalf("blocks = %v", sizes)
	}
	if _, err := st.Fetch(2, 0, 0); err == nil {
		t.Fatal("fetch after the end must fail: the cursor closed itself")
	}
	if r, err := st.Run([]Cell{{Kind: Int, I: 3}}, nil, 0); err != nil || len(r.Rows) != 2 {
		t.Fatalf("the statement is free again: %v %v", r, err)
	}
}

func TestCursorBudgetPerBlockAndEarlyClose(t *testing.T) {
	db := mustOpen(t)
	db.Exec("create table t (s text); insert into t values (hex(zeroblob(1000))),(hex(zeroblob(1000))),(hex(zeroblob(1000)))")
	st, _ := db.Prepare("select s from t")
	st.OpenCursor(nil, nil)
	if _, err := st.Fetch(1, 3000, 0); err != nil {
		t.Fatalf("one 2000-byte row fits a 3000-byte block: %v", err)
	}
	if _, err := st.Fetch(2, 3000, 0); err == nil {
		t.Fatal("two rows exceed the block budget")
	}
	st.OpenCursor(nil, nil)
	st.Fetch(1, 0, 0)
	st.CloseCursor()
	if _, err := st.Fetch(1, 0, 0); err == nil {
		t.Fatal("closed cursor")
	}
	// a timeout during a block closes the cursor with TDBC_TIMEOUT
	slow, _ := db.Prepare("with recursive r(n) as (select 1 union all select n + 1 from r) select n from r where n < 0")
	slow.OpenCursor(nil, nil)
	_, err := slow.Fetch(1, 0, 50*time.Millisecond)
	var se *Error
	if !errors.As(err, &se) || se.Code != "TDBC_TIMEOUT" {
		t.Fatalf("err = %v", err)
	}
}

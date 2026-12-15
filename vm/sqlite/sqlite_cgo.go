//go:build cgo && !nosqlite

package sqlite

// ponytail: this machine has libsqlite3.so.0 but no sqlite3.h and no
// libsqlite3.so symlink (both come with libsqlite3-dev), so the preamble
// declares the few prototypes and constants it uses instead of including the
// header, and links the runtime library by its file name (`-l:`, GNU ld). That
// also works where the dev package is installed. The ABI of these functions
// has been stable since SQLite 3.x; if a platform's linker lacks `-l:` (macOS),
// switch the flag to `-lsqlite3` and add the dev package to the build notes.

/*
#cgo LDFLAGS: -l:libsqlite3.so.0
#include <stdlib.h>
#include <strings.h>

typedef struct sqlite3 sqlite3;
typedef struct sqlite3_stmt sqlite3_stmt;

int sqlite3_open_v2(const char*, sqlite3**, int, const char*);
int sqlite3_close_v2(sqlite3*);
int sqlite3_busy_timeout(sqlite3*, int);
int sqlite3_limit(sqlite3*, int, int);
int sqlite3_prepare_v2(sqlite3*, const char*, int, sqlite3_stmt**, const char**);
int sqlite3_step(sqlite3_stmt*);
int sqlite3_reset(sqlite3_stmt*);
int sqlite3_clear_bindings(sqlite3_stmt*);
int sqlite3_finalize(sqlite3_stmt*);
int sqlite3_stmt_readonly(sqlite3_stmt*);
int sqlite3_bind_parameter_count(sqlite3_stmt*);
int sqlite3_bind_parameter_index(sqlite3_stmt*, const char*);
int sqlite3_bind_null(sqlite3_stmt*, int);
int sqlite3_bind_int64(sqlite3_stmt*, int, long long);
int sqlite3_bind_double(sqlite3_stmt*, int, double);
int sqlite3_bind_text(sqlite3_stmt*, int, const char*, int, void(*)(void*));
int sqlite3_bind_blob(sqlite3_stmt*, int, const void*, int, void(*)(void*));
int sqlite3_bind_zeroblob(sqlite3_stmt*, int, int);
int sqlite3_column_count(sqlite3_stmt*);
const char* sqlite3_column_name(sqlite3_stmt*, int);
int sqlite3_column_type(sqlite3_stmt*, int);
long long sqlite3_column_int64(sqlite3_stmt*, int);
double sqlite3_column_double(sqlite3_stmt*, int);
const unsigned char* sqlite3_column_text(sqlite3_stmt*, int);
const void* sqlite3_column_blob(sqlite3_stmt*, int);
int sqlite3_column_bytes(sqlite3_stmt*, int);
int sqlite3_errcode(sqlite3*);
const char* sqlite3_errmsg(sqlite3*);
long long sqlite3_last_insert_rowid(sqlite3*);
int sqlite3_changes(sqlite3*);
int sqlite3_total_changes(sqlite3*);
void sqlite3_interrupt(sqlite3*);
int sqlite3_db_config(sqlite3*, int, ...);
int sqlite3_set_authorizer(sqlite3*, int (*)(void*, int, const char*, const char*, const char*, const char*), void*);

// The authorizer is what keeps SQL from reaching memory or files the
// permission gate never saw. It denies ATTACH, the functions that load code or
// take a raw pointer (load_extension, fts3_tokenizer), and every pragma that is
// not on the allowlist below: temp_store_directory and data_store_directory
// would let SQL pick a directory, writable_schema and the like corrupt the
// file. VACUUM INTO is stopped by the same ATTACH check, and tested.
static const char* const tsv_pragmas[] = {
	"application_id", "auto_vacuum", "analysis_limit", "busy_timeout", "cache_size",
	"case_sensitive_like", "collation_list", "compile_options", "data_version",
	"database_list", "defer_foreign_keys", "encoding", "foreign_key_check",
	"foreign_key_list", "foreign_keys", "freelist_count", "function_list",
	"ignore_check_constraints", "incremental_vacuum", "index_info", "index_list",
	"index_xinfo", "integrity_check", "journal_mode", "journal_size_limit",
	"locking_mode", "max_page_count", "mmap_size", "module_list", "optimize",
	"page_count", "page_size", "pragma_list", "query_only", "quick_check",
	"read_uncommitted", "recursive_triggers", "secure_delete", "shrink_memory",
	"synchronous", "table_info", "table_list", "table_xinfo", "temp_store",
	"user_version", "wal_autocheckpoint", "wal_checkpoint", 0
};
static int tsv_auth(void* u, int action, const char* a, const char* b, const char* c, const char* d) {
	if (action == 24) return 1; // SQLITE_ATTACH -> SQLITE_DENY
	if (action == 31 && b != 0 && (strcasecmp(b, "load_extension") == 0 || strcasecmp(b, "fts3_tokenizer") == 0)) return 1; // SQLITE_FUNCTION
	if (action == 19) { // SQLITE_PRAGMA
		for (int i = 0; tsv_pragmas[i]; i++) if (a != 0 && strcasecmp(a, tsv_pragmas[i]) == 0) return 0;
		return 1;
	}
	return 0;
}
static int tsv_lock_down(sqlite3* db) {
	int r = 0;
	sqlite3_limit(db, 7, 0); // SQLITE_LIMIT_ATTACHED
	sqlite3_db_config(db, 1005, 0, &r); // SQLITE_DBCONFIG_ENABLE_LOAD_EXTENSION off
	sqlite3_db_config(db, 1004, 0, &r); // SQLITE_DBCONFIG_ENABLE_FTS3_TOKENIZER off
	sqlite3_db_config(db, 1010, 1, &r); // SQLITE_DBCONFIG_DEFENSIVE: no writable_schema, no raw writes
	return sqlite3_set_authorizer(db, tsv_auth, 0);
}
static int tsv_bind_empty(sqlite3_stmt* s, int i) { return sqlite3_bind_text(s, i, "", 0, (void(*)(void*))-1); }
static int tsv_bind_text(sqlite3_stmt* s, int i, const char* p, int n) { return sqlite3_bind_text(s, i, p, n, (void(*)(void*))-1); }
static int tsv_bind_blob(sqlite3_stmt* s, int i, const void* p, int n) { return sqlite3_bind_blob(s, i, p, n, (void(*)(void*))-1); }
*/
import "C"

import (
	"strings"
	"sync"
	"unsafe"
)

// Available is true: this build links the system SQLite.
const Available = true

// DB is one open connection. Not safe for concurrent use, except Interrupt.
type DB struct {
	mu    sync.Mutex // guards h against Interrupt racing Close
	h     *C.sqlite3
	stmts map[*Stmt]struct{}
}

// Stmt is a prepared statement of a DB.
type Stmt struct {
	db *DB
	h  *C.sqlite3_stmt
}

func (db *DB) fail(rc C.int) error {
	return &Error{Code: codeName(int(rc)), Msg: C.GoString(C.sqlite3_errmsg(db.h))}
}

// Open opens the database file (":memory:" for a private one in memory). It
// never creates a missing file when readOnly. This library has URI filenames
// enabled, so a path starting with "file:" would be a URI (vfs=, immutable=1...);
// it is safe only because the caller (vm/db.go) passes the absolute path
// Host.resolvePath made, which never starts with "file:" (a relative "file:x"
// becomes <cwd>/file:x). Open does not rely on that: it refuses such a path.
func Open(path string, readOnly bool) (*DB, error) {
	flags := C.int(0x10000) // FULLMUTEX
	if readOnly {
		flags |= 1 // READONLY
	} else {
		flags |= 2 | 4 // READWRITE | CREATE
	}
	if strings.IndexByte(path, 0) >= 0 {
		return nil, misuse("the path holds a NUL byte")
	}
	if strings.HasPrefix(path, "file:") {
		return nil, misuse("a path may not start with file: (URI filenames are not accepted)")
	}
	cp := C.CString(path)
	defer C.free(unsafe.Pointer(cp))
	var h *C.sqlite3
	rc := C.sqlite3_open_v2(cp, &h, flags, nil)
	db := &DB{h: h, stmts: map[*Stmt]struct{}{}}
	if rc != 0 {
		err := error(&Error{Code: codeName(int(rc)), Msg: "unable to open database: " + C.GoString(C.sqlite3_errmsg(h))})
		if h != nil {
			C.sqlite3_close_v2(h)
		}
		return nil, err
	}
	if rc = C.tsv_lock_down(h); rc != 0 {
		err := db.fail(rc)
		C.sqlite3_close_v2(h)
		return nil, err
	}
	C.sqlite3_busy_timeout(h, 5000)
	return db, nil
}

// Interrupt aborts the statement running on another goroutine.
func (db *DB) Interrupt() {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.h != nil {
		C.sqlite3_interrupt(db.h)
	}
}

// Close finalizes the statements still open and closes the connection.
func (db *DB) Close() {
	for s := range db.stmts {
		s.Close()
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.h != nil {
		C.sqlite3_close_v2(db.h)
		db.h = nil
	}
}

func (db *DB) open() error {
	if db.h == nil {
		return misuse("the connection is closed")
	}
	return nil
}

// Prepare compiles one statement; use Exec for a script.
func (db *DB) Prepare(sql string) (*Stmt, error) {
	if err := db.open(); err != nil {
		return nil, err
	}
	if strings.IndexByte(sql, 0) >= 0 {
		return nil, misuse("the SQL text holds a NUL byte")
	}
	cs := C.CString(sql)
	defer C.free(unsafe.Pointer(cs))
	var h *C.sqlite3_stmt
	var tail *C.char
	if rc := C.sqlite3_prepare_v2(db.h, cs, -1, &h, &tail); rc != 0 {
		return nil, db.fail(rc)
	}
	if h == nil {
		return nil, misuse("the SQL text holds no statement")
	}
	// Whatever follows must be only blanks, semicolons and comments: SQLite
	// prepares such a tail to no statement at all.
	var extra *C.sqlite3_stmt
	var tail2 *C.char
	rc := C.sqlite3_prepare_v2(db.h, tail, -1, &extra, &tail2)
	if extra != nil {
		C.sqlite3_finalize(extra)
	}
	if rc != 0 || extra != nil {
		C.sqlite3_finalize(h)
		return nil, &Error{Code: "TDBC_MULTIPLE_STATEMENTS", Msg: "the SQL text holds more than one statement; exec, run and query take one (a fixed script, like a migration, goes through execScript, never built from input)"}
	}
	s := &Stmt{db: db, h: h}
	db.stmts[s] = struct{}{}
	return s, nil
}

// Exec runs every statement of a script, ignoring rows, and returns how many
// rows the script changed.
func (db *DB) Exec(sql string) (int64, error) {
	if err := db.open(); err != nil {
		return 0, err
	}
	if strings.IndexByte(sql, 0) >= 0 {
		return 0, misuse("the SQL text holds a NUL byte")
	}
	before := C.sqlite3_total_changes(db.h)
	cs := C.CString(sql)
	defer C.free(unsafe.Pointer(cs))
	for p := cs; ; {
		var h *C.sqlite3_stmt
		var tail *C.char
		if rc := C.sqlite3_prepare_v2(db.h, p, -1, &h, &tail); rc != 0 {
			return 0, db.fail(rc)
		}
		if h != nil {
			var rc C.int
			for rc = C.sqlite3_step(h); rc == 100; rc = C.sqlite3_step(h) {
			}
			if rc != 101 {
				err := db.fail(rc)
				C.sqlite3_finalize(h)
				return 0, err
			}
			C.sqlite3_finalize(h)
		}
		if *tail == 0 {
			break
		}
		p = tail
	}
	return int64(C.sqlite3_total_changes(db.h) - before), nil
}

// Close finalizes the statement; it is safe to call twice.
func (s *Stmt) Close() {
	if s.h != nil {
		C.sqlite3_finalize(s.h)
		s.h = nil
		delete(s.db.stmts, s)
	}
}

// bind binds one cell at parameter index i (1-based).
func (s *Stmt) bind(i C.int, c Cell) C.int {
	switch c.Kind {
	case Int:
		return C.sqlite3_bind_int64(s.h, i, C.longlong(c.I))
	case Float:
		return C.sqlite3_bind_double(s.h, i, C.double(c.F))
	case Text:
		if c.S == "" {
			return C.tsv_bind_empty(s.h, i)
		}
		p := C.CString(c.S)
		defer C.free(unsafe.Pointer(p))
		return C.tsv_bind_text(s.h, i, p, C.int(len(c.S)))
	case Blob:
		if len(c.B) == 0 {
			return C.sqlite3_bind_zeroblob(s.h, i, 0)
		}
		return C.tsv_bind_blob(s.h, i, unsafe.Pointer(&c.B[0]), C.int(len(c.B)))
	}
	return C.sqlite3_bind_null(s.h, i)
}

// index finds the parameter a name stands for: as written, or with one of the
// prefixes SQLite allows when it was written bare.
func (s *Stmt) index(name string) C.int {
	try := []string{name}
	if name != "" && !strings.ContainsRune(":@$?", rune(name[0])) {
		try = append(try, ":"+name, "@"+name, "$"+name)
	}
	for _, n := range try {
		cn := C.CString(n)
		i := C.sqlite3_bind_parameter_index(s.h, cn)
		C.free(unsafe.Pointer(cn))
		if i > 0 {
			return i
		}
	}
	return 0
}

// Run binds params (by position, or by names[i] when names is not nil), runs
// the statement to its end and returns every row.
func (s *Stmt) Run(params []Cell, names []string) (*Result, error) {
	if s.h == nil {
		return nil, misuse("the statement is closed")
	}
	db := s.db
	C.sqlite3_reset(s.h)
	C.sqlite3_clear_bindings(s.h)
	defer C.sqlite3_reset(s.h) // releases the locks of a statement that stopped early
	if names == nil {
		if n := int(C.sqlite3_bind_parameter_count(s.h)); n != len(params) {
			return nil, &Error{Code: "SQLITE_RANGE", Msg: plural(n, "parameter") + " expected, " + plural(len(params), "value") + " given"}
		}
	}
	for i, c := range params {
		idx := C.int(i + 1)
		if names != nil {
			if idx = s.index(names[i]); idx == 0 {
				return nil, &Error{Code: "SQLITE_RANGE", Msg: "no parameter named " + names[i] + " in the statement"}
			}
		}
		if rc := s.bind(idx, c); rc != 0 {
			return nil, db.fail(rc)
		}
	}
	res := &Result{}
	before := C.sqlite3_total_changes(db.h)
	ncol := int(C.sqlite3_column_count(s.h))
	for i := 0; i < ncol; i++ {
		res.Columns = append(res.Columns, C.GoString(C.sqlite3_column_name(s.h, C.int(i))))
	}
	for {
		rc := C.sqlite3_step(s.h)
		if rc == 101 {
			break
		}
		if rc != 100 {
			return nil, db.fail(rc)
		}
		row := make([]Cell, ncol)
		for i := range row {
			row[i] = s.cell(C.int(i))
		}
		res.Rows = append(res.Rows, row)
	}
	// The delta, not sqlite3_changes(): that one keeps the count of the last
	// write after a DDL statement or a pragma.
	res.Changes = int64(C.sqlite3_total_changes(db.h) - before)
	res.LastID = int64(C.sqlite3_last_insert_rowid(db.h))
	return res, nil
}

func plural(n int, w string) string {
	if n == 1 {
		return "1 " + w
	}
	return itoa(n) + " " + w + "s"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// cell reads column i of the current row.
func (s *Stmt) cell(i C.int) Cell {
	switch C.sqlite3_column_type(s.h, i) {
	case 1:
		return Cell{Kind: Int, I: int64(C.sqlite3_column_int64(s.h, i))}
	case 2:
		return Cell{Kind: Float, F: float64(C.sqlite3_column_double(s.h, i))}
	case 3:
		p := C.sqlite3_column_text(s.h, i)
		return Cell{Kind: Text, S: C.GoStringN((*C.char)(unsafe.Pointer(p)), C.sqlite3_column_bytes(s.h, i))}
	case 4:
		n := C.sqlite3_column_bytes(s.h, i)
		if n == 0 {
			return Cell{Kind: Blob, B: []byte{}}
		}
		return Cell{Kind: Blob, B: C.GoBytes(C.sqlite3_column_blob(s.h, i), n)}
	}
	return Cell{}
}

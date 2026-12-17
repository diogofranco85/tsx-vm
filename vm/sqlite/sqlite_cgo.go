//go:build cgo && !nosqlite

package sqlite

// ponytail: this machine has libsqlite3.so.0 but no sqlite3.h and no
// libsqlite3.so symlink (both come with libsqlite3-dev), and Go's cgo flag
// allowlist rejects `-l:libsqlite3.so.0`. So nothing links SQLite: the
// preamble declares the few prototypes it uses as function pointers, and
// tsv_load resolves them with dlopen/dlsym on first use. A missing library
// becomes an error at connect, not a binary that will not start. The ABI of
// these functions has been stable since SQLite 3.x. Ceiling: Linux and macOS
// library names only; add a name to LIBNAMES for another platform.

/*
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <stdlib.h>
#include <strings.h>

#ifdef __APPLE__
#define LIBNAMES "libsqlite3.dylib",
#else
#define LIBNAMES "libsqlite3.so.0", "libsqlite3.so",
#endif

typedef struct sqlite3 sqlite3;
typedef struct sqlite3_stmt sqlite3_stmt;

static int (*p_sqlite3_open_v2)(const char*, sqlite3**, int, const char*);
static int (*p_sqlite3_close_v2)(sqlite3*);
static int (*p_sqlite3_busy_timeout)(sqlite3*, int);
static int (*p_sqlite3_limit)(sqlite3*, int, int);
static int (*p_sqlite3_prepare_v2)(sqlite3*, const char*, int, sqlite3_stmt**, const char**);
static int (*p_sqlite3_step)(sqlite3_stmt*);
static int (*p_sqlite3_reset)(sqlite3_stmt*);
static int (*p_sqlite3_clear_bindings)(sqlite3_stmt*);
static int (*p_sqlite3_finalize)(sqlite3_stmt*);
static int (*p_sqlite3_stmt_readonly)(sqlite3_stmt*);
static int (*p_sqlite3_bind_parameter_count)(sqlite3_stmt*);
static int (*p_sqlite3_bind_parameter_index)(sqlite3_stmt*, const char*);
static int (*p_sqlite3_bind_null)(sqlite3_stmt*, int);
static int (*p_sqlite3_bind_int64)(sqlite3_stmt*, int, long long);
static int (*p_sqlite3_bind_double)(sqlite3_stmt*, int, double);
static int (*p_sqlite3_bind_text)(sqlite3_stmt*, int, const char*, int, void(*)(void*));
static int (*p_sqlite3_bind_blob)(sqlite3_stmt*, int, const void*, int, void(*)(void*));
static int (*p_sqlite3_bind_zeroblob)(sqlite3_stmt*, int, int);
static int (*p_sqlite3_column_count)(sqlite3_stmt*);
static const char* (*p_sqlite3_column_name)(sqlite3_stmt*, int);
static int (*p_sqlite3_column_type)(sqlite3_stmt*, int);
static long long (*p_sqlite3_column_int64)(sqlite3_stmt*, int);
static double (*p_sqlite3_column_double)(sqlite3_stmt*, int);
static const unsigned char* (*p_sqlite3_column_text)(sqlite3_stmt*, int);
static const void* (*p_sqlite3_column_blob)(sqlite3_stmt*, int);
static int (*p_sqlite3_column_bytes)(sqlite3_stmt*, int);
static int (*p_sqlite3_errcode)(sqlite3*);
static int (*p_sqlite3_extended_errcode)(sqlite3*);
static const char* (*p_sqlite3_column_decltype)(sqlite3_stmt*, int);
static int (*p_sqlite3_libversion_number)(void);
static const char* (*p_sqlite3_errmsg)(sqlite3*);
static long long (*p_sqlite3_last_insert_rowid)(sqlite3*);
static int (*p_sqlite3_changes)(sqlite3*);
static int (*p_sqlite3_total_changes)(sqlite3*);
static void (*p_sqlite3_interrupt)(sqlite3*);
static int (*p_sqlite3_set_authorizer)(sqlite3*, int (*)(void*, int, const char*, const char*, const char*, const char*), void*);
static int (*p_sqlite3_db_config)(sqlite3*, int, ...);
static long long (*p_sqlite3_hard_heap_limit64)(long long); // optional: since SQLite 3.31
static int sqlite3_open_v2(const char* a0, sqlite3** a1, int a2, const char* a3) { return p_sqlite3_open_v2(a0, a1, a2, a3); }
static int sqlite3_close_v2(sqlite3* a0) { return p_sqlite3_close_v2(a0); }
static int sqlite3_busy_timeout(sqlite3* a0, int a1) { return p_sqlite3_busy_timeout(a0, a1); }
static int sqlite3_limit(sqlite3* a0, int a1, int a2) { return p_sqlite3_limit(a0, a1, a2); }
static int sqlite3_prepare_v2(sqlite3* a0, const char* a1, int a2, sqlite3_stmt** a3, const char** a4) { return p_sqlite3_prepare_v2(a0, a1, a2, a3, a4); }
static int sqlite3_step(sqlite3_stmt* a0) { return p_sqlite3_step(a0); }
static int sqlite3_reset(sqlite3_stmt* a0) { return p_sqlite3_reset(a0); }
static int sqlite3_clear_bindings(sqlite3_stmt* a0) { return p_sqlite3_clear_bindings(a0); }
static int sqlite3_finalize(sqlite3_stmt* a0) { return p_sqlite3_finalize(a0); }
static int sqlite3_stmt_readonly(sqlite3_stmt* a0) { return p_sqlite3_stmt_readonly(a0); }
static int sqlite3_bind_parameter_count(sqlite3_stmt* a0) { return p_sqlite3_bind_parameter_count(a0); }
static int sqlite3_bind_parameter_index(sqlite3_stmt* a0, const char* a1) { return p_sqlite3_bind_parameter_index(a0, a1); }
static int sqlite3_bind_null(sqlite3_stmt* a0, int a1) { return p_sqlite3_bind_null(a0, a1); }
static int sqlite3_bind_int64(sqlite3_stmt* a0, int a1, long long a2) { return p_sqlite3_bind_int64(a0, a1, a2); }
static int sqlite3_bind_double(sqlite3_stmt* a0, int a1, double a2) { return p_sqlite3_bind_double(a0, a1, a2); }
static int sqlite3_bind_text(sqlite3_stmt* a0, int a1, const char* a2, int a3, void(*a4)(void*)) { return p_sqlite3_bind_text(a0, a1, a2, a3, a4); }
static int sqlite3_bind_blob(sqlite3_stmt* a0, int a1, const void* a2, int a3, void(*a4)(void*)) { return p_sqlite3_bind_blob(a0, a1, a2, a3, a4); }
static int sqlite3_bind_zeroblob(sqlite3_stmt* a0, int a1, int a2) { return p_sqlite3_bind_zeroblob(a0, a1, a2); }
static int sqlite3_column_count(sqlite3_stmt* a0) { return p_sqlite3_column_count(a0); }
static const char* sqlite3_column_name(sqlite3_stmt* a0, int a1) { return p_sqlite3_column_name(a0, a1); }
static int sqlite3_column_type(sqlite3_stmt* a0, int a1) { return p_sqlite3_column_type(a0, a1); }
static long long sqlite3_column_int64(sqlite3_stmt* a0, int a1) { return p_sqlite3_column_int64(a0, a1); }
static double sqlite3_column_double(sqlite3_stmt* a0, int a1) { return p_sqlite3_column_double(a0, a1); }
static const unsigned char* sqlite3_column_text(sqlite3_stmt* a0, int a1) { return p_sqlite3_column_text(a0, a1); }
static const void* sqlite3_column_blob(sqlite3_stmt* a0, int a1) { return p_sqlite3_column_blob(a0, a1); }
static int sqlite3_column_bytes(sqlite3_stmt* a0, int a1) { return p_sqlite3_column_bytes(a0, a1); }
static int sqlite3_errcode(sqlite3* a0) { return p_sqlite3_errcode(a0); }
static int sqlite3_extended_errcode(sqlite3* a0) { return p_sqlite3_extended_errcode(a0); }
static const char* sqlite3_column_decltype(sqlite3_stmt* a0, int a1) { return p_sqlite3_column_decltype(a0, a1); }
static int tsv_libversion(void) { return p_sqlite3_libversion_number(); }
static const char* sqlite3_errmsg(sqlite3* a0) { return p_sqlite3_errmsg(a0); }
static long long sqlite3_last_insert_rowid(sqlite3* a0) { return p_sqlite3_last_insert_rowid(a0); }
static int sqlite3_changes(sqlite3* a0) { return p_sqlite3_changes(a0); }
static int sqlite3_total_changes(sqlite3* a0) { return p_sqlite3_total_changes(a0); }
static void sqlite3_interrupt(sqlite3* a0) { return p_sqlite3_interrupt(a0); }
static int sqlite3_set_authorizer(sqlite3* a0, int (*a1)(void*, int, const char*, const char*, const char*, const char*), void* a2) { return p_sqlite3_set_authorizer(a0, a1, a2); }
static long long tsv_hard_heap_limit(long long n) { return p_sqlite3_hard_heap_limit64 ? p_sqlite3_hard_heap_limit64(n) : -1; }
static int tsv_db_config(sqlite3* db, int op, int v, int* r) { return p_sqlite3_db_config(db, op, v, r); }

// tsv_load opens the system SQLite and resolves every symbol above. It returns
// 0 on success, 1 when no library file opens and 2 when a symbol is missing
// (tsv_missing names it). The binary never links SQLite, so a machine without
// it still starts and TDBC reports the error on connect.
static const char* tsv_missing_name = "";
static const char* tsv_missing(void) { return tsv_missing_name; }
static int tsv_load(void) {
	static const char* const names[] = { LIBNAMES 0 };
	void* h = 0;
	for (int i = 0; names[i] && !h; i++) h = dlopen(names[i], RTLD_NOW | RTLD_LOCAL);
	if (!h) return 1;
#define TSV_SYM(n) if (!(p_##n = (typeof(p_##n))dlsym(h, #n))) { tsv_missing_name = #n; return 2; }
	TSV_SYM(sqlite3_open_v2);
	TSV_SYM(sqlite3_close_v2);
	TSV_SYM(sqlite3_busy_timeout);
	TSV_SYM(sqlite3_limit);
	TSV_SYM(sqlite3_prepare_v2);
	TSV_SYM(sqlite3_step);
	TSV_SYM(sqlite3_reset);
	TSV_SYM(sqlite3_clear_bindings);
	TSV_SYM(sqlite3_finalize);
	TSV_SYM(sqlite3_stmt_readonly);
	TSV_SYM(sqlite3_bind_parameter_count);
	TSV_SYM(sqlite3_bind_parameter_index);
	TSV_SYM(sqlite3_bind_null);
	TSV_SYM(sqlite3_bind_int64);
	TSV_SYM(sqlite3_bind_double);
	TSV_SYM(sqlite3_bind_text);
	TSV_SYM(sqlite3_bind_blob);
	TSV_SYM(sqlite3_bind_zeroblob);
	TSV_SYM(sqlite3_column_count);
	TSV_SYM(sqlite3_column_name);
	TSV_SYM(sqlite3_column_type);
	TSV_SYM(sqlite3_column_int64);
	TSV_SYM(sqlite3_column_double);
	TSV_SYM(sqlite3_column_text);
	TSV_SYM(sqlite3_column_blob);
	TSV_SYM(sqlite3_column_bytes);
	TSV_SYM(sqlite3_errcode);
	TSV_SYM(sqlite3_extended_errcode);
	TSV_SYM(sqlite3_column_decltype);
	TSV_SYM(sqlite3_libversion_number);
	TSV_SYM(sqlite3_errmsg);
	TSV_SYM(sqlite3_last_insert_rowid);
	TSV_SYM(sqlite3_changes);
	TSV_SYM(sqlite3_total_changes);
	TSV_SYM(sqlite3_interrupt);
	TSV_SYM(sqlite3_set_authorizer);
	TSV_SYM(sqlite3_db_config);
#undef TSV_SYM
	p_sqlite3_hard_heap_limit64 = (typeof(p_sqlite3_hard_heap_limit64))dlsym(h, "sqlite3_hard_heap_limit64");
	return 0;
}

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
	sqlite3_limit(db, 0, 1000000000); // SQLITE_LIMIT_LENGTH: no string, blob or row over 1e9 bytes
	tsv_db_config(db, 1005, 0, &r); // SQLITE_DBCONFIG_ENABLE_LOAD_EXTENSION off
	tsv_db_config(db, 1004, 0, &r); // SQLITE_DBCONFIG_ENABLE_FTS3_TOKENIZER off
	tsv_db_config(db, 1010, 1, &r); // SQLITE_DBCONFIG_DEFENSIVE: no writable_schema, no raw writes
	return sqlite3_set_authorizer(db, tsv_auth, 0);
}
static int tsv_bind_empty(sqlite3_stmt* s, int i) { return sqlite3_bind_text(s, i, "", 0, (void(*)(void*))-1); }
static int tsv_bind_text(sqlite3_stmt* s, int i, const char* p, int n) { return sqlite3_bind_text(s, i, p, n, (void(*)(void*))-1); }
static int tsv_bind_blob(sqlite3_stmt* s, int i, const void* p, int n) { return sqlite3_bind_blob(s, i, p, n, (void(*)(void*))-1); }
*/
import "C"

import (
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// maxBindLen is the largest string or blob a parameter may be: SQLITE_LIMIT_LENGTH
// (see tsv_lock_down) and, below it, the C int the length is passed as.
var maxBindLen = 1_000_000_000 // a variable so a test can lower it

// SetHeapLimit sets SQLite's process-wide hard heap limit (bytes; it only ever
// lowers an existing one), so a statement cannot take more memory than the
// run's --max-memory. A SQLite older than 3.31 has no such limit: ignored.
func SetHeapLimit(n int64) {
	if n > 0 && load() == nil {
		C.tsv_hard_heap_limit(C.longlong(n))
	}
}

var (
	loadOnce sync.Once
	loadErr  error
)

// load resolves the system SQLite once; the error says what was missing.
func load() error {
	loadOnce.Do(func() {
		switch C.tsv_load() {
		case 1:
			loadErr = &Error{Code: "TDBC_NO_DRIVER", Msg: "sqlite driver unavailable: libsqlite3.so.0 not found (install the system SQLite library, e.g. libsqlite3-0)"}
		case 2:
			loadErr = &Error{Code: "TDBC_NO_DRIVER", Msg: "sqlite driver unavailable: the system SQLite lacks " + C.GoString(C.tsv_missing())}
		}
	})
	return loadErr
}

// Available reports whether the system SQLite loaded: false in a build without
// the driver (stub) or on a machine without the library.
func Available() bool { return load() == nil }

// DB is one open connection. Not safe for concurrent use, except Interrupt.
type DB struct {
	mu      sync.Mutex // guards h and gen against Interrupt racing Close
	h       *C.sqlite3
	stmts   map[*Stmt]struct{}
	timeout time.Duration // per-statement limit, 0 for none
	gen     uint64        // which statement the timer may interrupt
	roTx    bool          // inside a read-only transaction (SetReadOnlyTx): only read-only statements run
}

// VersionNumber is the system SQLite's version as MAJOR*1000000+MINOR*1000+PATCH
// (3035000 is 3.35.0, the first with RETURNING); 0 when it did not load.
func VersionNumber() int {
	if load() != nil {
		return 0
	}
	return int(C.tsv_libversion())
}

// SetReadOnlyTx turns the read-only transaction mode on or off: with it on,
// PRAGMA query_only is ON and a statement that is not read-only
// (sqlite3_stmt_readonly) is refused before it runs, so SQL that switches the
// pragma off does not get a write through. Call it on the connection's
// goroutine, right after BEGIN and after COMMIT or ROLLBACK.
func (db *DB) SetReadOnlyTx(on bool) error {
	db.roTx = false
	v := "OFF"
	if on {
		v = "ON"
	}
	if _, err := db.Exec("PRAGMA query_only = " + v); err != nil {
		return err
	}
	db.roTx = on
	return nil
}

func roErr() error {
	return &Error{Code: "SQLITE_READONLY", Ext: 8, Msg: "attempt to write in a read-only transaction"}
}

// SetTimeout bounds every statement run on db: past d it is interrupted and
// fails with TDBC_TIMEOUT (a hostile WITH RECURSIVE would otherwise spin for
// ever). 0 lifts the bound.
func (db *DB) SetTimeout(d time.Duration) { db.timeout = d }

// guard arms the statement timeout; the returned func disarms it and reports
// whether the timer fired. A late timer cannot hit the next statement: it
// only interrupts the generation it was armed for.
func (db *DB) guard() func() bool { return db.guardFor(db.timeout) }

// guardFor is guard with an explicit limit (the call's timeoutMs, already
// reconciled with the connection's statementTimeout by the caller).
func (db *DB) guardFor(limit time.Duration) func() bool {
	if limit <= 0 {
		return func() bool { return false }
	}
	db.mu.Lock()
	db.gen++
	gen := db.gen
	db.mu.Unlock()
	fired := false
	t := time.AfterFunc(limit, func() {
		db.mu.Lock()
		defer db.mu.Unlock()
		if db.gen == gen && db.h != nil {
			fired = true
			C.sqlite3_interrupt(db.h)
		}
	})
	return func() bool {
		t.Stop()
		db.mu.Lock()
		defer db.mu.Unlock()
		db.gen++
		return fired
	}
}

func (db *DB) timeoutErr() error { return db.timeoutErrFor(db.timeout) }

func (db *DB) timeoutErrFor(limit time.Duration) error {
	what := "statementTimeout"
	if limit != db.timeout {
		what = "timeoutMs"
	}
	return &Error{Code: "TDBC_TIMEOUT", Msg: "the statement ran longer than " + what + " (" + limit.String() + ") and was interrupted"}
}

// Stmt is a prepared statement of a DB.
type Stmt struct {
	db     *DB
	h      *C.sqlite3_stmt
	active bool // a cursor is open (OpenCursor)
}

func (db *DB) fail(rc C.int) error {
	ext := int(rc)
	if int(rc)&0xff != 101 && db.h != nil {
		if e := int(C.sqlite3_extended_errcode(db.h)); e&0xff == int(rc)&0xff {
			ext = e
		}
	}
	return &Error{Code: codeName(int(rc)), Ext: ext, Msg: C.GoString(C.sqlite3_errmsg(db.h))}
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
	if err := load(); err != nil {
		return nil, err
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
		return nil, syntaxKind(db.fail(rc))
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
	disarm := db.guard()
	timedOut := func(err error) error {
		if disarm() {
			return db.timeoutErr()
		}
		return err
	}
	for p := cs; ; {
		var h *C.sqlite3_stmt
		var tail *C.char
		if rc := C.sqlite3_prepare_v2(db.h, p, -1, &h, &tail); rc != 0 {
			return 0, timedOut(syntaxKind(db.fail(rc)))
		}
		if h != nil {
			if db.roTx && C.sqlite3_stmt_readonly(h) == 0 {
				C.sqlite3_finalize(h)
				return 0, roErr()
			}
			var rc C.int
			for rc = C.sqlite3_step(h); rc == 100; rc = C.sqlite3_step(h) {
			}
			if rc != 101 {
				err := db.fail(rc)
				C.sqlite3_finalize(h)
				return 0, timedOut(err)
			}
			C.sqlite3_finalize(h)
		}
		if *tail == 0 {
			break
		}
		p = tail
	}
	disarm()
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
		if len(c.S) > maxBindLen {
			return 18 // SQLITE_TOOBIG; the length would not fit the C int
		}
		if c.S == "" {
			return C.tsv_bind_empty(s.h, i)
		}
		p := C.CString(c.S)
		defer C.free(unsafe.Pointer(p))
		return C.tsv_bind_text(s.h, i, p, C.int(len(c.S)))
	case Blob:
		if len(c.B) > maxBindLen {
			return 18
		}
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
// the statement to its end and returns every row. maxBytes (0 for none) bounds
// the estimated size of the rows (RowBytes): the loop stops with a
// TDBC_TOO_LARGE error before building more, so a huge result never exists.
func (s *Stmt) Run(params []Cell, names []string, maxBytes int) (*Result, error) {
	return s.RunLimit(params, names, maxBytes, 0)
}

// RunLimit is Run with a time limit of its own (the call's timeoutMs; 0 for
// none). The connection's statementTimeout still applies: the shorter of the
// two wins, so a call cannot lift the bound the connection was opened with.
func (s *Stmt) RunLimit(params []Cell, names []string, maxBytes int, call time.Duration) (*Result, error) {
	if s.h == nil {
		return nil, misuse("the statement is closed")
	}
	if s.active {
		return nil, busyErr()
	}
	defer C.sqlite3_reset(s.h) // releases the locks of a statement that stopped early
	if err := s.start(params, names); err != nil {
		return nil, err
	}
	db := s.db
	limit := s.limit(call)
	res, decl := s.header()
	before := C.sqlite3_total_changes(db.h)
	disarm := db.guardFor(limit)
	defer disarm()
	if _, err := s.collect(res, 0, maxBytes); err != nil {
		return nil, s.timedOut(err, disarm(), limit)
	}
	s.finish(res, decl, before)
	return res, nil
}

func busyErr() error {
	return &Error{Code: "TDBC_BUSY", Msg: "the statement has an open cursor; close the cursor first"}
}

// limit is the time bound of one call: the shorter of the connection's
// statementTimeout and the call's own.
func (s *Stmt) limit(call time.Duration) time.Duration {
	limit := s.db.timeout
	if call > 0 && (limit <= 0 || call < limit) {
		limit = call
	}
	return limit
}

// timedOut turns the interrupt a fired timer caused into the timeout error.
func (s *Stmt) timedOut(err error, fired bool, limit time.Duration) error {
	if e, ok := err.(*Error); ok && fired && e.Code == "SQLITE_INTERRUPT" {
		return s.db.timeoutErrFor(limit)
	}
	return err
}

// start readies the statement: read-only check, reset, binding.
func (s *Stmt) start(params []Cell, names []string) error {
	db := s.db
	if db.roTx && C.sqlite3_stmt_readonly(s.h) == 0 {
		return roErr()
	}
	C.sqlite3_reset(s.h)
	C.sqlite3_clear_bindings(s.h)
	if names == nil {
		if n := int(C.sqlite3_bind_parameter_count(s.h)); n != len(params) {
			return &Error{Code: "SQLITE_RANGE", Msg: plural(n, "parameter") + " expected, " + plural(len(params), "value") + " given"}
		}
	}
	for i, c := range params {
		idx := C.int(i + 1)
		if names != nil {
			if idx = s.index(names[i]); idx == 0 {
				return &Error{Code: "SQLITE_RANGE", Msg: "no parameter named " + names[i] + " in the statement"}
			}
		}
		if rc := s.bind(idx, c); rc != 0 {
			if rc == 18 {
				return &Error{Code: "SQLITE_TOOBIG", Msg: "a string or blob parameter is larger than " + strconv.Itoa(maxBindLen) + " bytes"}
			}
			return db.fail(rc)
		}
	}
	return nil
}

// header is a Result with the column names, and the declared types.
func (s *Stmt) header() (*Result, []string) {
	res := &Result{}
	ncol := int(C.sqlite3_column_count(s.h))
	decl := make([]string, ncol)
	for i := 0; i < ncol; i++ {
		res.Columns = append(res.Columns, C.GoString(C.sqlite3_column_name(s.h, C.int(i))))
		if d := C.sqlite3_column_decltype(s.h, C.int(i)); d != nil {
			decl[i] = C.GoString(d)
		}
	}
	return res, decl
}

func (s *Stmt) finish(res *Result, decl []string, before C.int) {
	res.ColTypes = columnTypes(decl, res.Rows)
	// The delta, not sqlite3_changes(): that one keeps the count of the last
	// write after a DDL statement or a pragma.
	res.Changes = int64(C.sqlite3_total_changes(s.db.h) - before)
	res.LastID = int64(C.sqlite3_last_insert_rowid(s.db.h))
}

// collect steps the statement into res.Rows: up to max rows (0: to the end),
// and reports whether it reached the end. maxBytes bounds this call's rows.
func (s *Stmt) collect(res *Result, max, maxBytes int) (bool, error) {
	ncol := len(res.Columns)
	size := 64
	for max <= 0 || len(res.Rows) < max {
		rc := C.sqlite3_step(s.h)
		if rc == 101 {
			return true, nil
		}
		if rc != 100 {
			return false, s.db.fail(rc)
		}
		row := make([]Cell, ncol)
		size += 32 * ncol
		if maxBytes > 0 && size > maxBytes {
			return false, TooLarge(maxBytes)
		}
		for i := range row {
			room := -1 // no bound
			if maxBytes > 0 {
				room = maxBytes - size
			}
			c, err := s.cell(C.int(i), room, maxBytes)
			if err != nil {
				return false, err
			}
			row[i] = c
			size += len(c.S) + len(c.B)
		}
		res.Rows = append(res.Rows, row)
	}
	return false, nil
}

// OpenCursor binds the statement and leaves it ready to be read by Fetch, in
// blocks, until the end or CloseCursor. The statement is busy meanwhile: Run
// and another OpenCursor fail with TDBC_BUSY (other statements of the
// connection are not held back; SQLite interleaves them).
func (s *Stmt) OpenCursor(params []Cell, names []string) error {
	if s.h == nil {
		return misuse("the statement is closed")
	}
	if s.active {
		return busyErr()
	}
	if err := s.start(params, names); err != nil {
		C.sqlite3_reset(s.h)
		return err
	}
	s.active = true
	return nil
}

// Fetch reads up to n rows of the open cursor (maxBytes bounds this block, call
// is its time limit). The cursor closes itself at the end of the rows and on
// any error; a block with fewer than n rows is the last.
func (s *Stmt) Fetch(n, maxBytes int, call time.Duration) (*Result, error) {
	if s.h == nil {
		return nil, misuse("the statement is closed")
	}
	if !s.active {
		return nil, &Error{Code: "TDBC_CLOSED", Msg: "the cursor is closed"}
	}
	if n < 1 {
		n = 1
	}
	db := s.db
	limit := s.limit(call)
	res, decl := s.header()
	before := C.sqlite3_total_changes(db.h)
	disarm := db.guardFor(limit)
	defer disarm()
	done, err := s.collect(res, n, maxBytes)
	if err != nil {
		s.CloseCursor()
		return nil, s.timedOut(err, disarm(), limit)
	}
	if done {
		s.CloseCursor()
	}
	s.finish(res, decl, before)
	return res, nil
}

// CloseCursor ends the cursor and releases its locks; safe to call twice.
func (s *Stmt) CloseCursor() {
	if s.h != nil && s.active {
		C.sqlite3_reset(s.h)
	}
	s.active = false
}

func plural(n int, w string) string {
	if n == 1 {
		return "1 " + w
	}
	return strconv.Itoa(n) + " " + w + "s"
}

// cell reads column i of the current row. room is how many bytes of text or
// blob the result may still take (-1 for any amount): the size is asked of
// SQLite before anything is copied, so one huge cell never becomes a Go value.
func (s *Stmt) cell(i C.int, room, maxBytes int) (Cell, error) {
	switch C.sqlite3_column_type(s.h, i) {
	case 1:
		return Cell{Kind: Int, I: int64(C.sqlite3_column_int64(s.h, i))}, nil
	case 2:
		return Cell{Kind: Float, F: float64(C.sqlite3_column_double(s.h, i))}, nil
	case 3:
		if room >= 0 && int(C.sqlite3_column_bytes(s.h, i)) > room {
			return Cell{}, TooLarge(maxBytes)
		}
		p := C.sqlite3_column_text(s.h, i)
		n := C.sqlite3_column_bytes(s.h, i)
		if p == nil { // SQLITE_NOMEM: a NULL for a non-NULL value
			return Cell{}, &Error{Code: "SQLITE_NOMEM", Msg: "out of memory reading a text value"}
		}
		if room >= 0 && int(n) > room {
			return Cell{}, TooLarge(maxBytes)
		}
		return Cell{Kind: Text, S: C.GoStringN((*C.char)(unsafe.Pointer(p)), n)}, nil
	case 4:
		if room >= 0 && int(C.sqlite3_column_bytes(s.h, i)) > room {
			return Cell{}, TooLarge(maxBytes)
		}
		p := C.sqlite3_column_blob(s.h, i)
		n := C.sqlite3_column_bytes(s.h, i)
		if n == 0 {
			return Cell{Kind: Blob, B: []byte{}}, nil
		}
		if p == nil {
			return Cell{}, &Error{Code: "SQLITE_NOMEM", Msg: "out of memory reading a blob value"}
		}
		if room >= 0 && int(n) > room {
			return Cell{}, TooLarge(maxBytes)
		}
		return Cell{Kind: Blob, B: C.GoBytes(p, n)}, nil
	}
	return Cell{}, nil
}

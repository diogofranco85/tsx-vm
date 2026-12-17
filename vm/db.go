package vm

import (
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/diogofranco85/tsx-vm/vm/sqlite"
)

// TDBC natives (spec/tdbc.md): the SQLite driver's side. The driver-agnostic
// layer is TSX-VM (stdlib/modules/tdbc_core.tsv); the natives below are only
// what stdlib/modules/tdbc_sqlite.tsv needs.
//
// Threads: a SQLite connection is not safe for concurrent use, so each one
// owns a goroutine that runs its jobs in the order they were queued. A job
// sees only Go values (copies of the parameters, plain results); the VM heap
// is touched on the scheduler's turn, in the completion the job hands back.
// Handles (connections, statements, result sets) are numbers into the tables
// of dbState, which only the scheduler's thread reads and writes.

// dbConn is an open connection and its job queue.
type dbConn struct {
	db      *sqlite.DB // set by the open job; read by Interrupt under mu
	mu      sync.Mutex
	queue   []func()
	wake    chan struct{}
	closing bool
	done    chan struct{}
	owner   Value
	// maxResult bounds the bytes of one result (0: no bound).
	maxResult int
	// running is the cancel token of the statement the goroutine is running
	// (0: none); canceled holds tokens whose job had not started when
	// interrupt was called. Both under mu.
	running  int
	canceled map[int]struct{}
}

// begin marks the job with token as running; false when it was canceled
// while it waited in the queue.
func (c *dbConn) begin(token int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.canceled[token]; ok && token != 0 {
		delete(c.canceled, token)
		return false
	}
	c.running = token
	return true
}

func (c *dbConn) end() {
	c.mu.Lock()
	c.running = 0
	c.mu.Unlock()
}

// interrupt aborts the statement with token: sqlite3_interrupt when it is the
// one running (never another statement's), else it will not start. Safe from
// the scheduler's thread: it only takes mu, which the goroutine holds briefly.
func (c *dbConn) interrupt(token int) {
	if token == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running == token {
		if c.db != nil {
			c.db.Interrupt()
		}
		return
	}
	if len(c.canceled) < 1024 {
		c.canceled[token] = struct{}{}
	}
}

type dbStmt struct {
	conn *dbConn
	st   *sqlite.Stmt
}

type dbState struct {
	next    int
	conns   map[int]*dbConn
	stmts   map[int]*dbStmt
	results map[int]*sqlite.Result
}

func newDBState() *dbState {
	return &dbState{conns: map[int]*dbConn{}, stmts: map[int]*dbStmt{}, results: map[int]*sqlite.Result{}}
}

func (s *dbState) id() int { s.next++; return s.next }

// roots visits the TSX Connection of every open handle: it stays alive until
// the program closes it.
func (s *dbState) roots(visit func(Value)) {
	for _, c := range s.conns {
		visit(c.owner)
	}
}

// startConn makes the connection and its goroutine at once, on the
// scheduler's turn, so the program's end always finds it and joins it; opening
// the file is the first job.
func startConn() *dbConn {
	c := &dbConn{wake: make(chan struct{}, 1), done: make(chan struct{}), canceled: map[int]struct{}{}}
	go c.loop()
	return c
}

func (c *dbConn) setDB(db *sqlite.DB) {
	c.mu.Lock()
	c.db = db
	c.mu.Unlock()
}

// closeDB runs on the connection's goroutine.
func (c *dbConn) exec(sql string) (int64, error) {
	if c.db == nil {
		return 0, sqlite.ErrClosed
	}
	return c.db.Exec(sql)
}

func (c *dbConn) closeDB() {
	if c.db != nil {
		c.db.Close()
	}
}

func (c *dbConn) loop() {
	defer close(c.done)
	for {
		c.mu.Lock()
		if len(c.queue) == 0 {
			if c.closing {
				c.mu.Unlock()
				return
			}
			c.mu.Unlock()
			<-c.wake
			continue
		}
		job := c.queue[0]
		c.queue[0] = nil
		c.queue = c.queue[1:]
		c.mu.Unlock()
		runJob(job)
	}
}

// runJob runs one job of the connection's goroutine. Jobs that answer a
// promise are guarded by doneFn.guard; this is the last line for the ones
// that do not (closing), so no panic ends the process.
func runJob(job func()) {
	defer func() { _ = recover() }()
	job()
}

// submit queues a job; it never blocks the scheduler.
func (c *dbConn) submit(job func()) {
	c.mu.Lock()
	c.queue = append(c.queue, job)
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// abort drops the jobs not yet started: the program is ending, nobody awaits them.
func (c *dbConn) abort() {
	c.mu.Lock()
	c.queue = nil
	c.mu.Unlock()
}

// shut closes the connection after the queued jobs and ends the goroutine.
func (c *dbConn) shut() {
	c.submit(c.closeDB)
	c.mu.Lock()
	c.closing = true
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// stopDB ends every connection when the program ends: a running statement is
// interrupted and each goroutine is joined, so none outlives the run.
func (m *Machine) stopDB() {
	for id, c := range m.db.conns {
		c.abort() // before the interrupt, so no queued job starts after it
		c.mu.Lock()
		if c.db != nil {
			c.db.Interrupt()
		}
		c.mu.Unlock()
		c.shut()
		<-c.done
		delete(m.db.conns, id)
	}
	m.db.stmts = map[int]*dbStmt{}
	m.db.results = map[int]*sqlite.Result{}
}

// dbError maps an error of the binding to the TdbcError a program catches.
func dbError(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return &kindError{kind: "TdbcError", code: se.Code, plain: true, msg: se.Msg, dbKind: se.KindName(), sqlState: se.SQLState()}
	}
	return &kindError{kind: "TdbcError", code: "TDBC_ERROR", plain: true, msg: err.Error(), dbKind: "other"}
}

func dbFail(code, format string, a ...any) error {
	e := plainError("TdbcError", format, a...).(*kindError)
	e.code = code
	e.dbKind = (&sqlite.Error{Code: code}).KindName()
	return e
}

// param converts the Param a program passed to a cell, copying what it needs
// so the goroutine never reads VM memory.
func param(v Value) (sqlite.Cell, error) {
	switch kindOf(v) {
	case KindNull:
		return sqlite.Cell{}, nil
	case KindBool:
		if asBool(v) {
			return sqlite.Cell{Kind: sqlite.Int, I: 1}, nil
		}
		return sqlite.Cell{Kind: sqlite.Int}, nil
	case KindNumber:
		x := asNum(v)
		if x == math.Trunc(x) && math.Abs(x) < 1<<63 {
			return sqlite.Cell{Kind: sqlite.Int, I: int64(x)}, nil
		}
		return sqlite.Cell{Kind: sqlite.Float, F: x}, nil
	case KindBigint:
		b := asBig(v)
		if !b.IsInt64() {
			return sqlite.Cell{}, plainError(KindRangeError, "the bigint %s does not fit a 64-bit integer column", b.String())
		}
		return sqlite.Cell{Kind: sqlite.Int, I: b.Int64()}, nil
	case KindString:
		return sqlite.Cell{Kind: sqlite.Text, S: asStr(v)}, nil
	case KindObject:
		if bs, _, ok := bytesJSON(asObj(v)); ok {
			return sqlite.Cell{Kind: sqlite.Blob, B: append([]byte{}, bs.B...)}, nil
		}
	}
	return sqlite.Cell{}, dbFail("TDBC_PARAM", "a parameter must be a string, number, bigint, boolean, null or Uint8Array")
}

// dbCellSize estimates what a result set holds, for --max-memory.
func dbResultSize(r *sqlite.Result) int {
	n := 64
	for _, row := range r.Rows {
		n += 32 * len(row)
		for _, c := range row {
			n += len(c.S) + len(c.B)
		}
	}
	return n
}

// checkSidecars is the write gate for the files SQLite creates next to the
// database (-journal, -wal, -shm): a read-write open needs write permission on
// all three, so a grant of the one file does not leak writes to its neighbours.
// A read-only open of a database in WAL mode also needs it for -wal and -shm
// (reading a WAL database creates them), so with only a read grant it is
// refused instead of writing outside the grant.
func (m *Machine) checkSidecars(path string, ro bool) error {
	suffixes := []string{"-journal", "-wal", "-shm"}
	if ro {
		if !walFile(path) {
			return nil
		}
		suffixes = suffixes[1:]
	}
	for _, sfx := range suffixes {
		if err := m.host.CheckPath(true, path+sfx); err != nil {
			return err // PermissionDenied naming the sidecar, e.g. write access to "app.db-wal" denied
		}
	}
	return nil
}

// walFile reports whether the file starts as a SQLite database in WAL mode
// (bytes 18 and 19 of the header are 2).
func walFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var h [20]byte
	if _, err := io.ReadFull(f, h[:]); err != nil {
		return false
	}
	return string(h[:15]) == "SQLite format 3" && h[18] == 2 && h[19] == 2
}

// defaultMaxResult is maxResultSize when the connection does not say.
const defaultMaxResult = 256 << 20

// resultBudget turns the maxResultSize option (0: default, Infinity: none)
// into bytes, 0 meaning no bound.
func resultBudget(n float64) int {
	switch {
	case math.IsInf(n, 1):
		return 0
	case !(n >= 1): // NaN, zero, negative and fractions below a byte: the default
		return defaultMaxResult
	case n >= 1<<53:
		return 1 << 53
	}
	return int(n)
}

// resultRoom is the byte budget of the next result: the connection's bound,
// cut to what --max-memory leaves, so the rows stop being built early.
func (m *Machine) resultRoom(bound int) (int, error) {
	h := m.heap
	if h.limit == 0 {
		return bound, nil
	}
	room := h.limit - h.live - h.since
	if room < h.limit/2 {
		m.collect()
		room = h.limit - h.live - h.since
	}
	if room <= 0 {
		return 0, rangeError("out of memory")
	}
	if bound == 0 || room < bound {
		return room, nil
	}
	return bound, nil
}

// bindArgs reads the values and names of a run or a cursor into cells.
func bindArgs(values, namesV Value) ([]sqlite.Cell, []string, error) {
	vals := asArr(values).Slots()
	cells := make([]sqlite.Cell, len(vals))
	var err error
	for i, v := range vals {
		if cells[i], err = param(v); err != nil {
			return nil, nil, err
		}
	}
	var names []string
	if !isNull(namesV) {
		names = stringsOf(namesV)
		if len(names) != len(cells) {
			return nil, nil, dbFail("TDBC_PARAM", "every named parameter needs a value")
		}
	}
	return cells, names, nil
}

func (m *Machine) dbResult(v Value) (*sqlite.Result, error) {
	r := m.db.results[int(asNum(v))]
	if r == nil {
		return nil, dbFail("TDBC_ERROR", "the result set was already released")
	}
	return r, nil
}

func (m *Machine) dbStmt(v Value) (*dbStmt, error) {
	s := m.db.stmts[int(asNum(v))]
	if s == nil {
		return nil, dbFail("TDBC_CLOSED", "the statement is closed")
	}
	return s, nil
}

func (m *Machine) dbConn(v Value) (*dbConn, error) {
	c := m.db.conns[int(asNum(v))]
	if c == nil {
		return nil, dbFail("TDBC_CLOSED", "the connection is closed")
	}
	return c, nil
}

func init() {
	register(map[string]NativeFunc{
		// open(path, readOnly) resolves to the connection's id. The file is
		// file access: it goes through the one gate, Host.CheckPath.
		"Db.open": func(m *Machine, a []Value) (Value, error) {
			if !sqlite.Available() {
				return Null, dbError(sqlite.ErrUnavailable)
			}
			path, ro := asStr(a[0]), asBool(a[1])
			maxResult := resultBudget(asNum(a[2]))
			timeout := msDuration(asNum(a[3]))
			if !(asNum(a[3]) >= 1) {
				timeout = 0
			}
			if m.heap.limit > 0 {
				sqlite.SetHeapLimit(int64(m.heap.limit))
			}
			if path != ":memory:" {
				if err := m.host.CheckPath(false, path); err != nil {
					return Null, err
				}
				if !ro {
					if err := m.host.CheckPath(true, path); err != nil {
						return Null, err
					}
				}
				path = realPath(m.host.resolvePath(path))
				if err := m.checkSidecars(path, ro); err != nil {
					return Null, err
				}
			}
			p, done := m.beginAsyncWith(false)
			id := m.db.id()
			c := startConn()
			c.maxResult = maxResult
			m.db.conns[id] = c
			c.submit(done.guard(func() {
				db, err := sqlite.Open(path, ro)
				if err == nil {
					db.SetTimeout(timeout)
					c.setDB(db)
				}
				done(func(m *Machine) (Value, error) {
					if err != nil {
						delete(m.db.conns, id)
						c.shut()
						return Null, dbError(err)
					}
					return Num(float64(id)), nil
				})
			}))
			return Ref(p), nil
		},
		"Db.exec": func(m *Machine, a []Value) (Value, error) {
			c, err := m.dbConn(a[0])
			if err != nil {
				return Null, err
			}
			sql := asStr(a[1])
			p, done := m.beginAsyncWith(false)
			c.submit(done.guard(func() {
				n, err := c.exec(sql)
				done(func(m *Machine) (Value, error) {
					if err != nil {
						return Null, dbError(err)
					}
					return Num(float64(n)), nil
				})
			}))
			return Ref(p), nil
		},
		"Db.prepare": func(m *Machine, a []Value) (Value, error) {
			c, err := m.dbConn(a[0])
			if err != nil {
				return Null, err
			}
			sql, cid := asStr(a[1]), int(asNum(a[0]))
			p, done := m.beginAsyncWith(false)
			c.submit(done.guard(func() {
				var st *sqlite.Stmt
				var err error
				if c.db == nil {
					err = sqlite.ErrClosed
				} else {
					st, err = c.db.Prepare(sql)
				}
				done(func(m *Machine) (Value, error) {
					if err != nil {
						return Null, dbError(err)
					}
					if m.db.conns[cid] != c { // closed while preparing: Close finalized it
						return Null, dbFail("TDBC_CLOSED", "the connection is closed")
					}
					id := m.db.id()
					m.db.stmts[id] = &dbStmt{conn: c, st: st}
					return Num(float64(id)), nil
				})
			}))
			return Ref(p), nil
		},
		// run(stmt, params, names) executes the statement and resolves to the
		// id of the result set; names (or null) says which parameter each
		// value is for.
		"Db.run": func(m *Machine, a []Value) (Value, error) {
			s, err := m.dbStmt(a[0])
			if err != nil {
				return Null, err
			}
			cells, names, err := bindArgs(a[1], a[2])
			if err != nil {
				return Null, err
			}
			budget, err := m.resultRoom(s.conn.maxResult)
			if err != nil {
				return Null, err
			}
			call := time.Duration(0) // this call's timeoutMs
			if ms := asNum(a[3]); ms >= 1 {
				call = msDuration(ms)
			}
			token := int(asNum(a[4]))
			p, done := m.beginAsyncWith(false)
			c := s.conn
			s.conn.submit(done.guard(func() {
				var res *sqlite.Result
				var err error
				if c.begin(token) {
					res, err = s.st.RunLimit(cells, names, budget, call)
					c.end()
				} else {
					err = &sqlite.Error{Code: "SQLITE_INTERRUPT", Ext: 9, Msg: "interrupted before it started"}
				}
				done(func(m *Machine) (Value, error) {
					if err != nil {
						return Null, dbError(err)
					}
					if err := m.fitsErr(dbResultSize(res)); err != nil {
						return Null, err
					}
					id := m.db.id()
					m.db.results[id] = res
					return Num(float64(id)), nil
				})
			}))
			return Ref(p), nil
		},
		// cursorOpen(stmt, params, names) binds the statement and leaves it
		// open for cursorFetch (stage 49). The statement is busy until the
		// cursor ends or closes; the cursor is the statement's id.
		"Db.cursorOpen": func(m *Machine, a []Value) (Value, error) {
			s, err := m.dbStmt(a[0])
			if err != nil {
				return Null, err
			}
			cells, names, err := bindArgs(a[1], a[2])
			if err != nil {
				return Null, err
			}
			p, done := m.beginAsyncWith(false)
			s.conn.submit(done.guard(func() {
				err := s.st.OpenCursor(cells, names)
				done(func(m *Machine) (Value, error) {
					if err != nil {
						return Null, dbError(err)
					}
					return Null, nil
				})
			}))
			return Ref(p), nil
		},
		// cursorFetch(stmt, n, timeoutMs, token) reads the next block of up to
		// n rows and resolves to the id of a result set; fewer than n rows
		// is the last block. maxResultSize and --max-memory apply per block.
		"Db.cursorFetch": func(m *Machine, a []Value) (Value, error) {
			s, err := m.dbStmt(a[0])
			if err != nil {
				return Null, err
			}
			n := int(asNum(a[1]))
			budget, err := m.resultRoom(s.conn.maxResult)
			if err != nil {
				return Null, err
			}
			call := time.Duration(0)
			if ms := asNum(a[2]); ms >= 1 {
				call = msDuration(ms)
			}
			token := int(asNum(a[3]))
			p, done := m.beginAsyncWith(false)
			c := s.conn
			c.submit(done.guard(func() {
				var res *sqlite.Result
				var err error
				if c.begin(token) {
					res, err = s.st.Fetch(n, budget, call)
					c.end()
				} else {
					s.st.CloseCursor()
					err = &sqlite.Error{Code: "SQLITE_INTERRUPT", Ext: 9, Msg: "interrupted before it started"}
				}
				done(func(m *Machine) (Value, error) {
					if err != nil {
						return Null, dbError(err)
					}
					if err := m.fitsErr(dbResultSize(res)); err != nil {
						return Null, err
					}
					id := m.db.id()
					m.db.results[id] = res
					return Num(float64(id)), nil
				})
			}))
			return Ref(p), nil
		},
		// readOnlyTx(id, on) switches the connection's read-only transaction
		// mode (PRAGMA query_only plus a read-only check of every statement).
		"Db.readOnlyTx": func(m *Machine, a []Value) (Value, error) {
			c, err := m.dbConn(a[0])
			if err != nil {
				return Null, err
			}
			on := asBool(a[1])
			p, done := m.beginAsyncWith(false)
			c.submit(done.guard(func() {
				var err error
				if c.db == nil {
					err = sqlite.ErrClosed
				} else {
					err = c.db.SetReadOnlyTx(on)
				}
				done(func(m *Machine) (Value, error) {
					if err != nil {
						return Null, dbError(err)
					}
					return Null, nil
				})
			}))
			return Ref(p), nil
		},
		// close(id) finalizes the statements, closes the file and resolves
		// once the connection's goroutine is gone.
		"Db.close": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			c := m.db.conns[id]
			if c == nil {
				return Ref(m.resolved(Null)), nil
			}
			delete(m.db.conns, id)
			for sid, s := range m.db.stmts {
				if s.conn == c {
					delete(m.db.stmts, sid)
				}
			}
			p, done := m.beginAsyncWith(false)
			c.shut()
			done.run(func() {
				<-c.done
				done(func(*Machine) (Value, error) { return Null, nil })
			})
			return Ref(p), nil
		},
	}, true)
	register(map[string]NativeFunc{
		// version() is the system SQLite's version number (3035000 for 3.35.0).
		"Db.version": func(m *Machine, a []Value) (Value, error) {
			return Num(float64(sqlite.VersionNumber())), nil
		},
		"Db.resColTypes": func(m *Machine, a []Value) (Value, error) {
			r, err := m.dbResult(a[0])
			if err != nil {
				return Null, err
			}
			return m.strsValue(r.ColTypes), nil
		},
		"Db.resColumns": func(m *Machine, a []Value) (Value, error) {
			r, err := m.dbResult(a[0])
			if err != nil {
				return Null, err
			}
			return m.strsValue(r.Columns), nil
		},
		// resInfo(res) is [rows, changes, lastInsertId].
		"Db.resInfo": func(m *Machine, a []Value) (Value, error) {
			r, err := m.dbResult(a[0])
			if err != nil {
				return Null, err
			}
			return m.numsValue([]float64{float64(len(r.Rows)), float64(r.Changes)}), nil
		},
		// resLastId(res) is the last insert id: a number, or a bigint beyond
		// 2^53, as an INTEGER cell is (cellValue).
		"Db.resLastId": func(m *Machine, a []Value) (Value, error) {
			r, err := m.dbResult(a[0])
			if err != nil {
				return Null, err
			}
			return m.cellValue(sqlite.Cell{Kind: sqlite.Int, I: r.LastID}), nil
		},
		// resReals(res) lists the cells that are a REAL holding a whole number,
		// as row*columns+column: a number alone cannot tell 1.0 from 1, and a
		// boolean or bigint column must refuse the REAL (spec/tdbc.md).
		"Db.resReals": func(m *Machine, a []Value) (Value, error) {
			r, err := m.dbResult(a[0])
			if err != nil {
				return Null, err
			}
			var out []float64
			for i, row := range r.Rows {
				for j, c := range row {
					if c.Kind == sqlite.Float && c.F == math.Trunc(c.F) {
						out = append(out, float64(i*len(r.Columns)+j))
					}
				}
			}
			return m.numsValue(out), nil
		},
		// resRows(res) builds the rows as DbValue[][] on the VM's turn.
		"Db.resRows": func(m *Machine, a []Value) (Value, error) {
			r, err := m.dbResult(a[0])
			if err != nil {
				return Null, err
			}
			rows := m.newArr(len(r.Rows))
			for _, row := range r.Rows {
				out := m.newArr(len(row))
				for _, c := range row {
					out.Elems = append(out.Elems, m.cellValue(c))
				}
				rows.Elems = append(rows.Elems, Ref(out))
			}
			return Ref(rows), nil
		},
	}, true)
	register(map[string]NativeFunc{
		"Db.resFree": func(m *Machine, a []Value) (Value, error) {
			delete(m.db.results, int(asNum(a[0])))
			return Null, nil
		},
	}, false)
}

// cellValue is a cell as the DbValue the program sees: an INTEGER is a number
// when exact, else a bigint.
func (m *Machine) cellValue(c sqlite.Cell) Value {
	switch c.Kind {
	case sqlite.Int:
		if c.I > 1<<53 || c.I < -1<<53 {
			b := Big(new(big.Int).SetInt64(c.I))
			m.heap.register(b)
			return b
		}
		return Num(float64(c.I))
	case sqlite.Float:
		return Num(c.F)
	case sqlite.Text:
		return Str(c.S)
	case sqlite.Blob:
		return m.uint8Array(append([]byte{}, c.B...))
	}
	return Null
}

// uint8Array is a Uint8Array instance (stdlib/modules/bytes.tsv) over b: the
// class keeps the storage in its first field and the length in `length`.
func (m *Machine) uint8Array(b []byte) Value {
	cls := m.shapeNamed("Uint8Array")
	if cls == nil {
		return m.bytesValue(b) // the program has no Uint8Array: nothing can read it
	}
	o := m.newObj(cls)
	if len(o.Fields) == 0 {
		return m.bytesValue(b) // a class of that name with no layout: nothing can read it
	}
	o.Fields[0] = m.bytesValue(b)
	setField(o, "length", Num(float64(len(b))))
	return Ref(o)
}

// node reads a DbValue as a node of the row validator.
func dbNode(v Value) (*jsonNode, bool) {
	switch kindOf(v) {
	case KindNull:
		return &jsonNode{kind: 'z'}, true
	case KindBool:
		return &jsonNode{kind: 'b', bool: asBool(v)}, true
	case KindNumber:
		x := asNum(v)
		return &jsonNode{kind: 'n', num: x, isInt: x == math.Trunc(x) && math.Abs(x) <= 1<<53}, true
	case KindString:
		return &jsonNode{kind: 's', str: asStr(v)}, true
	case KindBigint:
		return &jsonNode{kind: 'g', val: v}, true
	case KindObject:
		if _, _, ok := bytesJSON(asObj(v)); ok {
			return &jsonNode{kind: 'y', val: v}, true
		}
	}
	return nil, false
}

func init() {
	register(map[string]NativeFunc{
		// isMap(v) tells a Map from an array: Params is a union of the two,
		// and `instanceof` takes no generic class.
		// Tdbc.now() is the host clock in fractional milliseconds (the virtual
		// clock under `tsv test`): the default timer of query logging.
		"Tdbc.now": func(m *Machine, _ []Value) (Value, error) { return Num(m.host.now()), nil },
		"Tdbc.isMap": func(m *Machine, a []Value) (Value, error) {
			o, ok := tryObj(a[0])
			return Bool(ok && isCollection(o.Shape.Info)), nil
		},
		// Tdbc.map(schema, columns, rows) checks every row against the
		// row type T (schema, from rowSchema<T>()) and builds the T[]. It is
		// the one place a typed row is made, whatever the driver.
		"Tdbc.map": func(m *Machine, a []Value) (Value, error) {
			reals := map[int]bool{}
			if !isNull(a[3]) {
				for _, x := range asArr(a[3]).Slots() {
					reals[int(asNum(x))] = true
				}
			}
			key := asStr(a[0])
			sch, ok := m.schemas["db:"+key]
			if !ok {
				var err error
				if sch, err = parseSchema(key); err != nil {
					return Null, err
				}
				if err = sch.check(m); err != nil {
					return Null, err
				}
				sch.markDB()
				m.schemas["db:"+key] = sch
			}
			cols := stringsOf(a[1])
			for _, f := range sch.Fields {
				seen := 0
				for _, c := range cols {
					if c == f.Name {
						seen++
					}
				}
				if seen > 1 {
					return Null, dbFail("TDBC_TYPE", "column %q appears %d times in the result; alias them (select a as x, b as y)", f.Name, seen)
				}
			}
			rows := asArr(a[2]).Slots()
			nodes := make([]*jsonNode, len(rows))
			for i, rv := range rows {
				cells := asArr(rv).Slots()
				if len(cells) != len(cols) {
					return Null, dbFail("TDBC_ERROR", "row %d has %d values for %d columns", i, len(cells), len(cols))
				}
				n := &jsonNode{kind: 'o', keys: cols}
				for j, c := range cells {
					cn, ok := dbNode(c)
					if !ok {
						return Null, dbFail("TDBC_ERROR", "row %d, column %q: a driver returned a value that is not a DbValue", i, cols[j])
					}
					if reals[i*len(cols)+j] {
						cn.isInt = false // a REAL is not an integer, even a whole one
					}
					n.values = append(n.values, cn)
				}
				if msg := sch.validateRow(n, i); msg != "" {
					return Null, dbFail("TDBC_TYPE", "%s", msg)
				}
				nodes[i] = n
			}
			out := m.newArr(len(nodes))
			for _, n := range nodes {
				out.Elems = append(out.Elems, m.build(sch, n))
			}
			return Ref(out), nil
		},
	}, true)
}

// validateRow checks one row (an object node) and words the failure with the
// row index and the column: `row 2, column "age": expected number, found string`.
func (t *jsonSchema) validateRow(n *jsonNode, i int) string {
	for _, f := range t.Fields {
		v := n.field(f.Name)
		if v == nil {
			if f.Optional {
				continue
			}
			return fmt.Sprintf("row %d: missing column %q", i, f.Name)
		}
		if msg := f.Type.validate(v, "$"); msg != "" {
			return fmt.Sprintf("row %d, column %q: %s", i, f.Name, strings.TrimPrefix(msg, "$: "))
		}
	}
	return ""
}

func init() {
	register(map[string]NativeFunc{
		// interrupt(id, token) aborts the statement a run with that token
		// started (or stops it from starting).
		"Db.interrupt": func(m *Machine, a []Value) (Value, error) {
			if c := m.db.conns[int(asNum(a[0]))]; c != nil {
				c.interrupt(int(asNum(a[1])))
			}
			return Null, nil
		},
		// hold(id, owner) makes the Connection object a root until close.
		"Db.hold": func(m *Machine, a []Value) (Value, error) {
			c, err := m.dbConn(a[0])
			if err != nil {
				return Null, err
			}
			c.owner = a[1]
			return Null, nil
		},
	}, false)
}

func init() {
	register(map[string]NativeFunc{
		// cursorClose(stmt) ends the statement's cursor (no-op without one).
		"Db.cursorClose": func(m *Machine, a []Value) (Value, error) {
			if s := m.db.stmts[int(asNum(a[0]))]; s != nil {
				s.conn.submit(s.st.CloseCursor)
			}
			return Null, nil
		},
		"Db.stmtClose": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			if s := m.db.stmts[id]; s != nil {
				delete(m.db.stmts, id)
				s.conn.submit(s.st.Close)
			}
			return Null, nil
		},
	}, false)
}

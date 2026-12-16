// Package sqlite is TDBC's SQLite binding (spec/tdbc.md): about 300 lines of
// cgo over the system libsqlite3, with no Go dependency. It is plain Go on the
// outside: a DB is not safe for concurrent use, so the VM runs every call of
// one connection on one goroutine (vm/db.go), and nothing here touches the VM
// heap. Built with the `nosqlite` tag, or without cgo, the package keeps the
// same API and Open fails with ErrUnavailable.
package sqlite

import "strconv"

// Kind is the storage class of a cell.
type Kind byte

const (
	Null Kind = iota
	Int
	Float
	Text
	Blob
)

// Cell is one value going into a statement or coming out of a row.
type Cell struct {
	Kind Kind
	I    int64
	F    float64
	S    string
	B    []byte
}

// Result is what one execution of a statement produced.
type Result struct {
	Columns []string
	Rows    [][]Cell
	Changes int64
	LastID  int64
}

// Error is a failure reported by SQLite: Code is the primary result code's
// name (SQLITE_CONSTRAINT...) and Msg sqlite's own text.
type Error struct{ Code, Msg string }

func (e *Error) Error() string { return e.Code + ": " + e.Msg }

// ErrUnavailable is what Open returns when the driver was left out of the build.
var ErrUnavailable = &Error{Code: "TDBC_NO_DRIVER", Msg: "this tsv was built without the sqlite driver"}

var errNames = map[int]string{
	1: "SQLITE_ERROR", 2: "SQLITE_INTERNAL", 3: "SQLITE_PERM", 4: "SQLITE_ABORT", 5: "SQLITE_BUSY",
	6: "SQLITE_LOCKED", 7: "SQLITE_NOMEM", 8: "SQLITE_READONLY", 9: "SQLITE_INTERRUPT", 10: "SQLITE_IOERR",
	11: "SQLITE_CORRUPT", 12: "SQLITE_NOTFOUND", 13: "SQLITE_FULL", 14: "SQLITE_CANTOPEN", 15: "SQLITE_PROTOCOL",
	16: "SQLITE_EMPTY", 17: "SQLITE_SCHEMA", 18: "SQLITE_TOOBIG", 19: "SQLITE_CONSTRAINT", 20: "SQLITE_MISMATCH",
	21: "SQLITE_MISUSE", 22: "SQLITE_NOLFS", 23: "SQLITE_AUTH", 24: "SQLITE_FORMAT", 25: "SQLITE_RANGE",
	26: "SQLITE_NOTADB",
}

// codeName names a (possibly extended) result code by its primary code.
func codeName(rc int) string {
	if n, ok := errNames[rc&0xff]; ok {
		return n
	}
	return "SQLITE_ERROR"
}

func misuse(msg string) error { return &Error{Code: "SQLITE_MISUSE", Msg: msg} }

// ErrClosed is what a job gets when its connection never opened.
var ErrClosed = misuse("the connection is closed")

// RowBytes estimates what a row costs in memory once it is a VM value.
func RowBytes(row []Cell) int {
	n := 32 * len(row)
	for _, c := range row {
		n += len(c.S) + len(c.B)
	}
	return n
}

// TooLarge is the error of a result that passes its byte budget.
func TooLarge(max int) error {
	return &Error{Code: "TDBC_TOO_LARGE", Msg: "the result is larger than " + strconv.Itoa(max) + " bytes (maxResultSize, or what --max-memory leaves); add LIMIT or read in pages"}
}

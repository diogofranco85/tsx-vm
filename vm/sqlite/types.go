// Package sqlite is TDBC's SQLite binding (spec/tdbc.md): about 300 lines of
// cgo over the system libsqlite3, with no Go dependency. It is plain Go on the
// outside: a DB is not safe for concurrent use, so the VM runs every call of
// one connection on one goroutine (vm/db.go), and nothing here touches the VM
// heap. Built with the `nosqlite` tag, or without cgo, the package keeps the
// same API and Open fails with ErrUnavailable.
package sqlite

import (
	"strconv"
	"strings"
)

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
	// ColTypes is the ColumnType of each column (spec/tdbc.md section 12).
	ColTypes []string
}

// Error is a failure reported by SQLite: Code is the primary result code's
// name (SQLITE_CONSTRAINT...) and Msg sqlite's own text.
type Error struct {
	Code, Msg string
	// Ext is the extended result code (2067 is SQLITE_CONSTRAINT_UNIQUE), 0 when unknown.
	Ext int
	// Kind overrides the kind KindName derives from Code and Ext ("syntax": a prepare failure).
	Kind string
}

func (e *Error) Error() string { return e.Code + ": " + e.Msg }

// syntaxKind marks a plain SQLITE_ERROR from compiling the SQL (a syntax error,
// an unknown table or column) as kind "syntax".
func syntaxKind(err error) error {
	if e, ok := err.(*Error); ok && e.Code == "SQLITE_ERROR" && e.Kind == "" {
		e.Kind = "syntax"
	}
	return err
}

// KindName is the DbErrorKind of the error (spec/tdbc.md section 4).
func (e *Error) KindName() string {
	if e.Kind != "" {
		return e.Kind
	}
	switch e.Code {
	case "SQLITE_CONSTRAINT":
		switch e.Ext {
		case 2067, 1555: // UNIQUE, PRIMARYKEY
			return "unique"
		case 787: // FOREIGNKEY
			return "foreignKey"
		case 1299: // NOTNULL
			return "notNull"
		case 275: // CHECK
			return "check"
		}
	case "SQLITE_BUSY", "SQLITE_LOCKED", "TDBC_TIMEOUT":
		return "timeout"
	case "SQLITE_AUTH", "SQLITE_PERM", "SQLITE_READONLY":
		return "permission"
	case "SQLITE_CANTOPEN", "TDBC_CLOSED", "TDBC_NO_DRIVER":
		return "connection"
	}
	return "other"
}

// SQLState is the SQLSTATE a kind stands for, which SQLite has none of: the
// standard class 23 values of the four integrity kinds, "" for the rest.
func (e *Error) SQLState() string {
	switch e.KindName() {
	case "unique":
		return "23505"
	case "foreignKey":
		return "23503"
	case "notNull":
		return "23502"
	case "check":
		return "23514"
	}
	return ""
}

// ColumnType maps a declared type to a ColumnType by SQLite's own affinity
// rules (https://sqlite.org/datatype3.html section 3.1), with a few names the
// rules leave to NUMERIC: BOOL, DATE/TIME, JSON, UUID.
func ColumnType(decl string) string {
	d := strings.ToUpper(decl)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(d, s) {
				return true
			}
		}
		return false
	}
	switch {
	case d == "":
		return "unknown"
	case has("BOOL"):
		return "bool"
	case has("INT"):
		return "int"
	case has("JSON"):
		return "json"
	case has("UUID"):
		return "uuid"
	case has("DATE", "TIME"):
		return "timestamp"
	case has("CHAR", "CLOB", "TEXT"):
		return "text"
	case has("BLOB"):
		return "bytes"
	case has("REAL", "FLOA", "DOUB"):
		return "float"
	case has("NUMERIC", "DECIMAL"):
		return "numeric"
	}
	return "unknown"
}

// columnTypes names every column: by its declared type when it has one (a
// plain column), else by the storage class of its first non-NULL value.
func columnTypes(decl []string, rows [][]Cell) []string {
	out := make([]string, len(decl))
	for i, d := range decl {
		out[i] = ColumnType(d)
		if out[i] != "unknown" {
			continue
		}
		for _, r := range rows {
			switch r[i].Kind {
			case Int:
				out[i] = "int"
			case Float:
				out[i] = "float"
			case Text:
				out[i] = "text"
			case Blob:
				out[i] = "bytes"
			}
			if out[i] != "unknown" {
				break
			}
		}
	}
	return out
}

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

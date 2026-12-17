//go:build !cgo || nosqlite

package sqlite

import "time"

// Available is false: this build has no SQLite driver.
func Available() bool { return false }

// DB and Stmt exist so the VM compiles; none can be made.
type DB struct{}
type Stmt struct{}

func Open(path string, readOnly bool) (*DB, error) { return nil, ErrUnavailable }
func (db *DB) Prepare(sql string) (*Stmt, error)   { return nil, ErrUnavailable }
func (db *DB) Exec(sql string) (int64, error)      { return 0, ErrUnavailable }
func (db *DB) Interrupt()                          {}
func (db *DB) SetTimeout(d time.Duration)          {}
func (db *DB) SetReadOnlyTx(on bool) error         { return ErrUnavailable }

// VersionNumber is 0: there is no SQLite in this build.
func VersionNumber() int { return 0 }

// SetHeapLimit does nothing: there is no SQLite in this build.
func SetHeapLimit(n int64) {}
func (db *DB) Close()      {}
func (s *Stmt) Run(params []Cell, names []string, maxBytes int) (*Result, error) {
	return nil, ErrUnavailable
}
func (s *Stmt) RunLimit(params []Cell, names []string, maxBytes int, limit time.Duration) (*Result, error) {
	return nil, ErrUnavailable
}
func (s *Stmt) Close()                                         {}
func (s *Stmt) OpenCursor(params []Cell, names []string) error { return ErrUnavailable }
func (s *Stmt) Fetch(n, maxBytes int, limit time.Duration) (*Result, error) {
	return nil, ErrUnavailable
}
func (s *Stmt) CloseCursor() {}

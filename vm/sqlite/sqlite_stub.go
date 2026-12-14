//go:build !cgo || nosqlite

package sqlite

// Available is false: this build has no SQLite driver.
func Available() bool { return false }

// DB and Stmt exist so the VM compiles; none can be made.
type DB struct{}
type Stmt struct{}

func Open(path string, readOnly bool) (*DB, error)                 { return nil, ErrUnavailable }
func (db *DB) Prepare(sql string) (*Stmt, error)                   { return nil, ErrUnavailable }
func (db *DB) Exec(sql string) (int64, error)                      { return 0, ErrUnavailable }
func (db *DB) Interrupt()                                          {}
func (db *DB) Close()                                              {}
func (s *Stmt) Run(params []Cell, names []string) (*Result, error) { return nil, ErrUnavailable }
func (s *Stmt) Close()                                             {}

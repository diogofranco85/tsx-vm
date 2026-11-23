// Package compiler implements the TSX-VM front end: lexer, parser, type
// checker and bytecode generation.
package compiler

import "fmt"

// Error is a compile error located in the source.
// Its message is always formatted as file:line:column: detail.
type Error struct {
	File   string
	Line   int
	Col    int
	Detail string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s:%d:%d: %s", e.File, e.Line, e.Col, e.Detail)
}

func newError(file string, line, col int, format string, args ...any) *Error {
	return &Error{File: file, Line: line, Col: col, Detail: fmt.Sprintf(format, args...)}
}

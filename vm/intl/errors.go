package intl

import "fmt"

// Error is a failure the VM raises as a RangeError or a TypeError.
type Error struct {
	Type string // "RangeError" or "TypeError"
	Msg  string
}

func (e *Error) Error() string { return e.Type + ": " + e.Msg }

func rangeErr(format string, a ...any) error {
	return &Error{"RangeError", fmt.Sprintf(format, a...)}
}

func typeErr(format string, a ...any) error {
	return &Error{"TypeError", fmt.Sprintf(format, a...)}
}

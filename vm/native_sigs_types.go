package vm

import "fmt"

// nativeSig is the host's authoritative description of a native, derived from
// the stdlib declaration it implements (native_sigs_test.go regenerates the
// table). bindNatives rejects an image whose NativeRef disagrees, so a
// crafted image cannot make the interpreter and the verifier disagree on how
// many values a call leaves, or call a native with the wrong number of
// arguments.
type nativeSig struct {
	// min and max bound the argument count; max -1 is variadic (a rest
	// parameter).
	min, max int
	returns  bool
	// params holds one letter per declared parameter (the rest parameter's
	// element type last): n number, s string, b boolean, g bigint, ? any
	// other type. result is the same letter for the result, 0 for void.
	params string
	result byte
}

// arity describes the accepted argument counts for a diagnostic.
func (s nativeSig) arity() string {
	switch {
	case s.max < 0:
		return fmt.Sprintf("at least %d", s.min)
	case s.min == s.max:
		return fmt.Sprint(s.min)
	}
	return fmt.Sprintf("%d to %d", s.min, s.max)
}

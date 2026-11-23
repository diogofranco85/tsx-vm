package vm

import "strings"

// builtinNatives is the host side of the standard library. A native is
// addressed by name in the bytecode and resolved here at load time, so adding
// a native never renumbers an existing one and a missing native is reported
// before the program starts.
//
// Signatures for the type checker live in stdlib/*.d.tsv; this table and those
// declarations must agree, which stdlib_test.go verifies.
var builtinNatives = map[string]NativeFunc{
	"console.log":   consoleLog,
	"console.error": consoleError,
	"console.warn":  consoleError,
}

// joinArgs formats arguments the way console.log does: space separated, with
// JavaScript's value-to-string rules.
func joinArgs(args []Value) string {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = Format(a)
	}
	return strings.Join(parts, " ")
}

func consoleLog(m *Machine, args []Value) (Value, error) {
	m.Print(joinArgs(args) + "\n")
	return nil, nil
}

func consoleError(m *Machine, args []Value) (Value, error) {
	m.PrintErr(joinArgs(args) + "\n")
	return nil, nil
}

// NativeNames returns every native this VM provides. The compiler uses it to
// reject a program that references a native the VM cannot supply, instead of
// deferring that failure to load time.
func NativeNames() []string {
	out := make([]string, 0, len(builtinNatives))
	for name := range builtinNatives {
		out = append(out, name)
	}
	return out
}

// HasNative reports whether this VM provides a native.
func HasNative(name string) bool {
	_, ok := builtinNatives[name]
	return ok
}

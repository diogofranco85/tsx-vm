package vm

import "strings"

// native is one registry entry. returns is false for a void native, whose
// result is discarded; it cannot be inferred from a Null result, because Null is
// also how a native returns null.
type native struct {
	fn      NativeFunc
	returns bool
}

// builtinNatives is the host side of the standard library. A native is
// addressed by name in the bytecode and resolved here at load time, so adding
// a native never renumbers an existing one and a missing native is reported
// before the program starts.
//
// Signatures for the type checker live in stdlib/*.d.tsv; this table and those
// declarations must agree, which stdlib_test.go verifies.
var builtinNatives = map[string]native{}

func init() {
	register(map[string]NativeFunc{
		"console.log":   consoleLog,
		"console.error": consoleError,
		"console.warn":  consoleError,
	}, false)
	for _, table := range []map[string]NativeFunc{stringNatives, arrayNatives, mathNatives, numberNatives} {
		register(table, true)
	}
}

func register(table map[string]NativeFunc, returns bool) {
	for name, fn := range table {
		builtinNatives[name] = native{fn: fn, returns: returns}
	}
}

// joinArgs formats arguments the way console.log does: space separated, each
// rendered by Inspect.
func joinArgs(args []Value) string {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = Inspect(a)
	}
	return strings.Join(parts, " ")
}

func consoleLog(m *Machine, args []Value) (Value, error) {
	m.Print(joinArgs(args) + "\n")
	return Null, nil
}

func consoleError(m *Machine, args []Value) (Value, error) {
	m.PrintErr(joinArgs(args) + "\n")
	return Null, nil
}

// optNum returns the optional number argument at i, or def when it was
// omitted.
func optNum(args []Value, i int, def float64) float64 {
	if i < len(args) {
		return asNum(args[i])
	}
	return def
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

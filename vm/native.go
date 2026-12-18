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
	for _, table := range []map[string]NativeFunc{stringNatives, uriNatives, arrayNatives, mathNatives, numberNatives} {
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

// envInspector renders the standard library's Env object (stdlib/modules/
// process.tsv: a final class with no fields) as the variables the program may
// read, as Node prints process.env, wherever it appears in a console line.
// Formatting has no host, so console sets it for the duration of one line;
// the VM is single-threaded, and every other caller of Inspect sees nil.
var envInspector func(o *Object) (string, bool)

// joinConsole is joinArgs with process.env expanded.
func (m *Machine) joinConsole(args []Value) string {
	envInspector = m.inspectEnv
	defer func() { envInspector = nil }()
	return joinArgs(args)
}

func (m *Machine) inspectEnv(o *Object) (string, bool) {
	if o.Shape.Info.Name != "Env" || len(o.Fields) != 0 || !m.isStdEnv(o.Shape.Info) {
		return "", false
	}
	names := m.host.envNames()
	if len(names) == 0 {
		return "Env {}", true
	}
	parts := make([]string, len(names))
	for i, n := range names {
		val, _ := m.host.lookupEnv(n)
		parts[i] = envKey(n) + ": " + quoteJS(val)
	}
	return "Env { " + strings.Join(parts, ", ") + " }", true
}

func consoleLog(m *Machine, args []Value) (Value, error) {
	m.Print(m.joinConsole(args) + "\n")
	return Null, nil
}

func consoleError(m *Machine, args []Value) (Value, error) {
	m.PrintErr(m.joinConsole(args) + "\n")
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

// isStdEnv reports whether t is the Env class of the standard library's
// process module, not a user class of the same name. A release image has no
// class file, so there it trusts the name and the empty layout.
func (m *Machine) isStdEnv(t *TypeInfo) bool {
	if t.File == 0 || int(t.File) >= len(m.prog.Files) {
		return true
	}
	return m.prog.Files[t.File] == "@std/process.tsv"
}

// envKey prints a variable name as Node prints an object key: bare when it is
// an identifier, quoted otherwise.
func envKey(n string) string {
	for i, r := range n {
		if !(r == '_' || r == '$' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return quoteJS(n)
		}
	}
	return n
}

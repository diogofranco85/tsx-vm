package vm

import (
	"errors"
	"fmt"
	"strings"
)

// Exceptions (stage 10); see spec/bytecode.md, "Exceptions" and "Runtime
// errors".

// Error class names a trap may become. A trap is materialized as an
// instance of the class of that name in the program's type table, with its
// `message`, `name` and `stack` fields filled in, so a `catch` sees it like
// any thrown Error.
const (
	KindError          = "Error"
	KindTypeError      = "TypeError"
	KindRangeError     = "RangeError"
	KindReferenceError = "ReferenceError"
	KindSyntaxError    = "SyntaxError"
	KindURIError       = "URIError"
)

// kindError is a native's or a helper's error that names the Error class
// its trap becomes. A plain error becomes an Error.
type kindError struct {
	kind string
	msg  string
	// code is the `code` field of an FsError (ENOENT...); plain keeps the
	// message as written, without the native's name in front of it.
	code  string
	plain bool
	// dbKind and sqlState are the `kind` and `sqlState` of a TdbcError
	// (spec/tdbc.md section 4); "" sqlState is null.
	dbKind, sqlState string
}

func (e *kindError) Error() string { return e.msg }

func rangeError(format string, args ...any) error {
	return &kindError{kind: KindRangeError, msg: fmt.Sprintf(format, args...)}
}

func typeError(format string, args ...any) error {
	return &kindError{kind: KindTypeError, msg: fmt.Sprintf(format, args...)}
}

// plainError is an error of class kind whose message is shown as written,
// without the native's name in front (see kindError.plain).
func plainError(kind, format string, args ...any) error {
	return &kindError{kind: kind, plain: true, msg: fmt.Sprintf(format, args...)}
}

func syntaxError(format string, args ...any) error {
	return &kindError{kind: KindSyntaxError, msg: fmt.Sprintf(format, args...)}
}

// codeOf is the `code` an error carries, or "".
func codeOf(err error) string {
	var ke *kindError
	if errors.As(err, &ke) {
		return ke.code
	}
	return ""
}

// dbKindOf is the kind and SQLSTATE of a TdbcError raised by a native.
func dbKindOf(err error) (string, string) {
	var ke *kindError
	if errors.As(err, &ke) {
		return ke.dbKind, ke.sqlState
	}
	return "", ""
}

// isPlain reports an error whose message is shown as written.
func isPlain(err error) bool {
	var ke *kindError
	return errors.As(err, &ke) && ke.plain
}

// errorKind is the Error class an error maps to.
func errorKind(err error) string {
	var ke *kindError
	if errors.As(err, &ke) {
		return ke.kind
	}
	return KindError
}

// Uncaught is a thrown value no handler caught. It prints like Node:
// `Uncaught ` and the error's stack.
type Uncaught struct {
	Value Value
}

func (u *Uncaught) Error() string {
	if o, ok := tryObj(u.Value); ok && isError(o.Shape) {
		return "Uncaught " + errorText(o)
	}
	return "Uncaught " + Inspect(u.Value)
}

// thrown is how THROW and RETHROW leave the interpreter loop for unwind.
type thrown struct{ value Value }

func (t *thrown) Error() string { return "thrown " + Inspect(t.value) }

// trace is the current stack trace, innermost frame first. When the running
// fiber's root frame is awaited by another fiber, that fiber's frames follow,
// marked async: the code waiting for this one, as Node prints `at async f`.
func (m *Machine) trace() []TraceEntry {
	var out []TraceEntry
	add := func(calls []frame, async bool) {
		for i := len(calls) - 1; i >= 0; i-- {
			f := calls[i]
			// pc already points past the current instruction, so step back
			// into it for the line lookup.
			out = append(out, m.entryOf(f.fn, f.pc, async))
		}
	}
	add(m.calls, false)
	if len(m.calls) == 0 {
		return out
	}
	p := m.calls[0].promise
	for hops := 0; p != nil && hops < MaxFrames; hops++ {
		var waiter *Fiber
		for _, fb := range m.fibers {
			if fb != m.cur && fb.state == fiberBlocked && fb.awaiting == p {
				waiter = fb
				break
			}
		}
		if waiter == nil || len(waiter.calls) == 0 {
			break
		}
		add(waiter.calls, true)
		p = waiter.calls[0].promise
	}
	return out
}

// entryOf is the trace entry of a frame of fn whose pc is just past the
// instruction it runs: its function, and the file and line of that
// instruction.
func (m *Machine) entryOf(fn *Function, pc int, async bool) TraceEntry {
	file, line := fn.PosAt(max(0, pc-1))
	e := TraceEntry{Function: fn.Name, Line: line, Async: async}
	if int(file) < len(m.prog.Files) {
		e.File = m.prog.Files[file]
	}
	return e
}

// stackText formats an Error's `stack`: the header, then one Node-style
// `    at f (line n)` line per frame.
func stackText(header string, frames []TraceEntry) string {
	var sb strings.Builder
	sb.WriteString(header)
	for _, f := range frames {
		fmt.Fprintf(&sb, "\n    at %s", f)
	}
	return sb.String()
}

// isError reports a shape that is the root class Error or extends it.
func isError(s *Shape) bool {
	for cur := s; cur != nil; cur = cur.Super {
		if cur.Super == nil && cur.Info.Kind == TypeClass && cur.Info.Name == KindError {
			return true
		}
	}
	return false
}

// field returns the field called name, or Null and false.
func (o *Object) field(name string) (Value, int, bool) {
	for _, f := range o.Shape.Info.Fields {
		if f.Name == name && int(f.Slot) < len(o.Fields) {
			return o.Fields[f.Slot], int(f.Slot), true
		}
	}
	return Null, 0, false
}

func (o *Object) str(name string) string {
	v, _, _ := o.field(name)
	s, _ := tryStr(v)
	return s
}

// errorHeader is `Name: message`, or just `Name` without a message, as JS
// prints an Error.
func errorHeader(o *Object) string {
	if msg := o.str("message"); msg != "" {
		return o.str("name") + ": " + msg
	}
	return o.str("name")
}

// errorText is how an Error prints: its stack once thrown, its header
// before that.
func errorText(o *Object) string {
	if s := o.str("stack"); s != "" {
		return s
	}
	return errorHeader(o)
}

// fillStack sets an Error's `stack` at its first THROW. A rethrown Error
// keeps the stack of the point it was first thrown from.
func (m *Machine) fillStack(v Value) {
	o, ok := tryObj(v)
	if !ok || !isError(o.Shape) {
		return
	}
	if s, slot, has := o.field("stack"); has && strictEqual(s, Str("")) {
		o.Fields[slot] = Str(stackText(errorHeader(o), m.trace()))
	}
}

// materialize turns a trap into an instance of its Error class, or of
// Error when the program has no such class. It returns nil when the
// program has neither: the trap then cannot be caught.
func (m *Machine) materialize(t *Trap) *Object {
	idx, ok := m.errorClasses[t.Kind]
	if !ok {
		if idx, ok = m.errorClasses[KindError]; !ok {
			return nil
		}
	}
	s := m.shapes[idx]
	o := &Object{Shape: s, Fields: make([]Value, len(s.Info.Fields))}
	set := func(name, v string) {
		if _, slot, has := o.field(name); has {
			o.Fields[slot] = Str(v)
		}
	}
	set("message", t.Detail)
	set("name", strings.TrimPrefix(s.Info.Name, "Buffer")) // Node: BufferRangeError.name is "RangeError"
	set("code", t.Code)
	set("sql", "") // TdbcError's statement, which the TSX-VM side fills in
	if s.Info.Name == "TdbcError" {
		set("kind", orStr(t.DbKind, "other"))
		if t.DbState != "" {
			set("sqlState", t.DbState)
		}
	}
	set("stack", stackText(s.Info.Name+": "+t.Detail, t.Frames))
	m.origins[o] = t
	m.heap.register(Ref(o))
	return o
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// findErrorClasses indexes the Error classes of the type table by name. The
// compiler's prelude declares them (spec/types.md §10); a program built
// without them simply cannot catch a trap. Besides the JS classes it holds
// the host's own (PermissionDenied, FsError), which natives throw by name.
func (m *Machine) findErrorClasses() {
	m.errorClasses = map[string]int{}
	m.origins = map[*Object]*Trap{}
	for i, s := range m.shapes {
		if i == 0 || s.Info.Kind != TypeClass || !isError(s) {
			continue
		}
		if _, seen := m.errorClasses[s.Info.Name]; !seen {
			m.errorClasses[s.Info.Name] = i
		}
	}
}

// unwind handles an error leaving the interpreter loop. For a trap or a
// thrown value it walks the frames, innermost first, for a handler whose
// range holds the faulting instruction and whose type matches; on finding
// one it drops the frames above, empties the frame's operand stack, pushes
// the value and resumes at the handler. It reports false, with the error
// to return, when nothing catches it. It never calls back into the loop,
// so the interpreter stays non-recursive.
func (m *Machine) unwind(err error) (bool, error) {
	var value Value
	switch e := err.(type) {
	case *thrown:
		value, err = e.value, &Uncaught{Value: e.value}
		// A trap rethrown by a finally, or by a catch that gave up on it,
		// still stops the program with the trap's own text.
		if o, ok := tryObj(e.value); ok && m.origins[o] != nil {
			err = m.origins[o]
		}
	case *Trap:
		o := m.materialize(e)
		if o == nil {
			return false, err
		}
		value = Ref(o)
	default:
		return false, err
	}
	for i := len(m.calls) - 1; i >= 0; i-- {
		f := &m.calls[i]
		if pc, ok := m.handlerFor(f, value); ok {
			m.calls = m.calls[:i+1]
			m.sp = f.base
			m.push(value)
			f.pc = pc
			return true, nil
		}
		if g := f.gen; g != nil {
			// The body ends here. A return() travelling through it (the
			// thrown value is the generator) completes it with done=true;
			// anything else leaves it failed and goes on to the resumer.
			m.calls = m.calls[:i]
			if kindOf(value) == KindGen && asGen(value) == g {
				m.genReturned(*f, g.ret)
				return true, nil
			}
			g.state = genFailed
			g.stack, g.fr = nil, frame{}
			continue
		}
		if f.promise == nil {
			continue
		}
		// An async frame with no handler rejects its promise; the error
		// stays in this fiber, and the caller goes on with the promise.
		m.reject(f.promise, value)
		p := f.promise
		m.sp = f.ret
		m.calls = m.calls[:i]
		if i == 0 {
			return false, nil
		}
		m.push(Ref(p))
		return true, nil
	}
	return false, err
}

// handlerFor finds the first handler of f, in table order (innermost
// first), covering the instruction f is executing and catching value.
func (m *Machine) handlerFor(f *frame, value Value) (int, bool) {
	at := uint32(max(0, f.pc-1))
	closing := kindOf(value) == KindGen
	for _, h := range f.fn.Handlers {
		if at < h.StartPC || at >= h.EndPC {
			continue
		}
		if closing {
			// A generator being closed is no error: only `finally` runs.
			if h.Finally {
				return int(h.HandlerPC), true
			}
			continue
		}
		if h.TypeIndex == 0 {
			return int(h.HandlerPC), true
		}
		if o, ok := tryObj(value); ok && o.Shape.isA(int(h.TypeIndex)) {
			return int(h.HandlerPC), true
		}
	}
	return 0, false
}

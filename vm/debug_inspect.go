package vm

import (
	"errors"
	"fmt"
	"io"
	"math/big"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Inspection for the debugger: threads, frames, scopes, variables and the
// evaluation sandbox. Everything here runs while the program is parked, on
// the controlling goroutine, and only reads the debuggee's heap.

// ThreadInfo is one fiber.
type ThreadInfo struct {
	ID   int
	Name string
}

// FrameInfo is one frame of a fiber's call stack, innermost first.
type FrameInfo struct {
	ID       int
	Name     string
	File     string // the program's name for the file, "" for library code
	Line     int
	Col      int
	Library  bool
	Async    bool
	Thread   int
	function *Function
}

// Var is a variable as the debugger shows it. Ref is non-zero when it has
// children, fetched with Variables.
type Var struct {
	Name  string
	Value string
	Type  string
	Ref   int
}

// ScopeInfo is a group of variables of a frame.
type ScopeInfo struct {
	Name string
	Ref  int
}

// EvalVar is a variable a frame offers to an expression: its name, static
// type and where it came from.
type EvalVar struct{ Name, Type string }

const maxChildren = 1000

// ErrRunning is what an inspection returns while the program is not stopped:
// the machine's heap belongs to the running program then.
var ErrRunning = errors.New("the program is running; it can be inspected only while stopped")

// readable reports whether the machine may be read: parked, or being asked a
// breakpoint condition by its own goroutine.
func (d *Debugger) readable() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.parked || d.asking
}

// ErrExited is what an inspection returns once the run has ended.
var ErrExited = errors.New("the program has exited")

// inspectable is nil when the machine may be read, else why not.
func (d *Debugger) inspectable() error {
	switch {
	case d.readable():
		return nil
	case d.Exited():
		return ErrExited
	}
	return ErrRunning
}

// Threads lists the live fibers, each named after the function it started in.
// While the program runs the answer is the entry fiber alone, which is always
// thread 1, because the others cannot be listed safely (a running machine's
// fiber list belongs to its goroutine; documented in spec/debug.md).
func (d *Debugger) Threads() []ThreadInfo {
	if d.Exited() {
		return nil
	}
	if !d.readable() {
		return []ThreadInfo{{ID: 1, Name: "main"}}
	}
	var out []ThreadInfo
	for _, f := range d.m.sortedFibers() {
		calls, _ := d.m.fiberView(f)
		name := "fiber"
		if len(calls) > 0 {
			name = calls[0].fn.Name
		}
		out = append(out, ThreadInfo{ID: f.id, Name: name})
	}
	return out
}

// Stack lists the frames of a fiber, innermost first.
func (d *Debugger) Stack(thread int) ([]FrameInfo, error) {
	if err := d.inspectable(); err != nil {
		return nil, err
	}
	f := d.fiber(thread)
	if f == nil {
		return nil, fmt.Errorf("no thread %d", thread)
	}
	calls, _ := d.m.fiberView(f)
	var out []FrameInfo
	for i := len(calls) - 1; i >= 0; i-- {
		fr := calls[i]
		file, line, col := fr.fn.PosColAt(max(0, fr.pc-1))
		fi := FrameInfo{ID: frameID(thread, i), Name: fr.fn.Name, Line: line, Col: col,
			Async: fr.promise != nil, Thread: thread, function: fr.fn}
		if int(file) < len(d.prog.Files) {
			fi.File = d.prog.Files[file]
		}
		fi.Library = fi.File == "" || strings.HasPrefix(fi.File, "@std/")
		out = append(out, fi)
	}
	return out, nil
}

// frameOf finds the live frame of a frame id.
func (d *Debugger) frameOf(id int) (*frame, []Value, bool) {
	f := d.fiber(id >> 16)
	if f == nil {
		return nil, nil, false
	}
	calls, stack := d.m.fiberView(f)
	idx := id & 0xffff
	if idx >= len(calls) {
		return nil, nil, false
	}
	return &calls[idx], stack, true
}

// visible is the variables of a frame at its current instruction, innermost
// declaration first wins: the locals table rows covering the pc, or the plain
// slot names when the image has no table (a release image).
func visible(fr *frame) []struct {
	name, typ string
	slot      int
} {
	type row = struct {
		name, typ string
		slot      int
	}
	var out []row
	pc := uint32(max(0, fr.pc-1))
	index := map[string]int{}
	add := func(r row) {
		if i, ok := index[r.name]; ok {
			out[i] = r
			return
		}
		index[r.name] = len(out)
		out = append(out, r)
	}
	if len(fr.fn.Locals) > 0 {
		for _, lv := range fr.fn.Locals {
			if lv.Start <= pc && pc < lv.End {
				add(row{lv.Name, lv.Type, int(lv.Slot)})
			}
		}
		return out
	}
	for i, n := range fr.fn.LocalNames {
		if n != "" {
			add(row{n, "", i})
		}
	}
	return out
}

func (d *Debugger) newRef(kids func(start, count int) []Var) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.nextRef++
	d.refs[d.nextRef] = kids
	return d.nextRef
}

// Scopes lists the variable groups of a frame.
func (d *Debugger) Scopes(frame int) ([]ScopeInfo, error) {
	if err := d.inspectable(); err != nil {
		return nil, err
	}
	fr, stack, ok := d.frameOf(frame)
	if !ok {
		return nil, fmt.Errorf("no frame %d", frame)
	}
	out := []ScopeInfo{{"Locals", d.newRef(func(int, int) []Var { return d.localVars(fr, stack) })}}
	if len(fr.fn.Upvalues) > 0 {
		out = append(out, ScopeInfo{"Closure", d.newRef(func(int, int) []Var { return d.upvalueVars(fr) })})
	}
	return append(out, ScopeInfo{"Globals", d.newRef(func(int, int) []Var { return d.globalVars() })}), nil
}

func (d *Debugger) localVars(fr *frame, stack []Value) []Var {
	var out []Var
	for _, v := range visible(fr) {
		out = append(out, d.varOf(d.m, v.name, stack[fr.lbase+v.slot], v.typ))
	}
	return out
}

func (d *Debugger) upvalueVars(fr *frame) []Var {
	var out []Var
	for i, u := range fr.fn.Upvalues {
		name := u.Name
		if name == "" {
			name = "upvalue " + strconv.Itoa(i)
		}
		out = append(out, d.varOf(d.m, name, fr.up[i], u.Type))
	}
	return out
}

func (d *Debugger) globalVars() []Var {
	var out []Var
	for i, name := range d.prog.Globals {
		if strings.Contains(name, ":") || isTDZ(d.m.globals[i]) {
			continue
		}
		out = append(out, d.varOf(d.m, name, d.m.globals[i], ""))
	}
	return out
}

// Variables returns the children of a reference, a window of them for an
// array.
func (d *Debugger) Variables(ref, start, count int) ([]Var, error) {
	if err := d.inspectable(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	kids, ok := d.refs[ref]
	d.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("variablesReference %d is not valid (the program ran since it was issued)", ref)
	}
	return kids(start, count), nil
}

// varOf describes a value. typ is the static type when the locals table knows
// it, else the runtime one.
func (d *Debugger) varOf(m *Machine, name string, v Value, typ string) Var {
	v = deref(v)
	text, rt := m.summary(v)
	if typ == "" {
		typ = rt
	}
	out := Var{Name: name, Value: text, Type: typ}
	if kids := m.children(v); kids != nil {
		out.Ref = d.newRef(func(start, count int) []Var {
			all := kids()
			if start > len(all) {
				start = len(all)
			}
			end := len(all)
			if count > 0 && start+count < end {
				end = start + count
			}
			var vars []Var
			for _, c := range all[start:end] {
				vars = append(vars, d.varOf(m, c.name, c.v, ""))
			}
			return vars
		})
	}
	return out
}

func deref(v Value) Value {
	if kindOf(v) == KindCell {
		return asCell(v).V
	}
	return v
}

type child struct {
	name string
	v    Value
}

// children is how to list the members of a value, or nil for a leaf.
func (m *Machine) children(v Value) func() []child {
	switch kindOf(v) {
	case KindArray:
		a := asArr(v)
		if a.Len() == 0 {
			return nil
		}
		return func() []child {
			out := make([]child, min(a.Len(), maxChildren))
			for i := range out {
				out[i] = child{"[" + strconv.Itoa(i) + "]", a.At(i)}
			}
			return out
		}
	case KindObject:
		o := asObj(v)
		if ks, vs, ok := mapEntries(o); ok {
			return func() []child {
				var out []child
				for i := 0; i < len(ks) && i < maxChildren; i++ {
					out = append(out, child{m.keyText(ks[i]), vs[i]})
				}
				return out
			}
		}
		if ks, _, ok := setEntries(o); ok {
			return func() []child {
				var out []child
				for i := 0; i < len(ks) && i < maxChildren; i++ {
					out = append(out, child{"[" + strconv.Itoa(i) + "]", ks[i]})
				}
				return out
			}
		}
		return func() []child {
			var out []child
			fields := append([]Field(nil), o.Shape.Info.Fields...)
			sort.Slice(fields, func(i, j int) bool { return fields[i].Slot < fields[j].Slot })
			for _, f := range fields {
				if int(f.Slot) < len(o.Fields) {
					out = append(out, child{f.Name, o.Fields[f.Slot]})
				}
			}
			return out
		}
	case KindClosure:
		c := asClosure(v)
		if len(c.Up) == 0 {
			return nil
		}
		return func() []child {
			var out []child
			for i, u := range c.Up {
				name := c.Fn.Upvalues[i].Name
				if name == "" {
					name = "upvalue " + strconv.Itoa(i)
				}
				out = append(out, child{name, u})
			}
			return out
		}
	case KindPromise:
		p := asPromise(v)
		return func() []child {
			out := []child{{"[[state]]", Str([]string{"pending", "fulfilled", "rejected"}[p.state])}}
			if p.state != promisePending {
				out = append(out, child{"[[value]]", p.value})
			}
			return out
		}
	}
	return nil
}

func (m *Machine) keyText(k Value) string {
	t, _ := m.summary(k)
	return t
}

// summary is the one-line text and the runtime type name of a value.
func (m *Machine) summary(v Value) (text, typ string) {
	switch kindOf(v) {
	case KindNull:
		return "null", "null"
	case KindNumber:
		return inspectNested(v, nil), "number"
	case KindBool:
		return strconv.FormatBool(asBool(v)), "boolean"
	case KindI32:
		return strconv.Itoa(int(asI32(v))), "i32"
	case KindI64:
		return strconv.FormatInt(asI64(v), 10), "i64"
	case KindTDZ:
		return "<uninitialized>", ""
	case KindString:
		s := asStr(v)
		if len(s) > 200 {
			s = s[:200] + "…"
		}
		return quoteJS(s), "string"
	case KindBigint:
		return asBig(v).String() + "n", "bigint"
	case KindArray:
		return "Array(" + strconv.Itoa(asArr(v).Len()) + ")", "Array"
	case KindClosure:
		return "ƒ " + functionName(asClosure(v)), "function"
	case KindPromise:
		return "Promise { <" + []string{"pending", "fulfilled", "rejected"}[asPromise(v).state] + "> }", "Promise"
	case KindBytes:
		return "Bytes(" + strconv.Itoa(len(asBytes(v).B)) + ")", "Bytes"
	case KindGen:
		return "Generator", "Generator"
	case KindObject:
		o := asObj(v)
		name := o.Shape.Info.Name
		if ks, _, ok := mapEntries(o); ok {
			return name + "(" + strconv.Itoa(len(ks)) + ")", name
		}
		if ks, _, ok := setEntries(o); ok {
			return name + "(" + strconv.Itoa(len(ks)) + ")", name
		}
		if isError(o.Shape) {
			return errorHeader(o), name
		}
		var parts []string
		for _, f := range o.Shape.Info.Fields {
			if len(parts) == 4 {
				parts = append(parts, "…")
				break
			}
			fv := deref(o.Fields[f.Slot])
			switch kindOf(fv) {
			case KindNumber, KindBool, KindI32, KindI64, KindString, KindNull:
				t, _ := m.summary(fv)
				parts = append(parts, f.Name+": "+t)
			}
		}
		return name + " {" + strings.Join(parts, ", ") + "}", name
	}
	return "?", ""
}

// EvalVars lists the variables of a frame an expression may use: the locals
// in scope, then what the closure captured, `this` among the locals.
func (d *Debugger) EvalVars(frame int) ([]EvalVar, error) {
	if err := d.inspectable(); err != nil {
		return nil, err
	}
	fr, _, ok := d.frameOf(frame)
	if !ok {
		return nil, fmt.Errorf("no frame %d", frame)
	}
	seen := map[string]bool{}
	var out []EvalVar
	for _, v := range visible(fr) {
		if v.typ != "" {
			seen[v.name] = true
			out = append(out, EvalVar{v.name, v.typ})
		}
	}
	for _, u := range fr.fn.Upvalues {
		if u.Name != "" && u.Type != "" && !seen[u.Name] {
			seen[u.Name] = true
			out = append(out, EvalVar{u.Name, u.Type})
		}
	}
	return out, nil
}

// FrameFile is the program's name for the source file of a frame, which is
// the module an expression typed in that frame is compiled in. Library frames
// have none.
func (d *Debugger) FrameFile(frame int) (string, error) {
	if err := d.inspectable(); err != nil {
		return "", err
	}
	fr, _, ok := d.frameOf(frame)
	if !ok {
		return "", fmt.Errorf("no frame %d", frame)
	}
	file, _, _ := fr.fn.PosColAt(max(0, fr.pc-1))
	if int(file) >= len(d.prog.Files) || d.prog.Files[file] == "" || strings.HasPrefix(d.prog.Files[file], "@std/") {
		return "", errors.New("evaluation is not available in library code")
	}
	return d.prog.Files[file], nil
}

// Eval runs the compiled expression prog (see compiler.EvalProgram), built
// with module file as its entry, in a sandbox machine of its own and returns
// the result. The frame's variables and the module's globals are copied in by
// value, so nothing the expression does reaches the debuggee; a value that
// cannot be copied (a closure, a promise, a class the sandbox does not have)
// is left out and an expression naming it fails with the reason.
//
// The sandbox has no permissions, a virtual clock and discarded output, so an
// evaluation never performs I/O. It is bounded by d.Limits: see debug_limit.go.
func (d *Debugger) Eval(frame int, prog *Program, evalFn, module string) (Var, error) {
	if err := d.inspectable(); err != nil {
		return Var{}, err
	}
	fr, stack, ok := d.frameOf(frame)
	if !ok {
		return Var{}, errors.New("no such frame")
	}
	sb, err := New(prog, io.Discard, io.Discard)
	if err != nil {
		return Var{}, err
	}
	sb.SetClock(NewVirtualClock())
	sb.SetMemoryLimit(evalMemory)
	lim := newEvalLimit(prog, d.Limits)
	sb.dbg = &Debugger{lim: lim}
	cp := &copier{src: d.m, dst: sb, seen: map[any]Value{}, srcFiles: d.prog.Files, dstFiles: prog.Files, module: module}
	skipped := map[string]string{}
	for i, name := range prog.Globals {
		own := d.globalName(name, module)
		for j, g := range d.prog.Globals {
			if g == own && !isTDZ(d.m.globals[j]) {
				if v, ok := cp.copy(d.m.globals[j]); ok {
					sb.globals[i] = v
				} else {
					skipped[strings.TrimPrefix(name, name[:strings.LastIndex(name, ":")+1])] = cp.why
				}
			}
		}
	}
	var fn *Function
	for _, f := range prog.Functions {
		if f.Name == evalFn {
			fn = f
		}
	}
	if fn == nil {
		return Var{}, fmt.Errorf("the evaluation program has no %s function", evalFn)
	}
	values := map[string]Value{}
	for _, v := range visible(fr) {
		values[v.name] = stack[fr.lbase+v.slot]
	}
	for i, u := range fr.fn.Upvalues {
		if _, shadowed := values[u.Name]; !shadowed && u.Name != "" {
			values[u.Name] = fr.up[i]
		}
	}
	args := make([]Value, fn.ParamCount)
	for i := range args {
		name := strings.Replace(fn.LocalNames[i], "__this", "this", 1)
		src, ok := values[name]
		if !ok {
			return Var{}, fmt.Errorf("variable %q is not available in this frame", name)
		}
		v, ok := cp.copy(src)
		if !ok {
			return Var{}, fmt.Errorf("cannot be evaluated: variable %q %s", name, cp.why)
		}
		args[i] = v
	}
	p := sb.newPromise()
	f := sb.startFiber(&Closure{Fn: fn}, args, p)
	if err := sb.run(f); err != nil {
		return Var{}, err
	}
	switch p.state {
	case promiseFulfilled:
		if k := kindOf(p.value); k == KindPromise {
			return Var{}, errors.New("cannot be evaluated: the expression is async and evaluation never awaits")
		}
		return d.varOf(sb, "result", p.value, ""), nil
	case promiseRejected:
		if o, ok := tryObj(p.value); ok && isError(o.Shape) {
			msg := errorHeader(o)
			for name, why := range skipped {
				if strings.Contains(msg, `"`+name+`"`) {
					return Var{}, fmt.Errorf("cannot be evaluated: %q %s", name, why)
				}
			}
			return Var{}, errors.New(msg)
		}
		return Var{}, errors.New("Uncaught " + Inspect(p.value))
	}
	return Var{}, errors.New("cannot be evaluated: the expression is async and evaluation never awaits")
}

// evalMemory caps what an expression may allocate, in bytes.
const evalMemory = 64 << 20

// globalName is the name of a sandbox global in the debuggee's table. The
// sandbox was built with module as its entry, so its own globals are plain and
// those of the modules it imports are prefixed with a path relative to
// module's directory; the debuggee prefixes with a path relative to its entry.
func (d *Debugger) globalName(name, module string) string {
	rel, plain, ok := strings.Cut(name, ":")
	if !ok {
		plain, rel = name, ""
	}
	file := module
	if rel != "" {
		file = rel
		if !strings.HasPrefix(rel, "@std/") && !strings.HasPrefix(rel, "<") {
			file = filepath.ToSlash(filepath.Join(filepath.Dir(module), rel))
		}
	}
	if file == filepath.Base(d.entryFile()) {
		return plain
	}
	return file + ":" + plain
}

// entryFile is the program file the entry function belongs to.
func (d *Debugger) entryFile() string {
	file, _, _ := d.prog.Functions[d.prog.Entry].PosColAt(0)
	if int(file) < len(d.prog.Files) && d.prog.Files[file] != "" {
		return d.prog.Files[file]
	}
	return ""
}

// copier copies values from the debuggee's machine into a sandbox's. A class
// is mapped to the sandbox's by identity: its kind, name, declaration (file
// and line) and field layout. Two classes of one name in different files
// never match, so a typed read in the sandbox cannot meet a value of another
// class's layout.
type copier struct {
	src, dst *Machine
	seen     map[any]Value
	shapes   map[*Shape]*Shape
	// srcFiles and dstFiles are the file tables; the sandbox's names are
	// relative to module's directory, the debuggee's to its entry's.
	srcFiles, dstFiles []string
	module             string
	// why says what stopped the last copy that failed.
	why string
}

// fileKey is the debuggee-relative name of file index i of a table; dst says
// the table is the sandbox's.
func (c *copier) fileKey(i uint32, dst bool) string {
	files := c.srcFiles
	if dst {
		files = c.dstFiles
	}
	if int(i) >= len(files) || files[i] == "" || strings.HasPrefix(files[i], "@std/") || !dst {
		if int(i) < len(files) {
			return files[i]
		}
		return ""
	}
	return filepath.ToSlash(filepath.Join(filepath.Dir(c.module), files[i]))
}

func (c *copier) shapeFor(s *Shape) *Shape {
	if c.shapes == nil {
		c.shapes = map[*Shape]*Shape{}
	}
	if d, ok := c.shapes[s]; ok {
		return d
	}
	var found *Shape
	for _, cand := range c.dst.shapes[1:] {
		if cand.Info.Name != s.Info.Name || cand.Info.Kind != s.Info.Kind || len(cand.Info.Fields) != len(s.Info.Fields) ||
			cand.Info.Line != s.Info.Line || c.fileKey(cand.Info.File, true) != c.fileKey(s.Info.File, false) {
			continue
		}
		same := true
		for i, f := range s.Info.Fields {
			g := cand.Info.Fields[i]
			same = same && f.Name == g.Name && f.Slot == g.Slot && f.Repr == g.Repr
		}
		if same {
			found = cand
			break
		}
	}
	c.shapes[s] = found
	return found
}

func (c *copier) copy(v Value) (Value, bool) {
	v = deref(v)
	switch kindOf(v) {
	case KindNull, KindNumber, KindBool, KindI32, KindI64, KindString, KindTDZ:
		return v, true
	case KindBigint:
		return Big(new(big.Int).Set(asBig(v))), true
	case KindBytes:
		b := &Bytes{B: append([]byte(nil), asBytes(v).B...)}
		c.dst.heap.register(Ref(b))
		return Ref(b), true
	case KindArray:
		if r, ok := c.seen[v.p]; ok {
			return r, true
		}
		a := asArr(v)
		out := &Array{}
		if a.compact() {
			out.nums = append([]float64{}, a.nums...)
		} else {
			out.Elems = make([]Value, len(a.Elems))
		}
		r := Ref(out)
		c.seen[v.p] = r
		for i := range a.Elems {
			e, ok := c.copy(a.Elems[i])
			if !ok {
				return Null, false
			}
			out.Elems[i] = e
		}
		c.dst.heap.register(r)
		return r, true
	case KindObject:
		if r, ok := c.seen[v.p]; ok {
			return r, true
		}
		o := asObj(v)
		shape := c.shapeFor(o.Shape)
		if shape == nil {
			c.why = "holds an instance of " + o.Shape.Info.Name + ", a type not available in this frame"
			return Null, false
		}
		out := &Object{Shape: shape, Fields: make([]Value, len(o.Fields))}
		r := Ref(out)
		c.seen[v.p] = r
		for i := range o.Fields {
			e, ok := c.copy(o.Fields[i])
			if !ok {
				return Null, false
			}
			out.Fields[i] = e
		}
		c.dst.heap.register(r)
		return r, true
	case KindClosure:
		c.why = "is a closure"
	case KindPromise:
		c.why = "is a promise"
	default:
		c.why = "holds a " + kindNames[kindOf(v)] + ", which cannot be copied"
	}
	return Null, false
}

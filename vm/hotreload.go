package vm

import (
	"bytes"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// Hot reload (stage 25, spec/hotreload.md). `tsv dev` rebuilds the program on
// every change, seeded with the tables of the running one so that constants,
// types, natives and files keep their indices and functions are matched by a
// key. Plan compares the two images; Reload swaps the bodies at a scheduler
// safe point. None of this is reachable from `tsv run`: CALL stays direct.

// FuncMeta is what the compiler knows about a function and the bytecode does
// not: the key that identifies it across builds and its signature as text.
// Fixed marks a top-level function or a method: callers outside the function
// depend on its signature. Parent is the function a nested function or
// literal sits in, or -1.
type FuncMeta struct {
	Key, Sig string
	Fixed    bool
	Parent   int
}

// Image is a Program plus the facts `tsv dev` compares between two builds.
type Image struct {
	Prog  *Program
	Funcs []FuncMeta // by function index
	// Globals is "name: type" for each global, in global index order.
	Globals []string
	// TypeSigs is, for each type, the text of the types of its fields and
	// methods: the bytecode keeps only their representation.
	TypeSigs [][]string
	// Literals is the text of each enum and literal-union alias with its
	// values: values already in the heap must stay members of their type.
	Literals []string
}

// RestartError says why a change cannot be applied to the running program.
type RestartError struct{ Reason string }

func (e *RestartError) Error() string { return e.Reason }

func restartf(format string, args ...any) error {
	return &RestartError{Reason: fmt.Sprintf(format, args...)}
}

// Delta is a compatible change: the next image, which extends the running one,
// and what differs.
type Delta struct {
	Next *Image
	// Swap lists the functions whose definition differs (code, handlers or
	// line table); Code is how many of them have different code.
	Swap []int
	Code int
	// Files names the source files of the functions that changed.
	Files []string
	// retarget maps a running top-level function or method to its replacement,
	// for the closures that hold it as a value.
	retarget map[*Function]*Function
}

// Plan compares the running image with the next one. It returns a
// *RestartError when the change needs a new process.
func Plan(old, next *Image) (*Delta, error) { return plan(old, next, false) }

// PlanAppend is Plan for `tsv repl`: the program only grows. The globals of
// the running program must be a prefix of the next one's, and the entry
// function is the new input's, so its code differs by design.
func PlanAppend(old, next *Image) (*Delta, error) { return plan(old, next, true) }

func plan(old, next *Image, appendOnly bool) (*Delta, error) {
	if appendOnly {
		for i, g := range old.Globals {
			if i >= len(next.Globals) || next.Globals[i] != g {
				return nil, restartf("the globals of the session changed")
			}
		}
	} else if err := sameGlobals(old.Globals, next.Globals); err != nil {
		return nil, err
	}
	op, np := old.Prog, next.Prog
	if len(np.Types) < len(op.Types) || len(np.Functions) < len(op.Functions) || len(np.Constants) < len(op.Constants) ||
		len(np.Natives) < len(op.Natives) || len(np.Files) < len(op.Files) {
		return nil, restartf("the tables of the program changed layout")
	}
	for i, c := range op.Constants {
		if c != np.Constants[i] {
			return nil, restartf("the constant pool changed layout")
		}
	}
	for i, n := range op.Natives {
		if n.Name != np.Natives[i].Name || n.ArgCount != np.Natives[i].ArgCount || n.IsAsync != np.Natives[i].IsAsync {
			return nil, restartf("the native table changed layout")
		}
	}
	for i := 1; i < len(op.Types); i++ {
		if err := sameType(old, next, i); err != nil {
			return nil, err
		}
	}
	if err := sameLiterals(old.Literals, next.Literals); err != nil {
		return nil, err
	}
	if err := sameMeta(old, next); err != nil {
		return nil, err
	}
	d := &Delta{Next: next, retarget: map[*Function]*Function{}}
	for i, f := range op.Functions {
		nf := np.Functions[i]
		fm, nm := old.Funcs[i], next.Funcs[i]
		if reflect.DeepEqual(f, nf) {
			np.Functions[i] = f // unchanged: keep the value frames and closures hold
			continue
		}
		if fm.Fixed && (fm.Sig != nm.Sig || f.ParamCount != nf.ParamCount || f.Async != nf.Async || f.Gen != nf.Gen) {
			return nil, restartf("function %s changed its signature (%s to %s)", f.Name, fm.Sig, nm.Sig)
		}
		if codeDiffers(f, nf) {
			if i == op.Entry && !appendOnly {
				return nil, restartf("the top-level code of %s changed (it already ran)", changedFile(op, f, nf))
			}
			d.Code++
		}
		d.Swap = append(d.Swap, i)
		// A closure may follow its function when the code that runs with it
		// is compatible: same shape and captures, and either a top-level
		// function or a nested one whose parent still creates it at the same
		// sites (so the key is the same function, not one that took its place).
		if sameShape(f, nf) && (fm.Fixed || (fm.Parent >= 0 && !codeDiffers(op.Functions[fm.Parent], np.Functions[fm.Parent]))) {
			d.retarget[f] = nf
		}
	}
	d.Files = changedFiles(old.Prog, d)
	if err := providerHooks(old, d); err != nil {
		return nil, err
	}
	return d, nil
}

// changedFiles names the files of the swapped functions: those whose code
// changed or, when none did, those whose positions did.
func changedFiles(p *Program, d *Delta) []string {
	set := map[string]bool{}
	for _, onlyCode := range []bool{true, false} {
		for _, i := range d.Swap {
			if f, nf := p.Functions[i], d.Next.Prog.Functions[i]; !onlyCode || codeDiffers(f, nf) {
				if name := fileOf(d.Next.Prog, nf); name != "the program" {
					set[name] = true
				}
			}
		}
		if len(set) > 0 {
			break
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// fileOf names the file a function's first line entry belongs to.
func fileOf(p *Program, f *Function) string {
	if file, _ := f.PosAt(0); int(file) < len(p.Files) && file != 0 {
		return p.Files[file]
	}
	return "the program"
}

// NeedsFreshSlot says whether the nested function whose running body is old
// and whose rebuilt body is next must be placed in a new function table slot.
// Old code that resumes (an await or a generator) keeps executing
// MAKE_CLOSURE with the old index; if that reached a body with another layout,
// or one that captures from a parent frame that was recompiled, it would read
// the wrong locals. A fresh slot leaves the old body where old code expects it.
func NeedsFreshSlot(old, next *Function, parentChanged bool) bool {
	shape := sameShape(old, next)
	return (!shape || codeDiffers(old, next)) && (parentChanged || !shape)
}

// CodeChanged reports whether two bodies run different code.
func CodeChanged(a, b *Function) bool { return codeDiffers(a, b) }

// changedFile names the file of the first instruction where a and b differ,
// not the first line of a (the module function starts in a prelude).
func changedFile(p *Program, a, b *Function) string {
	at := 0
	for at < len(a.Code) && at < len(b.Code) && a.Code[at] == b.Code[at] {
		at++
	}
	// the line entry in force at the last offset both bodies agree up to
	for _, f := range []*Function{b, a} {
		if file, _ := f.PosAt(at); file != 0 && int(file) < len(p.Files) && !strings.HasPrefix(p.Files[file], "@std/") && !strings.HasPrefix(p.Files[file], "<prelude") {
			return p.Files[file]
		}
	}
	return fileOf(p, a)
}

func sameShape(a, b *Function) bool {
	return a.ParamCount == b.ParamCount && a.Async == b.Async && a.Gen == b.Gen && reflect.DeepEqual(a.Upvalues, b.Upvalues)
}

func codeDiffers(a, b *Function) bool {
	return !bytes.Equal(a.Code, b.Code) || !reflect.DeepEqual(a.Handlers, b.Handlers) ||
		a.LocalCount != b.LocalCount || a.MaxStack != b.MaxStack
}

func sameGlobals(a, b []string) error {
	if reflect.DeepEqual(a, b) {
		return nil
	}
	have := map[string]string{}
	for _, g := range a {
		name, typ, _ := strings.Cut(g, ": ")
		have[name] = typ
	}
	seen := map[string]bool{}
	for _, g := range b {
		name, typ, _ := strings.Cut(g, ": ")
		seen[name] = true
		old, ok := have[name]
		switch {
		case !ok:
			return restartf("global %q was added (top-level code is not re-run)", name)
		case old != typ:
			return restartf("global %q changed its type (%s to %s)", name, old, typ)
		}
	}
	for _, g := range a {
		if name, _, _ := strings.Cut(g, ": "); !seen[name] {
			return restartf("global %q was removed", name)
		}
	}
	return restartf("the globals changed order")
}

// sameType checks that the running type i has the same layout in the next
// program: its objects, vtables and itables stay valid.
func sameType(old, next *Image, i int) error {
	a, b := &old.Prog.Types[i], &next.Prog.Types[i]
	what := "class"
	if a.Kind != TypeClass {
		what = "type"
	}
	if a.Kind != b.Kind || a.Name != b.Name {
		return restartf("%s %s changed its kind", what, a.Name)
	}
	var why []string
	if d := diffNames(fieldNames(a.Fields), fieldNames(b.Fields)); d != "" {
		why = append(why, "its fields ("+d+")")
	}
	if d := diffNames(methodNames(a.Methods), methodNames(b.Methods)); d != "" {
		why = append(why, "its methods ("+d+")")
	}
	for k, was := range old.TypeSigs[i] {
		if len(why) == 0 && k < len(next.TypeSigs[i]) && was != next.TypeSigs[i][k] {
			why = append(why, fmt.Sprintf("a member (%s to %s)", was, next.TypeSigs[i][k]))
		}
	}
	if len(why) == 0 && (a.SuperIndex != b.SuperIndex || !reflect.DeepEqual(a.Interfaces, b.Interfaces) ||
		a.VTableSize != b.VTableSize || !sameFields(a.Fields, b.Fields) || !sameSlots(a.Methods, b.Methods)) {
		why = append(why, "its layout or which method each slot runs")
	}
	if len(why) > 0 {
		return restartf("%s %s changed %s", what, a.Name, strings.Join(why, " and "))
	}
	return nil
}

// sameFields compares layouts: the declared types (version 11) are numbered
// per compilation and say nothing the interpreter reads.
func sameFields(a, b []Field) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Slot != b[i].Slot || a[i].Repr != b[i].Repr {
			return false
		}
	}
	return true
}

func sameSlots(a, b []Method) bool {
	for i := range a {
		if i >= len(b) || a[i].Name != b[i].Name || a[i].Slot != b[i].Slot || a[i].FuncIndex != b[i].FuncIndex {
			return false
		}
	}
	return len(a) == len(b)
}

func fieldNames(fs []Field) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Name
	}
	return out
}

func methodNames(ms []Method) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Name
	}
	return out
}

// diffNames says what was added or removed, or "" when the lists are equal.
func diffNames(a, b []string) string {
	in := func(list []string, s string) bool {
		for _, x := range list {
			if x == s {
				return true
			}
		}
		return false
	}
	var parts []string
	for _, n := range b {
		if !in(a, n) {
			parts = append(parts, fmt.Sprintf("added %q", n))
		}
	}
	for _, n := range a {
		if !in(b, n) {
			parts = append(parts, fmt.Sprintf("removed %q", n))
		}
	}
	if len(parts) == 0 && !reflect.DeepEqual(a, b) {
		return "reordered"
	}
	return strings.Join(parts, ", ")
}

// sameMeta compares the class metadata of the running classes: what the
// program registered at start (providers, constructor parameters, decorators)
// is not re-run, so it cannot change under a live process.
func sameMeta(old, next *Image) error {
	for i := range old.Prog.Classes {
		a := old.Prog.Classes[i]
		b := next.Prog.classMeta(a.Type)
		name := old.Prog.Types[a.Type].Name
		switch {
		case b == nil:
			return restartf("class %s lost its metadata", name)
		case !reflect.DeepEqual(a.Provider, b.Provider):
			return restartf("class %s changed its injection options or dependencies", name)
		case !reflect.DeepEqual(a.Ctor, b.Ctor):
			return restartf("class %s changed its constructor parameters", name)
		case !reflect.DeepEqual(a.Fields, b.Fields):
			return restartf("class %s changed its fields", name)
		case !sameSites(a.Sites, b.Sites):
			return restartf("class %s changed its decorators", name)
		}
	}
	return nil
}

func sameSites(a, b []DecoratorSite) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		x.Line, y.Line, x.Col, y.Col = 0, 0, 0, 0
		if x != y {
			return false
		}
	}
	return true
}

// providerHooks refuses a change to what builds or ends an injectable
// class: the constructor, onInit and onDestroy. Live instances already hold
// the old construction, so only a restart makes the container build them
// again; a change to any other method applies live (spec/hotreload.md).
func providerHooks(old *Image, d *Delta) error {
	op := old.Prog
	for _, cm := range op.Classes {
		if cm.Provider == nil {
			continue
		}
		name := op.Types[cm.Type].Name
		for _, i := range d.Swap {
			f, nf := op.Functions[i], d.Next.Prog.Functions[i]
			rest, ok := strings.CutPrefix(f.Name, name+".")
			if ok && codeDiffers(f, nf) && (rest == "constructor" || rest == "onInit" || rest == "onDestroy") {
				return restartf("provider %s changed its %s (its instances are rebuilt only by a restart)", name, rest)
			}
		}
	}
	return nil
}

// Post queues fn to run on the machine's own goroutine at the next scheduler
// safe point. It is safe to call from any goroutine.
func (m *Machine) Post(fn func(*Machine)) {
	select {
	case m.completions <- fn:
	case <-m.quit:
	}
}

// Reload applies a compatible delta. It must run on the machine's goroutine,
// which is what Post gives: between fiber turns, so no frame is half-way
// through an instruction. Frames already running keep their old function
// value and finish on the old code; calls made afterwards, vtables and
// itables use the new one. A closure of a top-level function or method made
// before the reload follows it, and so does one of a nested function while its
// parent is unchanged (Plan); otherwise it keeps its old body.
func (m *Machine) Reload(d *Delta) error {
	next := d.Next.Prog
	if err := next.validate(); err != nil {
		return fmt.Errorf("the rebuilt program is invalid: %w", err)
	}
	old := m.prog
	m.prog = next
	m.consts = append(m.consts, make([]Value, len(next.Constants)-len(m.consts))...)
	if err := m.fillConsts(len(old.Constants)); err != nil {
		return err
	}
	if err := m.bindNatives(); err != nil {
		return err
	}
	for len(m.globals) < len(next.Globals) { // `tsv repl` declares new ones
		m.globals = append(m.globals, tdz)
	}
	m.growShapes(len(old.Types))
	m.retargetClosures(d.retarget)
	return nil
}

// growShapes points the shapes at the new type table, adds the shapes of the
// types the rebuild appended and rebuilds the vtables and itables.
func (m *Machine) growShapes(had int) {
	p := m.prog
	for i := range m.shapes {
		m.shapes[i].Info = &p.Types[i]
	}
	for i := had; i < len(p.Types); i++ {
		m.shapes = append(m.shapes, &Shape{Index: i, Info: &p.Types[i], view: -1})
	}
	m.resolveShapes()
}

// retargetClosures makes a closure follow its function's replacement, so a
// callback or a handler made before the reload runs the new body. Plan only
// retargets a function whose shape and captured variables are the same.
func (m *Machine) retargetClosures(moved map[*Function]*Function) {
	for _, v := range m.heap.objs {
		if kindOf(v) != KindClosure {
			continue
		}
		if c := asClosure(v); moved[c.Fn] != nil {
			c.Fn = moved[c.Fn]
		}
	}
	var stale []*Function
	for fn := range m.plain {
		if moved[fn] != nil {
			stale = append(stale, fn)
		}
	}
	for _, fn := range stale {
		c := m.plain[fn]
		delete(m.plain, fn)
		c.Fn = moved[fn]
		m.plain[c.Fn] = c
	}
}

// EnableReload marks the machine as one `tsv dev` reloads: with timers
// pending, the event loop also listens for posted work, so a reload is not
// held up until the next timer fires. Call it from Options.Start.
func (m *Machine) EnableReload() { m.dev = true }

// SignalIfHandled queues name for the program's process.on handlers, and
// reports whether it has any. It must run on the machine's goroutine (Post).
func (m *Machine) SignalIfHandled(name string) bool {
	if len(m.handlers[name]) == 0 {
		return false
	}
	m.pendingSignals = append(m.pendingSignals, m.handlers[name]...)
	return true
}

// sameLiterals restarts when an enum or a literal alias changed its members
// or values, since old values may still be held in the heap.
func sameLiterals(a, b []string) error {
	name := func(s string) string { n, _, _ := strings.Cut(s, ":"); return n }
	have := map[string]bool{}
	for _, s := range b {
		have[s] = true
	}
	for _, s := range a {
		if !have[s] {
			return restartf("%s changed its members", name(s))
		}
	}
	return nil // only new enums or aliases: nothing running can hold their values
}

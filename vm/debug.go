package vm

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// The debugger (stage 24); see spec/debug.md.
//
// A debugged program runs on a private copy of the loaded Program whose code
// slices are copies too, so the BREAK bytes the debugger patches in never reach
// the Program other runs share. The fast loop (Machine.exec) has one extra case
// for BREAK and nothing else: no flag is tested per instruction. Stepping is
// done with the same mechanism, by patching BREAK over the first instruction of
// every source line (and over the return address of the frame being stepped),
// so the debugger is a client of the loop, not a second loop.
//
// The machine runs on its own goroutine and parks inside the debugger whenever
// it stops. While it is parked it touches nothing, so the controlling goroutine
// may read its frames and heap freely; the channels order every handover.

// ErrTerminated is what a debugged run returns after Terminate.
var ErrTerminated = errors.New("terminated by the debugger")

// StepMode is how the program goes on from a stop.
type StepMode int

// The ways to resume.
const (
	Continue StepMode = iota
	StepInto
	StepOver
	StepOut
	terminate
)

// ExceptionMode says which thrown errors stop the program.
type ExceptionMode int

// Exception breakpoints: none, every throw, or only what nothing catches.
const (
	ExceptNone ExceptionMode = iota
	ExceptAll
	ExceptUncaught
)

// StopInfo says why the program stopped. Thread is the fiber id.
type StopInfo struct {
	Reason string // "entry", "breakpoint", "step", "exception", "pause"
	Thread int
	Text   string
	BPs    []int  // ids of the breakpoints that fired
	Notice string // for the user's console: a condition that failed
}

// ExitInfo is how the run ended: Code is the process exit code, Err what ended
// it when that was an error (an uncaught throw, a trap).
type ExitInfo struct {
	Code int
	Err  error
}

// DebugEvent is a stop or the end of the run, in order.
type DebugEvent struct {
	Stop *StopInfo
	Exit *ExitInfo
}

// Breakpoint is a source line breakpoint. Line is the line it resolved to,
// which may be after the one asked for when that line has no code.
type Breakpoint struct {
	ID       int
	Verified bool
	Line     int
	Cond     string
	HitCount int // fire only from this many hits on; 0 for every hit

	file  string
	hits  int
	where []site
}

type site struct {
	fn *Function
	pc int
}

type siteInfo struct {
	orig Opcode
	bps  []*Breakpoint
	line bool // a line start, a step may stop here
	ret  bool // the return address of the stepped frame
}

type stepState struct {
	mode    StepMode
	fiber   int // 0: any fiber (stop on entry)
	promise *Promise
	depth   int
	fn      *Function
	line    int
	retFn   *Function
	retPC   int
}

// Debugger drives one debugged run.
type Debugger struct {
	// Condition decides whether a breakpoint with a condition stops; it runs on
	// the machine's goroutine at the stop, when frames can be read. A condition
	// that fails to evaluate stops, so the mistake is seen.
	Condition func(bp *Breakpoint, frameID int) (bool, error)

	// Limits bounds each evaluation, for `evaluate` and breakpoint conditions
	// alike; zero fields take DefaultEvalHits and DefaultEvalTimeout.
	Limits EvalLimits

	// lim is set on the private Debugger of an evaluation sandbox: it only
	// counts the BREAKs patched in by newEvalLimit.
	lim *evalLimit

	orig *Program
	prog *Program
	m    *Machine
	root string

	mu     sync.Mutex
	parked bool
	exited bool
	asking bool // a breakpoint condition is being evaluated
	stop   StopInfo
	files  map[string][]*Breakpoint
	nextBP int
	exc    ExceptionMode

	sites map[site]*siteInfo
	step  stepState

	refs    map[int]func(start, count int) []Var
	nextRef int

	pauseReq atomic.Bool
	interr   atomic.Bool
	events   chan DebugEvent
	resume   chan StepMode
	opts     Options
	started  bool
}

// NewDebugger prepares a debugged run of p: out and errOut receive what the
// program prints; root is the directory its source file names are relative to.
// stopOnEntry parks at the first line. Nothing runs until Start.
func NewDebugger(p *Program, root string, out, errOut io.Writer, o Options, stopOnEntry bool) (*Debugger, error) {
	d := &Debugger{orig: p, prog: p.cloneCode(), root: root, files: map[string][]*Breakpoint{},
		refs: map[int]func(int, int) []Var{}, sites: map[site]*siteInfo{}, events: make(chan DebugEvent, 16), resume: make(chan StepMode), opts: o}
	m, err := New(d.prog, out, errOut)
	if err != nil {
		return nil, err
	}
	d.m = m
	o.Interrupt = &d.interr
	m.configure(o)
	d.opts = o
	m.dbg = d
	if stopOnEntry {
		d.step = stepState{mode: StepInto}
	}
	return d, nil
}

// cloneCode copies the program with fresh code slices; everything else is
// read-only and shared.
func (p *Program) cloneCode() *Program {
	out := *p
	out.Functions = make([]*Function, len(p.Functions))
	for i, f := range p.Functions {
		g := *f
		g.Code = append([]byte(nil), f.Code...)
		out.Functions[i] = &g
	}
	out.metaIdx = nil
	return &out
}

// Program is the program as built, without any BREAK in it.
func (d *Debugger) Program() *Program { return d.orig }

// Start runs the program on a goroutine; Events delivers every stop and, last,
// the exit.
func (d *Debugger) Start() {
	d.mu.Lock()
	d.started = true
	d.mu.Unlock()
	d.reconcile()
	go func() {
		err := d.runGuarded()
		err = d.m.shutdown(err, d.opts)
		info := &ExitInfo{}
		var exit *ExitError
		switch {
		case errors.As(err, &exit):
			info.Code = exit.Code
		case err != nil && !errors.Is(err, ErrTerminated) && !errors.Is(err, ErrInterrupted):
			info.Code, info.Err = 1, err
		}
		d.mu.Lock()
		d.exited = true
		d.mu.Unlock()
		d.events <- DebugEvent{Exit: info}
	}()
}

// Events is the stream of stops and the final exit.
func (d *Debugger) Events() <-chan DebugEvent { return d.events }

// Resume continues a parked program. threadID is the fiber to step.
func (d *Debugger) Resume(mode StepMode, threadID int) error {
	d.mu.Lock()
	if !d.parked {
		d.mu.Unlock()
		return errors.New("the program is not stopped")
	}
	d.parked = false
	d.mu.Unlock()
	d.armStep(mode, threadID)
	d.refs, d.nextRef = map[int]func(int, int) []Var{}, 0
	d.resume <- mode
	return nil
}

// Terminate ends the run: a parked program returns ErrTerminated, a running one
// is interrupted at its next scheduling point.
func (d *Debugger) Terminate() {
	d.interr.Store(true)
	d.mu.Lock()
	parked := d.parked
	d.parked = false
	d.mu.Unlock()
	if parked {
		d.resume <- terminate
	}
}

// Pause asks the running program to stop at its next line or scheduling point.
func (d *Debugger) Pause() { d.pauseReq.Store(true) }

// SetExceptionMode chooses which errors stop the program.
func (d *Debugger) SetExceptionMode(m ExceptionMode) {
	d.mu.Lock()
	d.exc = m
	d.mu.Unlock()
}

// Stopped reports whether the program is parked, and why.
func (d *Debugger) Stopped() (StopInfo, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stop, d.parked
}

// Exited reports whether the run ended.
func (d *Debugger) Exited() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.exited
}

// ResolvePath is the name of the program file a path on disk is, if any.
func (d *Debugger) ResolvePath(path string) (string, bool) {
	path = filepath.Clean(path)
	for _, name := range d.orig.Files {
		if name != "" && filepath.Clean(filepath.Join(d.root, name)) == path {
			return name, true
		}
	}
	return "", false
}

// SourcePath is the path on disk of a program file name.
func (d *Debugger) SourcePath(name string) string { return filepath.Join(d.root, name) }

// BreakAt asks for a breakpoint in a program file; Cond and HitCount are
// optional.
type BreakAt struct {
	Line     int
	Cond     string
	HitCount int
}

// SetBreakpoints replaces the breakpoints of one program file. They take effect
// at the next stop (or at Start), because only a parked program may have its
// code patched.
func (d *Debugger) SetBreakpoints(file string, at []BreakAt) []*Breakpoint {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []*Breakpoint
	for _, a := range at {
		d.nextBP++
		bp := &Breakpoint{ID: d.nextBP, Line: a.Line, Cond: a.Cond, HitCount: a.HitCount, file: file}
		bp.Line, bp.where = d.resolve(file, a.Line)
		bp.Verified = len(bp.where) > 0
		out = append(out, bp)
	}
	d.files[file] = out
	if d.parked || !d.started {
		d.reconcileLocked()
	}
	return out
}

// resolve finds the first line at or after want that has code in file, and
// every place a line starts.
func (d *Debugger) resolve(file string, want int) (int, []site) {
	best := 0
	for _, fn := range d.prog.Functions {
		for _, e := range fn.Lines {
			if int(e.Line) >= want && (best == 0 || int(e.Line) < best) && d.prog.fileName(e.File) == file {
				best = int(e.Line)
			}
		}
	}
	var where []site
	if best == 0 {
		return want, nil
	}
	for _, fn := range d.prog.Functions {
		for _, e := range fn.Lines {
			if int(e.Line) == best && d.prog.fileName(e.File) == file && int(e.Offset) < len(fn.Code) {
				where = append(where, site{fn, int(e.Offset)})
			}
		}
	}
	return best, where
}

func (d *Debugger) reconcile() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reconcileLocked()
}

// reconcileLocked rewrites the BREAKs: the original bytes come back, then a
// BREAK goes over each breakpoint and, while stepping, over each line start.
func (d *Debugger) reconcileLocked() {
	for k, s := range d.sites {
		k.fn.Code[k.pc] = byte(s.orig)
	}
	d.sites = map[site]*siteInfo{}
	add := func(k site) *siteInfo {
		if k.pc < 0 || k.pc >= len(k.fn.Code) {
			return nil
		}
		s := d.sites[k]
		if s == nil {
			s = &siteInfo{orig: Opcode(k.fn.Code[k.pc])}
			d.sites[k] = s
			k.fn.Code[k.pc] = byte(OpBreak)
		}
		return s
	}
	for _, bps := range d.files {
		for _, bp := range bps {
			for _, k := range bp.where {
				if s := add(k); s != nil {
					s.bps = append(s.bps, bp)
				}
			}
		}
	}
	if d.step.mode != Continue {
		// Library code is not stepped into: its lines are not step sites.
		for _, fn := range d.prog.Functions {
			for _, e := range fn.Lines {
				if name := d.prog.fileName(e.File); name == "" || strings.HasPrefix(name, "@std/") {
					continue
				}
				if s := add(site{fn, int(e.Offset)}); s != nil {
					s.line = true
				}
			}
		}
		if d.step.retFn != nil {
			if s := add(site{d.step.retFn, d.step.retPC}); s != nil {
				s.ret = true
			}
		}
	}
}

// armStep records where a step starts and re-patches. It runs on the
// controlling goroutine while the machine is parked.
func (d *Debugger) armStep(mode StepMode, thread int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.step = stepState{mode: mode}
	d.pauseReq.Store(false)
	if mode == Continue || mode == terminate {
		d.reconcileLocked()
		return
	}
	if fb := d.fiber(thread); fb != nil {
		calls, _ := d.m.fiberView(fb)
		if n := len(calls); n > 0 {
			top := calls[n-1]
			_, line := top.fn.PosAt(max(0, top.pc-1))
			d.step = stepState{mode: mode, fiber: fb.id, depth: n, fn: top.fn, line: line}
			if top.promise != nil {
				d.step.promise = top.promise
			}
			if n > 1 {
				d.step.retFn, d.step.retPC = calls[n-2].fn, calls[n-2].pc
			}
		}
	}
	d.reconcileLocked()
}

// hit is the BREAK case of the loop. It decides whether to stop, and returns
// the instruction that was patched over, which the loop then runs.
func (d *Debugger) hit(m *Machine, f *frame) (Opcode, error) {
	if d.lim != nil {
		return d.lim.hit(f)
	}
	k := site{f.fn, f.pc - 1}
	s := d.sites[k]
	if s == nil {
		return 0, m.trap("BREAK at offset %d of %q is not a debugger site", k.pc, f.fn.Name)
	}
	info := StopInfo{Thread: m.cur.id}
	switch {
	case d.pauseReq.Load():
		info.Reason = "pause"
	default:
		for _, bp := range s.bps {
			bp.hits++
			if bp.HitCount > 0 && bp.hits < bp.HitCount {
				continue
			}
			if bp.Cond != "" && d.Condition != nil {
				d.setAsking(true)
				ok, err := d.Condition(bp, frameID(m.cur.id, len(m.calls)-1))
				d.setAsking(false)
				if err == nil && !ok {
					continue
				}
				if err != nil {
					info.Notice += fmt.Sprintf("breakpoint %d: condition %q failed (stopping): %v\n", bp.ID, bp.Cond, err)
				}
			}
			info.Reason = "breakpoint"
			info.BPs = append(info.BPs, bp.ID)
		}
		if info.Reason == "" && d.step.mode != Continue && (s.line || s.ret) && d.stepDone(m, f, s) {
			info.Reason = "step"
			if d.step.fiber == 0 && d.step.fn == nil {
				info.Reason = "entry"
			}
		}
	}
	if info.Reason != "" {
		if err := d.park(m, info); err != nil {
			return 0, err
		}
	}
	return s.orig, nil
}

func (d *Debugger) setAsking(v bool) {
	d.mu.Lock()
	d.asking = v
	d.mu.Unlock()
}

// stepDone says whether the step the user asked for ends at this site.
func (d *Debugger) stepDone(m *Machine, f *frame, s *siteInfo) bool {
	st := &d.step
	depth, ok := d.depthOf(m)
	if !ok {
		return false
	}
	if s.ret || st.mode == StepOut {
		return depth < st.depth
	}
	_, line := f.fn.PosAt(f.pc - 1)
	same := depth == st.depth && f.fn == st.fn && line == st.line
	switch st.mode {
	case StepOver:
		return depth < st.depth || (depth == st.depth && !same)
	default: // StepInto
		return !same
	}
}

// depthOf is the depth of the stepped frame's thread, in the units of the
// stepped frame's own depth. An async frame that moved to a fiber of its own
// after an await is followed through its promise.
func (d *Debugger) depthOf(m *Machine) (int, bool) {
	st := &d.step
	if st.fiber == 0 || m.cur.id == st.fiber {
		return len(m.calls), true
	}
	if st.promise != nil {
		for i := range m.calls {
			if m.calls[i].promise == st.promise {
				return len(m.calls) - i - 1 + st.depth, true
			}
		}
	}
	return 0, false
}

// park reports a stop and waits for the controller to say how to go on.
func (d *Debugger) park(m *Machine, info StopInfo) error {
	m.out.Flush()
	d.pauseReq.Store(false)
	d.mu.Lock()
	d.parked, d.stop = true, info
	d.mu.Unlock()
	d.events <- DebugEvent{Stop: &info}
	mode := <-d.resume
	if mode == terminate {
		return ErrTerminated
	}
	return nil
}

// atYield is the pause check of YIELD, which runs once per step budget, and of
// every resume of an awaiting fiber.
//
// ponytail: Pause only lands at a YIELD (a program with async code), at an
// await's resume, or at the next patched line; a purely synchronous loop with no breakpoint cannot be
// paused. Add a periodic check to the fast loop only if that matters, which it
// would charge to every run.
func (d *Debugger) atYield(m *Machine) error {
	if d.pauseReq.Load() {
		return d.park(m, StopInfo{Reason: "pause", Thread: m.cur.id})
	}
	return nil
}

// onError runs before an error is unwound, with the throwing frames intact.
func (d *Debugger) onError(m *Machine, err error) error {
	d.mu.Lock()
	mode := d.exc
	d.mu.Unlock()
	if mode == ExceptNone {
		return nil
	}
	var text string
	switch e := err.(type) {
	case *thrown:
		if kindOf(e.value) == KindGen {
			return nil // a generator being closed is no error
		}
		text = firstLine(Inspect(e.value))
	case *Trap:
		text = e.Kind + ": " + e.Detail
	default:
		return nil
	}
	catcher := m.willCatch(err)
	if mode == ExceptUncaught && catcher != nil {
		return nil
	}
	if mode == ExceptAll && catcher != nil && m.inLibrary(catcher) {
		return nil // the library handled its own error: not the user's business
	}
	return d.park(m, StopInfo{Reason: "exception", Thread: m.cur.id, Text: text})
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// inLibrary says whether fn is library code (@std or a prelude).
func (m *Machine) inLibrary(fn *Function) bool {
	file, _, _ := fn.PosColAt(0)
	name := ""
	if int(file) < len(m.prog.Files) {
		name = m.prog.Files[file]
	}
	return name == "" || strings.HasPrefix(name, "@std/")
}

// willCatch returns the function of the first frame of the running fiber that
// has a handler for err, or is an async frame, which turns it into a
// rejection; nil when nothing does.
//
// ponytail: an async frame counts as catching, so `uncaught` does not stop on
// a throw that becomes an unhandled rejection; telling needs the promise's
// reactions at throw time.
func (m *Machine) willCatch(err error) *Function {
	var shape *Shape
	switch e := err.(type) {
	case *thrown:
		if o, ok := tryObj(e.value); ok {
			shape = o.Shape
		}
	case *Trap:
		idx, ok := m.errorClasses[e.Kind]
		if !ok {
			if idx, ok = m.errorClasses[KindError]; !ok {
				return nil
			}
		}
		shape = m.shapes[idx]
	}
	for i := len(m.calls) - 1; i >= 0; i-- {
		f := &m.calls[i]
		at := uint32(max(0, f.pc-1))
		for _, h := range f.fn.Handlers {
			if at >= h.StartPC && at < h.EndPC && (h.TypeIndex == 0 || (shape != nil && shape.isA(int(h.TypeIndex)))) {
				return f.fn
			}
		}
		if f.promise != nil {
			return f.fn
		}
	}
	return nil
}

// frameID packs a fiber id and a frame's index from the bottom of its call
// stack, so the id stays the same while the program is parked.
func frameID(fiber, idx int) int { return fiber<<16 | idx }

func (d *Debugger) fiber(id int) *Fiber {
	if d.m.cur != nil && d.m.cur.id == id {
		return d.m.cur
	}
	for _, f := range d.m.fibers {
		if f.id == id {
			return f
		}
	}
	return nil
}

// fiberView is a fiber's call stack and operand stack: the machine's own for
// the running one, which keeps them in the machine.
func (m *Machine) fiberView(f *Fiber) ([]frame, []Value) {
	if f == m.cur {
		return m.calls, m.stack
	}
	return f.calls, f.stack
}

func (b *Breakpoint) String() string {
	return b.file + ":" + strconv.Itoa(b.Line) + fmt.Sprintf(" (#%d)", b.ID)
}

// sortedFibers lists the live fibers by id.
func (m *Machine) sortedFibers() []*Fiber {
	out := append([]*Fiber(nil), m.fibers...)
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// runGuarded is Machine.Run for the debugger's goroutine: a panic outside the
// interpreter loop (the scheduler, a completion) ends the program with an
// InternalError instead of killing the host.
func (d *Debugger) runGuarded() (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = d.m.internalFault(r)
		}
	}()
	return d.m.Run()
}

package vm

import (
	"container/heap"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// Fibers and the scheduler (stage 12); see spec/concurrency.md.
//
// A fiber owns an operand stack and a call stack. The running fiber's two
// stacks live in Machine.stack, sp and calls, so the interpreter loop reads
// them without an indirection; every other fiber keeps its own in the Fiber.
// Switching copies three slice headers, never the stacks.

type fiberState uint8

const (
	fiberRunnable fiberState = iota
	fiberRunning
	fiberBlocked
	fiberDone
)

// Fiber is an independent execution context on the VM heap.
type Fiber struct {
	id    int
	state fiberState
	entry bool
	stack []Value
	sp    int
	calls []frame
	// promise is the Promise the fiber's root frame settles, if any;
	// awaiting is the one it is blocked on.
	promise  *Promise
	awaiting *Promise
	// mode is the AWAIT mode it is blocked in.
	mode byte
	// ctx is the legacy fiber-local value used by di; locals are the public,
	// named slots of tsv:context. Both are inherited by child fibers.
	ctx    Value
	locals map[string]Value
	// tag is the test that started the fiber, plus one (0 for none): the test
	// runner blames a fault on it (see Machine.fault).
	tag int
}

// errSuspend leaves exec when the running fiber stopped at a suspension
// point: its state is already recorded.
var errSuspend = errors.New("fiber suspended")

// AWAIT modes (its immediate).
const (
	// AwaitValue yields the value, or throws the rejection.
	AwaitValue = 0
	// AwaitSettle pushes nothing and never throws: the library reads the
	// outcome with natives. It is what `then` and the combinators are
	// written with.
	AwaitSettle = 1
)

func (m *Machine) newFiber() *Fiber {
	m.nextFiber++
	f := &Fiber{id: m.nextFiber}
	if m.cur != nil {
		f.ctx, f.tag = m.cur.ctx, m.cur.tag
		f.locals = m.cur.locals
	}
	m.fibers = append(m.fibers, f)
	return f
}

// enter makes f the running fiber.
func (m *Machine) enter(f *Fiber) {
	m.cur = f
	m.stack, m.sp, m.calls = f.stack, f.sp, f.calls
	f.state = fiberRunning
	m.steps = 0
}

// leave stores the running fiber's stacks back into it.
func (m *Machine) leave() {
	f := m.cur
	f.stack, f.sp, f.calls = m.stack, m.sp, m.calls
	m.cur, m.stack, m.sp, m.calls = nil, nil, 0, nil
}

// finish ends the running fiber.
func (m *Machine) finish() {
	f := m.cur
	m.leave()
	f.state = fiberDone
	f.stack, f.calls = nil, nil
	kept := m.fibers[:0]
	for _, x := range m.fibers {
		if x != f {
			kept = append(kept, x)
		}
	}
	clear(m.fibers[len(kept):])
	m.fibers = kept
}

// drive runs the running fiber, starting from a pending error (a rejection
// to throw) or from its pc, until it suspends, ends or fails for good. Only
// an error that ends the program is returned.
func (m *Machine) drive(err error) error {
	for {
		if err == nil {
			err = m.safeExec()
		}
		switch {
		case err == nil:
			m.finish()
			return nil
		case err == errSuspend:
			m.leave()
			return nil
		}
		if m.dbg != nil && err != errSuspend {
			if derr := m.dbg.onError(m, err); derr != nil {
				m.leave()
				return derr
			}
		}
		resumed, ferr := m.unwind(err)
		switch {
		case resumed:
			// A handler may sit before the code that threw: a loop through
			// try/catch has no backward jump to check.
			if m.spinning() {
				m.leave()
				return ErrInterrupted
			}
			err = nil
		case ferr != nil:
			m.leave()
			return ferr
		default: // the fiber's own promise took the error
			m.finish()
			return nil
		}
	}
}

// safeExec is exec with a typed-read mismatch (kindMismatch) turned into a
// TypeError trap, so a bug never crashes the host, and any other Go runtime
// error (an index out of range, a nil dereference) into an InternalError that
// ends the program with a stack trace (see InternalError). Defence in depth:
// the checker and the verifier are the real guarantee.
func (m *Machine) safeExec() (err error) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		switch x := r.(type) {
		case kindMismatch:
			err = m.trapKind(KindTypeError, "%s", string(x))
		default: // a runtime.Error or a panic("...") of a stdlib helper
			err = m.internalFault(r)
		}
	}()
	return m.exec()
}

// InternalError ends the program when the host itself failed while running
// it: a Go runtime error the verifier should have made impossible. It is a
// VM bug or an image crafted to provoke one, so it is not an exception the
// program can catch, it stops every fiber (the run returns it), and the
// command line exits with status 1.
type InternalError struct {
	Detail string
	Frames []TraceEntry
}

func (e *InternalError) Error() string {
	var sb strings.Builder
	sb.WriteString("internal error: ")
	sb.WriteString(e.Detail)
	sb.WriteString("\n\t(this is a bug in the VM or a malicious image; the program was stopped)")
	for _, f := range e.Frames {
		fmt.Fprintf(&sb, "\n\tat %s", f)
	}
	return sb.String()
}

func (m *Machine) internalFault(r any) *InternalError {
	return &InternalError{Detail: fmt.Sprint(r), Frames: m.trace()}
}

// resume continues a suspended fiber with the outcome of what it awaited.
func (m *Machine) resume(f *Fiber, p *Promise) error {
	m.enter(f)
	f.awaiting = nil
	switch {
	case f.mode == AwaitSettle:
		// settle pushes nothing: its result is void.
	case p.state == promiseRejected:
		m.fillStack(p.value)
		return m.drive(&thrown{value: p.value})
	default:
		m.push(p.value)
	}
	if m.dbg != nil {
		// A loop whose body awaits has no YIELD: the resume is where a pause lands.
		if err := m.dbg.atYield(m); err != nil {
			m.leave()
			return err
		}
	}
	return m.drive(nil)
}

// startFiber creates a fiber that runs c with args. p is the promise its
// root frame settles; a call of an async closure with no promise given
// makes its own.
func (m *Machine) startFiber(c *Closure, args []Value, p *Promise) *Fiber {
	f := m.newFiber()
	if p == nil && c.Fn.Async {
		p = m.newPromise()
	}
	n := int(c.Fn.LocalCount)
	f.stack = make([]Value, n, n+int(c.Fn.MaxStack))
	copy(f.stack, args)
	f.sp = n
	f.calls = []frame{{fn: c.Fn, base: n, up: c.Up, promise: p}}
	f.promise = p
	f.state = fiberRunnable
	return f
}

// run executes a fiber that was never run.
func (m *Machine) run(f *Fiber) error {
	m.enter(f)
	return m.drive(nil)
}

// suspend is AWAIT. When the current frame is an async one called
// from another frame, only it moves to a fiber of its own and the caller
// goes on with the call's promise, as in JavaScript; otherwise the whole
// running fiber blocks and errSuspend is returned. Only an async frame
// awaits, so the top frame is the one that moves.
func (m *Machine) suspend(on *Promise, mode byte) error {
	f := m.cur
	// The frames that move are the awaiting async frame and, above it, the
	// generator frames of an async generator body it resumed: only those can
	// sit between an async frame and the `await`.
	ai := len(m.calls) - 1
	for ai > 0 && m.calls[ai].promise == nil && m.calls[ai].gen != nil {
		ai--
	}
	split := ai > 0 && m.calls[ai].promise != nil
	if split {
		root := m.calls[ai]
		nf := m.newFiber()
		// The window (locals and operands) of those frames moves to the new
		// fiber, rebased to start at 0.
		nf.stack = append([]Value(nil), m.stack[root.lbase:m.sp]...)
		nf.sp = len(nf.stack)
		moved := append([]frame(nil), m.calls[ai:]...)
		for i := range moved {
			moved[i].lbase -= root.lbase
			moved[i].base -= root.lbase
			moved[i].ret -= root.lbase
		}
		moved[0].ret = 0
		nf.calls = moved
		nf.promise = root.promise
		m.sp = root.ret
		m.calls = m.calls[:ai]
		m.push(Ref(root.promise))
		f = nf
	}
	f.state, f.awaiting, f.mode = fiberBlocked, on, mode
	if on.state == promisePending {
		on.reactions = append(on.reactions, reaction{fiber: f})
	} else {
		m.enqueue(job{kind: jobWake, fiber: f, q: on})
	}
	if split {
		return nil
	}
	return errSuspend
}

// yield is YIELD, which the compiler puts at the top of every loop that has
// no await. Once the fiber used up its step budget the clock ticks (a virtual
// clock advances one millisecond, so a loop that reads the time ends). It
// never lets timers or microtasks run: a macrotask runs to completion, as in
// JavaScript, so the budget changes nothing a program computes.
func (m *Machine) yield() error {
	if m.steps >= m.budget {
		m.steps = 0
		if m.interrupt != nil && m.interrupt.Load() {
			return ErrInterrupted
		}
		if m.dbg != nil {
			if err := m.dbg.atYield(m); err != nil {
				return err
			}
		}
		m.clock.Tick()
	}
	return nil
}

// --- timers ---

type timer struct {
	id       int
	due      float64
	seq      int
	cb       *Closure
	ctx      Value   // the legacy fiber context of whoever armed the timer
	locals   map[string]Value
	tag      int     // the test that armed it, as Fiber.tag
	interval float64 // > 0 for setInterval
	index    int
}

type timerHeap []*timer

func (h timerHeap) Len() int { return len(h) }
func (h timerHeap) Less(i, j int) bool {
	if h[i].due != h[j].due {
		return h[i].due < h[j].due
	}
	return h[i].seq < h[j].seq
}
func (h timerHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}
func (h *timerHeap) Push(x any) {
	t := x.(*timer)
	t.index = len(*h)
	*h = append(*h, t)
}
func (h *timerHeap) Pop() any {
	old := *h
	t := old[len(old)-1]
	*h = old[:len(old)-1]
	return t
}

// addTimer registers cb to run after ms milliseconds, repeatedly when
// repeat. Like Node, a delay under 1 ms (or NaN) is 1 ms, so timeouts of 0
// and 1 keep their order of creation.
func (m *Machine) addTimer(cb *Closure, ms float64, repeat bool) int {
	if !(ms >= 1) || ms > math.MaxInt32 { // Node: NaN, < 1 and > 2^31-1 all mean 1 ms
		ms = 1
	}
	m.nextTimer++
	t := &timer{id: m.nextTimer, due: m.clock.Now() + ms, seq: m.nextTimer, cb: cb}
	if m.cur != nil {
		t.ctx, t.tag = m.cur.ctx, m.cur.tag
		t.locals = m.cur.locals
	}
	if repeat {
		t.interval = ms
	}
	m.timerIDs[t.id] = t
	heap.Push(&m.timers, t)
	return t.id
}

func (m *Machine) clearTimer(id int) {
	if t, ok := m.timerIDs[id]; ok {
		heap.Remove(&m.timers, t.index)
		delete(m.timerIDs, id)
	}
}

// fireTimer runs the earliest timer's callback in a fiber of its own.
func (m *Machine) fireTimer() error {
	t := heap.Pop(&m.timers).(*timer)
	if t.interval > 0 {
		// Armed again before the callback runs, so that clearInterval
		// inside it cancels the next round.
		m.nextTimer++
		t.due, t.seq = m.clock.Now()+t.interval, m.nextTimer
		heap.Push(&m.timers, t)
	} else {
		delete(m.timerIDs, t.id)
	}
	f := m.startFiber(t.cb, nil, nil)
	f.ctx, f.tag = t.ctx, t.tag
	f.locals = t.locals
	if err := m.run(f); err != nil && !m.fault(err, f, f.tag) {
		return err
	}
	return nil
}

// --- the event loop ---

// afterTurn runs the microtask queue dry and then reports an unhandled
// rejection: what Node does after every macrotask.
func (m *Machine) afterTurn() error {
	if err := m.drainMicro(); err != nil {
		return err
	}
	return m.checkUnhandled()
}

// eventLoop runs until nothing can make progress. Each pass drains the
// microtasks, then takes one thing: the host completions that arrived, else
// the earliest due timer, else it waits for the next timer or completion.
func (m *Machine) eventLoop() error {
	for {
		if m.interrupt != nil && m.interrupt.Load() {
			return ErrInterrupted
		}
		if err := m.afterTurn(); err != nil {
			return err
		}
		if m.drainCompletions() || len(m.pendingSignals) > 0 {
			if err := m.runSignals(); err != nil {
				return err
			}
			continue
		}
		if len(m.timers) > 0 && m.timers[0].due <= m.clock.Now() {
			if err := m.fireTimer(); err != nil {
				return err
			}
			continue
		}
		due := math.Inf(1)
		if len(m.timers) > 0 {
			due = m.timers[0].due
		}
		var io <-chan func(*Machine)
		if m.pendingIO > 0 || m.net.listening > 0 || m.awaitsSignal() || (m.dev && len(m.timers) > 0) {
			io = m.completions
		}
		if io != nil && len(m.timers) == 0 && m.onlyLocalIO() {
			// Every pending operation waits for a peer inside this program.
			// Data from a peer that already wrote is on its way through the
			// kernel, so give it a moment before concluding nobody can send.
			select {
			case fn := <-m.completions:
				fn(m)
				continue
			case <-time.After(localGrace):
				io = nil
			}
		}
		if io == nil && len(m.timers) == 0 {
			// Nothing can wake anybody. Blocked helpers left behind once the
			// entry fiber finished (the losers of a race) are not an error,
			// as in Node; the entry fiber blocked is.
			for _, f := range m.fibers {
				if f.entry && f.state == fiberBlocked {
					return m.deadlock()
				}
			}
			return nil
		}
		// About to block: show what the program printed so far, so a server
		// that logs "listening" is seen while it runs, not at exit.
		m.out.Flush()
		if fn := m.clock.WaitUntil(due, io); fn != nil {
			fn(m)
		}
	}
}

// drainCompletions applies the host completions already queued, reporting
// whether there were any.
func (m *Machine) drainCompletions() bool {
	applied := false
	for {
		select {
		case fn := <-m.completions:
			fn(m)
			applied = true
		default:
			return applied
		}
	}
}

// beginAsync starts a host operation: it returns the pending promise to hand
// back from the native, and the function the host goroutine calls, once, with
// the outcome. The completion is queued and applied by the scheduler between
// turns, so the heap is never touched from another goroutine; a value passed
// to done must therefore be a plain Go value, which hostValue converts.
func (m *Machine) beginAsync() (*Promise, doneVal) {
	p, finish := m.beginAsyncWith(false)
	return p, func(v any, err error) {
		finish(func(m *Machine) (Value, error) { return m.hostValue(v), err })
	}
}

// doneFn and doneVal are the completion functions beginAsyncWith and
// beginAsync hand out. Their run method starts the host goroutine (or job)
// with a recover: a panic in host code (a bug, or an image that got a native
// to read an argument it does not hold) rejects the promise with an internal
// error instead of killing the process, and a completion that was already
// delivered is not delivered twice.
type doneFn func(func(*Machine) (Value, error))
type doneVal func(any, error)

func hostPanic(r any) error {
	return plainError(KindError, "internal error in a host operation (a VM bug or a malicious image): %v", r)
}

// guard wraps fn so that a panic rejects the promise.
func (d doneFn) guard(fn func()) func() {
	return func() {
		defer func() {
			if r := recover(); r != nil {
				err := hostPanic(r)
				d(func(*Machine) (Value, error) { return Null, err })
			}
		}()
		fn()
	}
}

// run runs fn on a new goroutine, guarded.
func (d doneFn) run(fn func()) { go d.guard(fn)() }

// run runs fn on a new goroutine; a panic rejects the promise.
func (d doneVal) run(fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				d(nil, hostPanic(r))
			}
		}()
		fn()
	}()
}

// beginAsyncWith is beginAsync for a host operation whose outcome needs the
// heap or the VM's own tables to be built: the goroutine hands finish a
// function that runs on the scheduler's turn and returns the value or error
// the promise settles with. local marks an operation that only a peer inside
// this program can complete (a read from a socket connected to one of our own
// listeners), which the loop tells apart from real I/O when it looks for a
// deadlock (spec/concurrency.md section 7). A goroutine that finishes after
// the program ended gives up instead of blocking on a queue nobody drains.
func (m *Machine) beginAsyncWith(local bool) (*Promise, doneFn) {
	p := m.newPromise()
	m.pendingIO++
	if local {
		m.pendingLocal++
	}
	m.ioPromises[p] = struct{}{}
	var once sync.Once
	return p, func(build func(*Machine) (Value, error)) {
		once.Do(func() { m.deliver(p, local, build) })
	}
}

// deliver queues the completion of an asynchronous operation.
func (m *Machine) deliver(p *Promise, local bool, build func(*Machine) (Value, error)) {
	select {
	case m.completions <- func(m *Machine) {
		m.pendingIO--
		if local {
			m.pendingLocal--
		}
		delete(m.ioPromises, p)
		v, err := buildGuarded(m, build)
		if err != nil {
			m.reject(p, m.errorFor(err))
			return
		}
		m.resolve(p, v)
	}:
	case <-m.quit:
	}
}

// buildGuarded runs a completion's builder on the scheduler's turn; a panic
// in it (it reads host values and builds heap values) rejects the promise.
func buildGuarded(m *Machine, build func(*Machine) (Value, error)) (v Value, err error) {
	defer func() {
		if r := recover(); r != nil {
			v, err = Null, hostPanic(r)
		}
	}()
	return build(m)
}

// awaitsSignal reports whether the loop should also wait for a signal: some
// handler is registered and something is pending that it may settle or cut
// short, that is a timer or a blocked entry fiber. A virtual clock never
// waits for a signal while a timer is pending, so a test that injects one does
// it before Run or while the program waits on nothing else.
func (m *Machine) awaitsSignal() bool {
	if len(m.handlers) == 0 {
		return false
	}
	if len(m.timers) > 0 {
		_, virtual := m.clock.(*VirtualClock)
		return !virtual
	}
	for _, f := range m.fibers {
		if f.entry && f.state == fiberBlocked {
			return true
		}
	}
	return false
}

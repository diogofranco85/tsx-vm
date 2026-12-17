package vm

import "fmt"

// Promises (stage 12); see spec/concurrency.md section 4.

type promiseState uint8

const (
	promisePending promiseState = iota
	promiseFulfilled
	promiseRejected
)

// reaction is what a settling promise wakes: a fiber blocked on it, or a
// promise that adopted it. They share one list so they run in the order they
// were attached, as JavaScript's reactions do.
type reaction struct {
	fiber  *Fiber
	target *Promise
}

// Promise is the runtime form of every Promise<T>. It is a heap value
// because AWAIT has to inspect it.
type Promise struct {
	gcHeader
	state promiseState
	value Value
	// locked: resolve or reject was called, even if the promise is still
	// pending because it adopts another one. Later calls are ignored.
	locked bool
	// handled: somebody awaits it or adopted it, so a rejection is not
	// unhandled.
	handled   bool
	reactions []reaction
	// site is where the promise was created, for the deadlock report; label
	// says what it stands for ("channel jobs (receive)"), when set.
	site  TraceEntry
	label string
	// tag is the test that created it, as Fiber.tag.
	tag int
}

// newPromise allocates a pending promise created at the current position.
func (m *Machine) newPromise() *Promise {
	p := &Promise{site: m.creationSite()}
	if m.cur != nil {
		p.tag = m.cur.tag
	}
	m.heap.register(Ref(p))
	return p
}

// creationSite is the innermost frame that has a source line; a library
// helper has none, and the user's call into it is what matters.
func (m *Machine) creationSite() TraceEntry {
	var first *TraceEntry
	for i := len(m.calls) - 1; i >= 0; i-- {
		f := m.calls[i]
		e := m.entryOf(f.fn, f.pc, false)
		if e.Line != 0 {
			return e
		}
		if first == nil {
			first = &e
		}
	}
	if first != nil {
		return *first
	}
	return TraceEntry{Function: "<host>"}
}

type jobKind uint8

const (
	// jobWake resumes the fiber blocked on q.
	jobWake jobKind = iota
	// jobStart runs a fiber that was never run (SPAWN).
	jobStart
	// jobAdopt makes p follow q: JavaScript's NewPromiseResolveThenableJob.
	jobAdopt
	// jobSettleFrom settles p with the outcome of the settled q.
	jobSettleFrom
)

// job is one entry of the microtask queue.
type job struct {
	kind  jobKind
	fiber *Fiber
	p, q  *Promise
}

func (m *Machine) enqueue(j job) { m.micro = append(m.micro, j) }

// resolve is the promise's resolve function: a plain value fulfills it, a
// promise makes it adopt that promise's state (two microtask hops, as in
// JavaScript). A promise already resolved ignores it.
func (m *Machine) resolve(p *Promise, v Value) {
	if p.locked {
		return
	}
	p.locked = true
	if kindOf(v) != KindPromise {
		m.settle(p, promiseFulfilled, v)
		return
	}
	q := asPromise(v)
	if q == p {
		m.settle(p, promiseRejected, m.errorValue(KindTypeError, "chaining cycle detected for promise"))
		return
	}
	m.enqueue(job{kind: jobAdopt, p: p, q: q})
}

// reject is the promise's reject function.
func (m *Machine) reject(p *Promise, err Value) {
	if p.locked {
		return
	}
	p.locked = true
	m.settle(p, promiseRejected, err)
}

// errorValue builds an Error of a kind the way a trap would.
func (m *Machine) errorValue(kind, detail string) Value {
	return m.errorFor(&kindError{kind: kind, msg: detail})
}

// errorFor builds the Error a host error becomes: of its class, with its
// code, and the trace of where the scheduler is now.
func (m *Machine) errorFor(err error) Value {
	t := &Trap{Kind: errorKind(err), Detail: err.Error(), Code: codeOf(err), Frames: m.trace()}
	t.DbKind, t.DbState = dbKindOf(err)
	if o := m.materialize(t); o != nil {
		return Ref(o)
	}
	return Null
}

// hostValue turns what a host goroutine produced into a VM value: the
// goroutine must not allocate on the VM heap, so it hands over plain Go
// values, which become VM values here, on the scheduler's own turn. It is the
// one boundary where an untyped Go value enters; code that knows the type
// calls strsValue, numsValue or bytesValue directly.
func (m *Machine) hostValue(v any) Value {
	switch x := v.(type) {
	case nil:
		return Null
	case bool:
		return Bool(x)
	case string:
		return Str(x)
	case []string:
		return m.strsValue(x)
	case []float64:
		return m.numsValue(x)
	case []byte:
		return m.bytesValue(x)
	}
	panic(fmt.Sprintf("vm: a host operation produced a %T", v))
}

// strsValue is a string[] built from host strings, registered on the heap.
func (m *Machine) strsValue(xs []string) Value {
	a := &Array{Elems: make([]Value, len(xs))}
	for i, s := range xs {
		a.Elems[i] = Str(s)
	}
	m.heap.register(Ref(a))
	return Ref(a)
}

// numsValue is a number[] built from host numbers, registered on the heap.
func (m *Machine) numsValue(xs []float64) Value {
	a := &Array{nums: append([]float64{}, xs...)}
	m.heap.register(Ref(a))
	return Ref(a)
}

// bytesValue is a Uint8Array over b, registered on the heap.
func (m *Machine) bytesValue(b []byte) Value {
	v := Ref(&Bytes{B: b})
	m.heap.register(v)
	return v
}

// settle fixes the outcome of a pending promise and schedules everything
// waiting on it. Nothing runs here: the woken fibers are queued, which keeps
// the code between two suspension points atomic.
func (m *Machine) settle(p *Promise, st promiseState, v Value) {
	if p.state != promisePending {
		return
	}
	p.state, p.value = st, v
	for _, r := range p.reactions {
		if r.fiber != nil {
			m.enqueue(job{kind: jobWake, fiber: r.fiber, q: p})
		} else {
			m.enqueue(job{kind: jobSettleFrom, p: r.target, q: p})
		}
	}
	p.reactions = nil
	if st == promiseRejected && !p.handled {
		m.unhandled = append(m.unhandled, p)
	}
}

// runJob executes one microtask.
func (m *Machine) runJob(j job) error {
	switch j.kind {
	case jobWake:
		return m.resume(j.fiber, j.q)
	case jobStart:
		return m.run(j.fiber)
	case jobAdopt:
		j.q.handled = true
		if j.q.state == promisePending {
			j.q.reactions = append(j.q.reactions, reaction{target: j.p})
		} else {
			m.enqueue(job{kind: jobSettleFrom, p: j.p, q: j.q})
		}
	case jobSettleFrom:
		m.settle(j.p, j.q.state, j.q.value)
	}
	return nil
}

// drainMicro runs microtasks until the queue is empty.
func (m *Machine) drainMicro() error {
	for len(m.micro) > 0 {
		// A chain of microtasks that feeds itself never reaches the event loop.
		if m.interrupt != nil && m.interrupt.Load() {
			return ErrInterrupted
		}
		j := m.micro[0]
		m.micro[0] = job{}
		m.micro = m.micro[1:]
		if err := m.runJob(j); err != nil && !m.fault(err, j.fiber, jobTag(j)) {
			return err
		}
	}
	m.micro = nil
	return nil
}

// checkUnhandled reports a rejection nobody handled by the time the
// microtask queue emptied, as Node does: the error with the trace of its
// original throw, and exit code 1.
func (m *Machine) checkUnhandled() error {
	for _, p := range m.unhandled {
		if p.handled {
			continue
		}
		var err error = &Uncaught{Value: p.value}
		if o, ok := tryObj(p.value); ok && m.origins[o] != nil {
			err = m.origins[o]
		}
		if m.fault(err, nil, p.tag) {
			p.handled = true
			continue
		}
		return err
	}
	m.unhandled = nil
	return nil
}

// inspectPromise prints a promise like Node: Promise { <pending> },
// Promise { 1 }, Promise { <rejected> Error: x }.
//
// ponytail: a fulfilled Promise<void> prints `Promise { null }` (Node says
// undefined) and a rejection shows the error's header, not its stack.
func inspectPromise(p *Promise, path []Value) string {
	switch p.state {
	case promisePending:
		return "Promise { <pending> }"
	case promiseFulfilled:
		return "Promise { " + inspectNested(p.value, path) + " }"
	}
	if o, ok := tryObj(p.value); ok && isError(o.Shape) {
		return "Promise { <rejected> " + errorHeader(o) + " }"
	}
	return "Promise { <rejected> " + inspectNested(p.value, path) + " }"
}

// Deadlock is the error of a program whose fibers are all blocked.
type Deadlock struct{ Report string }

func (d *Deadlock) Error() string { return d.Report }

// deadlock describes every blocked fiber: where it waits and where the
// promise it waits for was created (spec/concurrency.md section 7).
func (m *Machine) deadlock() error {
	report := "deadlock: every fiber is blocked and nothing can make progress"
	if m.pendingLocal > 0 {
		report += fmt.Sprintf("\n  %d socket read(s) wait for a peer in this same program, which has nothing left to send", m.pendingLocal)
	}
	for _, f := range m.fibers {
		if f.state != fiberBlocked {
			continue
		}
		label := ""
		if f.entry {
			label = " (entry)"
		}
		site := TraceEntry{Function: "<unknown>"}
		what := "a promise"
		if f.awaiting != nil {
			site = f.awaiting.site
			if f.awaiting.label != "" {
				what = f.awaiting.label
			}
		}
		report += fmt.Sprintf("\n  fiber #%d%s awaiting %s created at %s", f.id, label, what, site)
		for i := len(f.calls) - 1; i >= 0; i-- {
			fr := f.calls[i]
			report += fmt.Sprintf("\n    at %s", m.entryOf(fr.fn, fr.pc, false))
		}
	}
	return &Deadlock{Report: report}
}

func (t TraceEntry) String() string {
	name := t.Function
	if t.Async {
		name = "async " + name
	}
	switch {
	case t.Line == 0:
		return name
	case t.File != "":
		return fmt.Sprintf("%s (%s:%d)", name, t.File, t.Line)
	}
	return fmt.Sprintf("%s (line %d)", name, t.Line)
}

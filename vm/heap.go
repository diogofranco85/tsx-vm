package vm

import (
	"fmt"
	"math/big"
)

// gcHeader is embedded in every heap value that carries identity: arrays,
// objects, closures and cells. marked is the mark bit of the collector and
// reg records that the heap's registry already holds the value.
type gcHeader struct {
	marked, reg bool
	// id is the identity hash of Hash.code, assigned on first use.
	id uint32
}

func (h *gcHeader) mark() bool {
	was := h.marked
	h.marked = true
	return !was
}

// header returns the header of a collectable pointer value, or nil.
func header(v Value) *gcHeader {
	switch kindOf(v) {
	case KindArray:
		return &asArr(v).gcHeader
	case KindObject:
		return &asObj(v).gcHeader
	case KindClosure:
		return &asClosure(v).gcHeader
	case KindCell:
		return &asCell(v).gcHeader
	case KindPromise:
		return &asPromise(v).gcHeader
	case KindBytes:
		return &asBytes(v).gcHeader
	}
	return nil
}

// Approximate sizes in bytes. They only need to be deterministic and
// monotonic in the amount of data, not match Go's real footprint.
const (
	slotSize     = 16
	arrayBase    = 32
	objectBase   = 32
	closureBase  = 32
	cellSize     = 48
	promiseSize  = 64
	bigBase      = 32
	minThreshold = 1 << 20
)

// Heap is the VM's own heap: the registry of every live array, object,
// closure, cell and bigint, plus the accounting that decides when a
// mark-and-sweep collection runs. A value the collector does not reach is
// dropped from the registry and poisoned (its contents are cleared), so a
// missed root fails loudly in tests instead of hiding behind Go's GC.
//
// ponytail: handles are Go pointers kept alive by this registry, not indexes
// into a flat arena, and strings stay Go strings; Go's allocator still backs
// the memory. Move to an arena of slots with a NaN-boxed Value when a
// benchmark asks for it.
type Heap struct {
	objs      []Value
	bigs      map[*big.Int]struct{}
	bigMarked map[*big.Int]struct{}
	work      []Value
	// live is the size after the last collection; since is what was
	// allocated after it.
	live, since int
	// limit is the memory limit in bytes, 0 for none. minGC is the smallest
	// allocation volume that triggers a collection.
	limit, minGC int

	stats GCStats
}

// GCStats is what `tsv run --gc-stats` prints.
type GCStats struct {
	Collections int
	Freed       int // objects and bigints swept, in total
	Live        int // bytes live after the last collection
	Peak        int // largest live+since seen
	Allocated   int // bytes allocated in total
}

func newHeap() *Heap {
	return &Heap{bigs: map[*big.Int]struct{}{}, minGC: minThreshold}
}

// Stats returns the collector's counters.
func (m *Machine) Stats() GCStats {
	s := m.heap.stats
	s.Live = m.heap.live
	return s
}

// SetGCThreshold sets the allocation volume, in accounted bytes, that
// triggers a collection; tests lower it to collect often.
func (m *Machine) SetGCThreshold(n int) { m.heap.minGC = n }

// SetMemoryLimit makes allocation past n live bytes throw
// RangeError("out of memory"); 0 removes the limit.
func (m *Machine) SetMemoryLimit(n int) { m.heap.limit = n }

// sizeOf is the accounted size of a heap value.
func sizeOf(v Value) int {
	switch kindOf(v) {
	case KindArray:
		return arrayBase + slotSize*len(asArr(v).Elems)
	case KindObject:
		return objectBase + slotSize*len(asObj(v).Fields)
	case KindClosure:
		return closureBase + slotSize*len(asClosure(v).Up)
	case KindCell:
		return cellSize
	case KindPromise:
		return promiseSize + slotSize*len(asPromise(v).reactions)
	case KindBytes:
		return bytesBase + len(asBytes(v).B)
	case KindBigint:
		return bigBase + 8*len(asBig(v).Bits())
	}
	return 0
}

func (h *Heap) track(n int) {
	h.since += n
	h.stats.Allocated += n
	if t := h.live + h.since; t > h.stats.Peak {
		h.stats.Peak = t
	}
}

// check runs after an instruction allocated and pushed its result, so every
// live value is a root (stack, frame or global) and a collection is safe. It
// collects when the allocation volume since the last collection passes the
// threshold, or when the limit is exceeded, and traps with
// RangeError("out of memory") if the heap is still over the limit.
func (m *Machine) check() error {
	h := m.heap
	if h.limit > 0 && h.live+h.since > h.limit {
		m.collect()
		if h.live+h.since > h.limit {
			return m.trapKind(KindRangeError, "out of memory")
		}
		return nil
	}
	if h.since >= max(h.minGC, h.live) {
		m.collect()
	}
	return nil
}

// The limit is checked after the fact for most instructions: when push, an
// unshift or a concat trips it, the mutation is already committed and the heap
// stays over the limit, so any later allocation traps again until the program
// drops enough data. fits (NEW_ARRAY, strings) refuses before allocating.
//
// fits is the check before allocating n bytes at once (NEW_ARRAY), with the
// operands still on the stack: it keeps a huge request from reaching the Go
// allocator when a limit is set.
func (m *Machine) fits(n int) error {
	h := m.heap
	if h.limit == 0 || h.live+h.since+n <= h.limit {
		return nil
	}
	m.collect()
	if h.live+h.since+n > h.limit {
		return m.trapKind(KindRangeError, "out of memory")
	}
	return nil
}

// fitsErr is fits for a native, which cannot trap itself: it returns the
// error the native should fail with.
func (m *Machine) fitsErr(n int) error {
	if m == nil { // native unit tests call natives without a machine
		return nil
	}
	h := m.heap
	if h.limit == 0 || h.live+h.since+n <= h.limit {
		return nil
	}
	m.collect()
	if h.live+h.since+n > h.limit {
		return rangeError("out of memory")
	}
	return nil
}

// register puts a freshly allocated value in the registry and accounts for
// it; a value a native hands back that is already registered (Array.at
// returning an element) is skipped.
func (h *Heap) register(v Value) { h.add(v, true) }

// add registers v; counted is false during a collection, which recomputes
// the live size itself and must not inflate the allocation counters.
func (h *Heap) add(v Value, counted bool) {
	acct := func(n int) {
		if counted {
			h.track(n)
		}
	}
	if kindOf(v) == KindBigint {
		b := asBig(v)
		if _, seen := h.bigs[b]; !seen {
			h.bigs[b] = struct{}{}
			acct(sizeOf(v))
		}
		return
	}
	if hd := header(v); hd != nil && !hd.reg {
		hd.reg = true
		h.objs = append(h.objs, v)
		acct(sizeOf(v))
	}
}

// pushAlloc registers a freshly allocated value, pushes it and runs the
// collector check. The value is on the stack by then, so it is a root.
func (m *Machine) pushAlloc(v Value) error {
	m.heap.register(v)
	m.push(v)
	return m.check()
}

// collect is a stop-the-world mark and sweep. Marking uses an explicit
// worklist, so a deep or cyclic structure never recurses on the host stack.
func (m *Machine) collect() {
	h := m.heap
	h.bigMarked = make(map[*big.Int]struct{}, len(h.bigs))
	work := h.work[:0]
	visit := func(v Value) {
		h.add(v, false) // a value a native built and nobody registered yet
		switch kindOf(v) {
		case KindArray, KindObject, KindClosure, KindCell, KindPromise:
			if header(v).mark() {
				work = append(work, v)
			}
		case KindBytes:
			asBytes(v).mark() // a leaf: it holds no references
		case KindBigint:
			h.bigMarked[asBig(v)] = struct{}{}
		}
	}
	scan := func(stack []Value, calls []frame) {
		for _, v := range stack {
			visit(v)
		}
		for i := range calls {
			f := &calls[i]
			// ponytail: every local slot is a root, including variables of
			// block scopes that already ended, until the slot is reused or
			// the frame returns. Add per-pc liveness maps if programs need a
			// tighter bound.
			for _, v := range f.locals {
				visit(v)
			}
			for _, v := range f.up {
				visit(v)
			}
			if f.promise != nil {
				visit(Ref(f.promise))
			}
		}
	}
	// The running fiber's stacks are in the machine; every other fiber, live
	// or blocked, keeps its own. A blocked fiber is also reachable through
	// the promise it awaits, but a deadlocked one is not, and still must
	// survive to be reported.
	scan(m.stack[:m.sp], m.calls)
	for _, fb := range m.fibers {
		if fb == m.cur {
			continue
		}
		scan(fb.stack[:fb.sp], fb.calls)
		if fb.promise != nil {
			visit(Ref(fb.promise))
		}
		if fb.awaiting != nil {
			visit(Ref(fb.awaiting))
		}
	}
	for _, j := range m.micro {
		for _, p := range []*Promise{j.p, j.q} {
			if p != nil {
				visit(Ref(p))
			}
		}
	}
	for _, p := range m.unhandled {
		visit(Ref(p))
	}
	for p := range m.ioPromises {
		visit(Ref(p))
	}
	for _, t := range m.timers {
		visit(Ref(t.cb))
	}
	for _, hs := range m.handlers {
		for _, c := range hs {
			visit(Ref(c))
		}
	}
	for _, c := range m.pendingSignals {
		visit(Ref(c))
	}
	m.net.roots(visit)
	for _, v := range m.globals {
		visit(v)
	}
	for _, c := range m.plain {
		visit(Ref(c))
	}
	for len(work) > 0 {
		v := work[len(work)-1]
		work = work[:len(work)-1]
		switch kindOf(v) {
		case KindArray:
			for _, e := range asArr(v).Elems {
				visit(e)
			}
		case KindObject:
			for _, e := range asObj(v).Fields {
				visit(e)
			}
		case KindClosure:
			for _, e := range asClosure(v).Up {
				visit(e)
			}
		case KindCell:
			visit(asCell(v).V)
		case KindPromise:
			x := asPromise(v)
			visit(x.value)
			for _, r := range x.reactions {
				if r.target != nil {
					visit(Ref(r.target))
				}
			}
		}
	}
	h.work = work[:0]
	m.sweep()
}

// sweep drops every unmarked value from the registry, clears the mark bits
// of the survivors and recomputes the live size.
func (m *Machine) sweep() {
	h := m.heap
	// An Error made from a trap that died no longer needs its trap.
	for o := range m.origins {
		if !o.marked {
			delete(m.origins, o)
		}
	}
	live, freed := 0, 0
	kept := h.objs[:0]
	for _, v := range h.objs {
		if hd := header(v); hd.marked {
			hd.marked = false
			live += sizeOf(v)
			kept = append(kept, v)
		} else {
			freed++
			poison(v)
		}
	}
	clear(h.objs[len(kept):])
	h.objs = kept
	for b := range h.bigs {
		if _, ok := h.bigMarked[b]; ok {
			live += sizeOf(Big(b))
			continue
		}
		delete(h.bigs, b)
		freed++
	}
	h.bigMarked = nil
	h.live, h.since = live, 0
	h.stats.Collections++
	h.stats.Freed += freed
}

// poison clears a dead value so that a root the collector missed shows up
// as a crash or an empty value in tests.
func poison(v Value) {
	switch kindOf(v) {
	case KindArray:
		asArr(v).Elems = nil
	case KindObject:
		asObj(v).Fields = nil
	case KindClosure:
		asClosure(v).Up = nil
	case KindCell:
		asCell(v).V = Null
	case KindPromise:
		x := asPromise(v)
		x.value, x.reactions = Null, nil
	case KindBytes:
		asBytes(v).B = nil
	}
}

// String is the line `tsv run --gc-stats` prints.
func (s GCStats) String() string {
	return fmt.Sprintf("gc: collections=%d freed=%d live=%dB peak=%dB allocated=%dB",
		s.Collections, s.Freed, s.Live, s.Peak, s.Allocated)
}

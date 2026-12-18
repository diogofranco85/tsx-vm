package vm

import (
	"math"
	"time"
)

// Clock is the scheduler's source of time, in milliseconds. Two
// implementations exist so that a test that waits five seconds runs
// instantly: the real clock sleeps, the virtual one jumps (spec/concurrency.md
// section 6). This is the only reason the clock is an interface.
type Clock interface {
	// Now is the time elapsed since the clock started.
	Now() float64
	// WaitUntil is called when nothing can run. It returns once time t was
	// reached (t may be +Inf) or, when io is not nil, once a host completion
	// arrived, which it returns. A virtual clock jumps to t at once; with
	// io it only waits for the completion, so the order of a completion and
	// a timer never depends on goroutine timing.
	WaitUntil(t float64, io <-chan func(*Machine)) func(*Machine)
	// Tick is called when a fiber used up its step budget: a virtual clock
	// advances one millisecond, so a loop that reads the time ends; the real
	// clock has nothing to do.
	Tick()
}

type realClock struct{ start time.Time }

// NewRealClock is the wall clock `tsv run` uses.
func NewRealClock() Clock { return &realClock{start: time.Now()} }

func (c *realClock) Now() float64 { return float64(time.Since(c.start)) / float64(time.Millisecond) }

func (c *realClock) WaitUntil(t float64, io <-chan func(*Machine)) func(*Machine) {
	var wake <-chan time.Time
	if !math.IsInf(t, 1) {
		timer := time.NewTimer(msDuration(t - c.Now()))
		defer timer.Stop()
		wake = timer.C
	}
	select {
	case fn := <-io:
		return fn
	case <-wake:
		return nil
	}
}

func (c *realClock) Tick() {}

// VirtualClock never sleeps: waiting for a timer moves it to the timer's
// due time. Every test of timers and fibers uses it.
type VirtualClock struct{ now float64 }

// NewVirtualClock starts a virtual clock at 0.
func NewVirtualClock() *VirtualClock { return &VirtualClock{} }

// Now is the virtual time.
func (c *VirtualClock) Now() float64 { return c.now }

const ioGraceMs = 1000

// WaitUntil jumps to t, or waits for a completion when io is given.
func (c *VirtualClock) WaitUntil(t float64, io <-chan func(*Machine)) func(*Machine) {
	if io != nil {
		if math.IsInf(t, 1) || t <= c.now {
			return <-io
		}
		// Real I/O is outstanding next to a timer: give the I/O a bounded
		// wall-clock wait (the timer's distance, at most ioGrace) and jump to
		// the timer if nothing arrived, so a peer that never answers cannot
		// hang a test that races it against a timeout.
		d := math.Min(t-c.now, ioGraceMs)
		timer := time.NewTimer(msDuration(d))
		defer timer.Stop()
		select {
		case fn := <-io:
			return fn
		case <-timer.C:
		}
	}
	if t > c.now {
		c.now = t
	}
	return nil
}

// Tick advances one millisecond.
func (c *VirtualClock) Tick() { c.now++ }

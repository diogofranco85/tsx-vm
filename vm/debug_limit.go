package vm

import (
	"fmt"
	"time"
)

// Bounding an evaluation (spec/debug.md). The sandbox that runs an expression
// has a private copy of its program with a BREAK patched over every function
// entry and every loop head (the target of a backward jump). Each hit counts
// against a budget and, every so often, against a wall clock, so a loop, a
// runaway recursion or a slow method ends with an error instead of hanging the
// debugger. The fast loop is not touched: this is the same BREAK case the
// debugger uses.
//
// ponytail: a single native call that never returns (nothing in the sandbox
// blocks: the clock is virtual and it has no permissions) is not interrupted;
// add a goroutine watchdog with Machine.interrupt if a native ever can.

// EvalLimits bounds one evaluation. A zero field takes its default.
type EvalLimits struct {
	Hits    int           // function entries plus loop iterations
	Timeout time.Duration // wall clock
}

// Defaults of EvalLimits.
const (
	DefaultEvalHits    = 5_000_000
	DefaultEvalTimeout = time.Second
)

func (l EvalLimits) orDefault() EvalLimits {
	if l.Hits <= 0 {
		l.Hits = DefaultEvalHits
	}
	if l.Timeout <= 0 {
		l.Timeout = DefaultEvalTimeout
	}
	return l
}

type evalLimit struct {
	orig     map[site]Opcode
	hits     int
	limits   EvalLimits
	deadline time.Time
}

// limit patches p's code and returns the state that judges the hits.
func newEvalLimit(p *Program, l EvalLimits) *evalLimit {
	l = l.orDefault()
	e := &evalLimit{orig: map[site]Opcode{}, limits: l, deadline: time.Now().Add(l.Timeout)}
	for _, fn := range p.Functions {
		e.patch(fn, 0)
		for pc := 0; pc < len(fn.Code); {
			ins, err := decode(fn.Code, pc)
			if err != nil {
				break
			}
			switch ins.Op {
			case OpJump, OpJumpIfFalse, OpJumpIfTrue, OpJumpIfNull, OpJumpIfNotNull:
				if t := int(ins.u32(0)); t <= pc {
					e.patch(fn, t)
				}
			}
			pc += ins.Size
		}
	}
	return e
}

func (e *evalLimit) patch(fn *Function, pc int) {
	k := site{fn, pc}
	if _, done := e.orig[k]; !done && pc < len(fn.Code) {
		e.orig[k] = Opcode(fn.Code[pc])
		fn.Code[pc] = byte(OpBreak)
	}
}

// hit is the BREAK case of a sandbox: it judges the budget and gives back the
// instruction that was patched over.
func (e *evalLimit) hit(f *frame) (Opcode, error) {
	e.hits++
	if e.hits > e.limits.Hits {
		return 0, fmt.Errorf("evaluation did not finish within %d steps", e.limits.Hits)
	}
	if e.hits&255 == 0 && time.Now().After(e.deadline) {
		return 0, fmt.Errorf("evaluation did not finish within %s", e.limits.Timeout)
	}
	return e.orig[site{f.fn, f.pc - 1}], nil
}

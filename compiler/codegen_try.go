package compiler

import (
	"github.com/diogofranco85/tsx-vm/vm"
)

// Exceptions and do-while (stage 10); see spec/bytecode.md, "Exceptions".
//
// A `finally` block is emitted once. Every way into it first records a
// pending completion in two scratch locals: kind (0 normal, 1 throw,
// 2 return, 3+n the n-th break or continue that leaves through it) and
// value (the thrown error or the returned value). After the block a
// dispatch resumes that completion: RETHROW, return (through the next
// enclosing finally, if any), the jump, or fall through. Code size is
// therefore linear in the nesting depth, never exponential.

// finallyCtx is a try statement with a finally whose try or catch block is
// being generated.
type finallyCtx struct {
	kind, value Ref
	// entries are the jumps into the finally block, patched once it is
	// placed.
	entries []int
	// jumps are the breaks and continues that leave through it, in kind
	// order; returns says some return does.
	jumps   []pendingJump
	returns bool
}

type pendingJump struct {
	loop    *loopCtx
	isBreak bool
}

// Completion kinds of finallyCtx.kind.
const (
	completeNormal = 0
	completeThrow  = 1
	completeReturn = 2
	completeJump   = 3
)

// newLoop starts a loop or switch context, remembering how many finally
// blocks enclose it, which a break or continue must run on its way out.
func (g *gen) newLoop(isSwitch bool) *loopCtx {
	return &loopCtx{isSwitch: isSwitch, finallies: len(g.finallies)}
}

// jumpOut emits a break or continue to loop, through the innermost finally
// between here and the loop, if any; that finally's dispatch continues the
// journey.
func (g *gen) jumpOut(loop *loopCtx, isBreak bool) error {
	if len(g.finallies) > loop.finallies {
		f := g.finallies[len(g.finallies)-1]
		f.jumps = append(f.jumps, pendingJump{loop: loop, isBreak: isBreak})
		return g.enterFinally(f, completeJump+len(f.jumps)-1)
	}
	at := g.emitJump(vm.OpJump)
	if isBreak {
		loop.breaks = append(loop.breaks, at)
	} else {
		loop.continues = append(loop.continues, at)
	}
	return nil
}

// returnOut returns, with the value on the stack unless the function is
// void, through the innermost finally if there is one.
func (g *gen) returnOut() error {
	if len(g.finallies) == 0 {
		if g.voidFn {
			g.emit(vm.OpRet)
			return nil
		}
		g.emit(vm.OpRetVal)
		g.pop(1)
		return nil
	}
	f := g.finallies[len(g.finallies)-1]
	f.returns = true
	if !g.voidFn {
		g.store(f.value)
	}
	return g.enterFinally(f, completeReturn)
}

// enterFinally records completion kind and jumps to f's finally block.
func (g *gen) enterFinally(f *finallyCtx, kind int) error {
	if err := g.pushNumber(float64(kind)); err != nil {
		return err
	}
	g.store(f.kind)
	f.entries = append(f.entries, g.emitJump(vm.OpJump))
	return nil
}

// throwStmt emits `throw e`.
func (g *gen) throwStmt(x *Throw) error {
	g.mark(x.Pos)
	if err := g.expr(x.Value); err != nil {
		return err
	}
	g.emit(vm.OpThrow)
	g.pop(1)
	return nil
}

// doWhile emits the body, then the condition, which jumps back while true.
func (g *gen) doWhile(x *DoWhile) error {
	top := g.loopTop()
	loop := g.newLoop(false)
	g.loops = append(g.loops, loop)
	if err := g.stmt(x.Body); err != nil {
		return err
	}
	g.loops = g.loops[:len(g.loops)-1]
	for _, at := range loop.continues {
		g.patch(at)
	}
	g.mark(x.Cond.Position())
	if err := g.expr(x.Cond); err != nil {
		return err
	}
	g.patchTo(g.emitJump(vm.OpJumpIfTrue), top)
	g.pop(1)
	for _, at := range loop.breaks {
		g.patch(at)
	}
	return nil
}

// tryStmt emits a try statement:
//
//	try:     <block> END_TRY [JUMP normal]
//	catch:   (error on the stack) store or POP, <catch block>
//	normal:  kind = 0, JUMP finally        (with a finally)
//	thrown:  value = error, kind = 1       (handler for try and catch)
//	finally: <finally block> dispatch
//
// Handlers are appended once the statement is done, so a nested try's come
// first: the table is innermost first, as the VM requires.
func (g *gen) tryStmt(x *Try) error {
	if g.stack != 0 {
		return g.errAt(x.Pos, "internal error: 'try' with %d operands on the stack", g.stack)
	}
	var fin *finallyCtx
	if x.Finally != nil {
		fin = &finallyCtx{kind: Ref{Slot: g.temp()}, value: Ref{Slot: g.temp()}}
		g.finallies = append(g.finallies, fin)
	}
	start := len(g.code)
	g.mark(x.Pos)
	if err := g.stmt(x.Block); err != nil {
		return err
	}
	g.emit(vm.OpEndTry)
	tryEnd := len(g.code)
	var handlers []vm.Handler
	if x.Catch != nil {
		skip := g.emitJump(vm.OpJump)
		handlers = append(handlers, vm.Handler{StartPC: uint32(start), EndPC: uint32(tryEnd), HandlerPC: uint32(len(g.code))})
		if err := g.catchBlocks(x); err != nil {
			return err
		}
		g.patch(skip)
	}
	if fin == nil {
		g.handlers = append(g.handlers, handlers...)
		return nil
	}
	if err := g.enterFinally(fin, completeNormal); err != nil {
		return err
	}
	protectedEnd := len(g.code)
	g.finallies = g.finallies[:len(g.finallies)-1]

	handlers = append(handlers, vm.Handler{StartPC: uint32(start), EndPC: uint32(protectedEnd), HandlerPC: uint32(len(g.code)), Finally: true})
	g.stack = 0
	g.push(1)
	g.store(fin.value)
	if err := g.pushNumber(completeThrow); err != nil {
		return err
	}
	g.store(fin.kind)
	for _, at := range fin.entries {
		g.patch(at)
	}
	g.mark(x.Finally.Pos)
	if err := g.stmt(x.Finally); err != nil {
		return err
	}
	g.handlers = append(g.handlers, handlers...)
	return g.dispatch(fin)
}

// catchBlocks emits the catch clauses: the handler pushed the error. One
// clause that catches everything takes it straight into its binding. With
// typed clauses the error is kept in a temp and tested (instanceof) against
// each clause in order; no match rethrows it, keeping its stack trace.
func (g *gen) catchBlocks(x *Try) error {
	g.stack = 0
	g.push(1)
	_, filter := g.info.Catches[x]
	if len(x.More) == 0 && !filter {
		g.mark(x.Catch.Pos)
		if err := g.enterScope(x.Catch); err != nil {
			return err
		}
		if x.Name != "" {
			g.store(g.info.Refs[x])
		} else {
			g.emit(vm.OpPop)
			g.pop(1)
		}
		return g.block(x.Catch)
	}
	tmp := Ref{Slot: g.temp()}
	g.store(tmp)
	type clause struct {
		key  Node
		name string
		body *Block
	}
	cls := []clause{{x, x.Name, x.Catch}}
	for _, m := range x.More {
		cls = append(cls, clause{m, m.Name, m.Body})
	}
	var ends []int
	all := false
	for _, cl := range cls {
		t, typed := g.info.Catches[cl.key]
		var next, hits []int
		if typed {
			parts := t.parts()
			for i, p := range parts {
				g.load(tmp)
				g.emitU32(vm.OpIsType, g.typeIndex(p))
				if i == len(parts)-1 {
					next = append(next, g.emitJump(vm.OpJumpIfFalse))
					g.pop(1)
				} else {
					hits = append(hits, g.emitJump(vm.OpJumpIfTrue))
					g.pop(1)
				}
			}
		}
		for _, h := range hits {
			g.patch(h)
		}
		g.mark(cl.body.Pos)
		if err := g.enterScope(cl.body); err != nil {
			return err
		}
		if cl.name != "" {
			g.load(tmp)
			g.store(g.info.Refs[cl.key])
		}
		if err := g.block(cl.body); err != nil {
			return err
		}
		ends = append(ends, g.emitJump(vm.OpJump))
		for _, n := range next {
			g.patch(n)
		}
		if !typed {
			all = true
			break
		}
	}
	if !all {
		g.load(tmp)
		g.emit(vm.OpRethrow)
		g.pop(1)
	}
	for _, e := range ends {
		g.patch(e)
	}
	return nil
}

// dispatch resumes the completion a finally block interrupted.
func (g *gen) dispatch(f *finallyCtx) error {
	when := func(kind int, then func() error) error {
		g.load(f.kind)
		if err := g.pushNumber(float64(kind)); err != nil {
			return err
		}
		g.emit(vm.OpEqNum)
		g.pop(1)
		skip := g.emitJump(vm.OpJumpIfFalse)
		g.pop(1)
		if err := then(); err != nil {
			return err
		}
		g.patch(skip)
		return nil
	}
	if err := when(completeThrow, func() error {
		g.load(f.value)
		g.emit(vm.OpRethrow)
		g.pop(1)
		return nil
	}); err != nil {
		return err
	}
	if f.returns {
		if err := when(completeReturn, func() error {
			if !g.voidFn {
				g.load(f.value)
			}
			return g.returnOut()
		}); err != nil {
			return err
		}
	}
	for i, j := range f.jumps {
		if err := when(completeJump+i, func() error { return g.jumpOut(j.loop, j.isBreak) }); err != nil {
			return err
		}
	}
	return nil
}

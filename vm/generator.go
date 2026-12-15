package vm

// Generators (stage 21); see spec/concurrency.md section 12.
//
// A generator is a heap value holding one suspended frame and its window of
// the operand stack. GEN_RESUME splices that frame onto the *resumer's* call
// stack (a copy of the window, not a host call), so the interpreter loop
// stays flat; GEN_YIELD and the end of the body lift it off again and leave a
// boolean (done) where the resumer's result goes. An `await` inside an async
// generator suspends the resumer's fiber like any other (suspend in fiber.go
// moves the async frame and the generator frame above it to a fiber of
// their own), so a generator needs no fiber, no scheduler entry and no
// state machine of its own.

type genState uint8

const (
	genFresh     genState = iota // never resumed: starts at pc 0
	genSuspended                 // stopped at a GEN_YIELD
	genRunning                   // its frame is on some fiber's call stack
	genDone                      // returned (out holds the value)
	genFailed                    // ended with a throw
)

// Gen is the runtime form of a generator body.
type Gen struct {
	gcHeader
	state genState
	fn    *Closure
	// stack is the saved window (locals and operands) of the frame; fr the
	// frame itself, pc included.
	stack []Value
	fr    frame
	// out carries the yielded or returned value from the body to the
	// library (Gen.take).
	out Value
	// ret is the value the generator completes with: the pending value of a
	// return(v) travelling through finally blocks, then the final value that
	// every later next() reports again. Kept apart from out so a yield in a
	// finally cannot overwrite it.
	ret Value
}

// Resume modes (GEN_RESUME's immediate).
const (
	GenNext   = 0
	GenReturn = 1
	GenThrow  = 2
)

const genBase = 96

func init() {
	register(map[string]NativeFunc{
		// new(body) makes a generator of a zero-parameter generator body.
		"Gen.new": func(m *Machine, a []Value) (Value, error) {
			c := asClosure(a[0])
			if !c.Fn.Gen || c.Fn.ParamCount != 0 {
				return Null, typeError("%q is not a generator body", c.Fn.Name)
			}
			g := &Gen{fn: c, stack: make([]Value, c.Fn.LocalCount)}
			g.fr = frame{fn: c.Fn, up: c.Up, base: int(c.Fn.LocalCount)}
			return Ref(g), nil
		},
		// take(g) hands over the value the body yielded or returned.
		"Gen.take": func(m *Machine, a []Value) (Value, error) {
			g := asGen(a[0])
			v := g.out
			g.out = Null
			return v, nil
		},
	}, true)
}

// genResume is GEN_RESUME: the generator g continues with v under mode, and
// the loop goes on in its frame. It returns an error only to throw into the
// caller's handlers (or to trap).
func (m *Machine) genResume(g *Gen, mode byte, v Value) error {
	switch g.state {
	case genRunning:
		return m.trapKind(KindTypeError, "generator is already running")
	case genFailed, genDone:
		// A finished generator stays finished: next() reports done with the
		// value it completed with (decision D-21g), return() hands its
		// argument back, throw() rethrows. A failed one has no value of the
		// body's return type, so next() on it is a TypeError.
		switch mode {
		case GenThrow:
			return &thrown{value: v}
		case GenReturn:
			g.out = v
		default:
			if g.state == genFailed {
				return m.trapKind(KindTypeError, "generator is closed: it ended with an exception")
			}
			g.out = g.ret
		}
		m.push(Bool(true))
		return nil
	case genFresh:
		switch mode {
		case GenReturn:
			g.state, g.out, g.ret = genDone, v, v
			m.push(Bool(true))
			return nil
		case GenThrow:
			g.state = genFailed
			return &thrown{value: v}
		}
	}
	if len(m.calls) >= MaxFrames {
		return m.trapKind(KindRangeError, "call stack overflow (more than %d frames); check for runaway recursion", MaxFrames)
	}
	fresh := g.state == genFresh
	fn := g.fr.fn
	lbase := m.sp
	if need := lbase + int(fn.LocalCount) + int(fn.MaxStack) + 1; need > len(m.stack) {
		m.stack = append(m.stack, make([]Value, need-len(m.stack))...)
	}
	copy(m.stack[lbase:], g.stack)
	m.sp = lbase + len(g.stack)
	g.stack = g.stack[:0]
	fr := g.fr
	fr.lbase, fr.base, fr.ret, fr.gen = lbase, lbase+int(fn.LocalCount), lbase, g
	m.calls = append(m.calls, fr)
	g.state = genRunning
	switch mode {
	case GenThrow:
		m.fillStack(v)
		return &thrown{value: v}
	case GenReturn:
		// The value travels in out; the generator itself is thrown, which
		// only `finally` handlers catch (handlerFor), so pending cleanup
		// runs and the frame then ends with done=true.
		g.ret = v
		return &thrown{value: Ref(g)}
	}
	if !fresh {
		m.push(v) // the value of the `yield` expression
	}
	return nil
}

// genYield is GEN_YIELD: the top frame is the generator's; lift it off the
// stack, keeping its window, and report done=false to the resumer.
func (m *Machine) genYield() error {
	f := &m.calls[len(m.calls)-1]
	g := f.gen
	if g == nil {
		// A generator body entered by anything but GEN_RESUME (a spawned or
		// timer callback, a hand-built image) has no generator to yield to.
		return m.trapKind(KindTypeError, "GEN_YIELD in %q, which is not running as a generator", f.fn.Name)
	}
	g.out = m.pop()
	g.stack = append(g.stack[:0], m.stack[f.lbase:m.sp]...)
	g.fr = *f
	g.fr.gen = nil
	g.state = genSuspended
	m.sp = f.ret
	m.calls = m.calls[:len(m.calls)-1]
	m.push(Bool(false))
	return nil
}

// genReturned ends g's frame normally with v, leaving done=true.
func (m *Machine) genReturned(f frame, v Value) {
	g := f.gen
	g.out, g.ret, g.state = v, v, genDone
	g.stack, g.fr = nil, frame{}
	m.sp = f.ret
	m.push(Bool(true))
}

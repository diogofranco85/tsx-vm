package vm

import "errors"

// Exit events (stage 34b): process.on("beforeExit", (code) => ...) and
// process.on("exit", (code) => ...), as in Node.
//
// beforeExit runs when the event loop empties, with code 0. A handler that
// schedules more work (a timer, a host operation) keeps the program alive, and
// the event fires again when the loop next empties. It does not run on
// process.exit or after an error.
//
// exit runs once, on every way out that ran user code: the program ended,
// process.exit(n) (with n), an uncaught error (with 1; the error is still
// reported afterwards). Only synchronous work counts: the handler runs to its
// first await and no timer or microtask it leaves behind runs. A
// process.exit(m) inside a handler ends the program at once with m, without
// running the remaining handlers or the event again. An interrupt (Ctrl+C)
// ends the program without it, as a signal does in Node.

// exitList is the registration list of an exit event, nil for any other name.
func (m *Machine) exitList(name string) *[]*Closure {
	switch name {
	case "exit":
		return &m.exitHandlers
	case "beforeExit":
		return &m.beforeExit
	}
	return nil
}

// loopBeforeExit runs the event loop, and the beforeExit handlers each time it
// empties, until a round leaves nothing scheduled.
func (m *Machine) loopBeforeExit() error {
	for {
		if err := m.eventLoop(); err != nil {
			return err
		}
		if len(m.beforeExit) == 0 {
			return nil
		}
		for _, c := range append([]*Closure(nil), m.beforeExit...) {
			if err := m.run(m.startFiber(c, codeArg(c, 0), nil)); err != nil {
				return err
			}
			if err := m.afterTurn(); err != nil {
				return err
			}
		}
		if !m.scheduled() {
			return nil
		}
	}
}

// scheduled reports work the event loop would still do.
func (m *Machine) scheduled() bool {
	return len(m.timers) > 0 || m.pendingIO > 0 || m.net.listening > 0 || len(m.micro) > 0 || len(m.pendingSignals) > 0
}

// runExit emits "exit" for the outcome of a run and returns the outcome the
// program ends with.
func (m *Machine) runExit(err error) error {
	if m.exiting || len(m.exitHandlers) == 0 || errors.Is(err, ErrInterrupted) {
		return err
	}
	code := 0
	var exit *ExitError
	failed := false
	switch {
	case err == nil:
	case errors.As(err, &exit):
		code = exit.Code
	default:
		code, failed = 1, true
	}
	m.exiting = true
	for _, c := range append([]*Closure(nil), m.exitHandlers...) {
		herr := m.run(m.startFiber(c, codeArg(c, code), nil))
		switch {
		case herr == nil:
		case failed:
			return err // the first failure is the one reported
		default:
			return herr // process.exit(n) or an error thrown by the handler
		}
	}
	return err
}

// codeArg is the arguments of an exit handler: the code, unless it takes none.
func codeArg(c *Closure, code int) []Value {
	if c.Fn.ParamCount == 0 {
		return nil
	}
	return []Value{Num(float64(code))}
}

package vm

import (
	"os"
	"os/signal"
	"syscall"
)

// Signals (stage 16a): process.on("SIGTERM", fn), as in Node. A handler runs
// in a fiber of its own on the scheduler's turn; the OS signal only enqueues a
// completion (Machine.Signal), so the VM heap is never touched from another
// goroutine. While a signal has a handler the process does not die of it;
// without one the system default applies, because the VM subscribes to a
// signal only when its first handler is added and unsubscribes with the last.
//
// As in Node, a handler does not by itself keep the program alive: the loop
// waits for a signal only while something else is pending (a timer, a host
// operation) or the entry fiber is blocked on a promise a handler may settle.

// signals are the names process.on accepts.
var signals = map[string]os.Signal{"SIGINT": os.Interrupt, "SIGTERM": syscall.SIGTERM, "SIGHUP": syscall.SIGHUP}

// Signal delivers a signal to the program. It is safe to call from any
// goroutine, and it is how tests inject one without the OS: the handlers run
// when the scheduler next drains its completions. A signal with no handler
// when it is applied is dropped.
func (m *Machine) Signal(name string) {
	m.completions <- func(m *Machine) {
		for _, c := range append([]*Closure(nil), m.handlers[name]...) {
			m.pendingSignals = append(m.pendingSignals, c)
		}
	}
}

// runSignals starts the handlers a delivered signal queued, each in a fiber
// of its own, in registration order.
func (m *Machine) runSignals() error {
	for len(m.pendingSignals) > 0 {
		c := m.pendingSignals[0]
		m.pendingSignals = m.pendingSignals[1:]
		if err := m.run(m.startFiber(c, nil, nil)); err != nil {
			return err
		}
		if err := m.afterTurn(); err != nil {
			return err
		}
	}
	return nil
}

// onSignal adds a handler; watch is told when the signal gains its first.
func (m *Machine) onSignal(name string, c *Closure) error {
	if list := m.exitList(name); list != nil {
		if c.Fn.ParamCount > 1 {
			return plainError(KindTypeError, "a %q handler takes at most one argument, the exit code", name)
		}
		*list = append(*list, c)
		return nil
	}
	if _, ok := signals[name]; !ok {
		return plainError(KindTypeError, "unknown signal %q; supported: SIGINT, SIGTERM, SIGHUP, exit, beforeExit", name)
	}
	if c.Fn.ParamCount != 0 {
		return plainError(KindTypeError, "a signal handler takes no arguments")
	}
	if len(m.handlers[name]) == 0 {
		m.watch(name, true)
	}
	m.handlers[name] = append(m.handlers[name], c)
	return nil
}

// offSignal removes the first registration of c, and unsubscribes when the
// signal has no handler left.
func (m *Machine) offSignal(name string, c *Closure) {
	if list := m.exitList(name); list != nil {
		for i, h := range *list {
			if h == c {
				*list = append((*list)[:i:i], (*list)[i+1:]...)
				return
			}
		}
		return
	}
	hs := m.handlers[name]
	for i, h := range hs {
		if h == c {
			m.handlers[name] = append(hs[:i:i], hs[i+1:]...)
			if len(m.handlers[name]) == 0 {
				delete(m.handlers, name)
				m.watch(name, false)
			}
			return
		}
	}
}

// watch subscribes to or releases an OS signal. Tests replace it through
// Host.Watch so that no real signal handler is installed.
func (m *Machine) watch(name string, on bool) {
	if m.host.Watch != nil {
		m.host.Watch(name, on)
		return
	}
	if m.sigs == nil {
		m.sigs = make(chan os.Signal, 4)
		done := m.sigDone
		go func() {
			for {
				select {
				case s := <-m.sigs:
					for n, os := range signals {
						if os == s {
							m.Signal(n)
						}
					}
				case <-done:
					return
				}
			}
		}()
	}
	if on {
		signal.Notify(m.sigs, signals[name])
	} else {
		signal.Reset(signals[name])
	}
}

// stopSignals releases every OS subscription when the program ends.
func (m *Machine) stopSignals() {
	if m.sigs != nil {
		signal.Stop(m.sigs)
		close(m.sigDone)
	}
}

func init() {
	register(map[string]NativeFunc{
		"Process.on": func(m *Machine, a []Value) (Value, error) {
			return Null, m.onSignal(asStr(a[0]), asClosure(a[1]))
		},
		"Process.off": func(m *Machine, a []Value) (Value, error) {
			m.offSignal(asStr(a[0]), asClosure(a[1]))
			return Null, nil
		},
	}, false)
}

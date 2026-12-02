package vm

import "errors"

// Test-runner support (stage 22); see spec/testing.md. Nothing here changes
// how a program runs unless the host asks for it: `tsv run` never sets a
// TestHost, an interrupt or a fault hook.

// ErrInterrupted is what Run returns once Options.Interrupt was set.
var ErrInterrupted = errors.New("interrupted")

// TestHost is how the standard module "test" talks to `tsv test`.
type TestHost struct {
	// Event receives every report of the runner: a list of strings whose
	// first element names the kind (see stdlib/modules/test.tsv).
	Event func(fields []string)
	// Args is what the runner reads at start: name filter, "1" for --only,
	// and the indexes of the tests not to run again, comma separated.
	Args []string
	// Faults hands over, and forgets, what OnFault accepted for the test with
	// that tag (see Fiber.tag) since last asked.
	Faults func(tag int) []string
}

// jobTag is the test a microtask belongs to: its fiber's.
func jobTag(j job) int {
	if j.fiber != nil {
		return j.fiber.tag
	}
	return 0
}

// fault offers err, raised by fiber f (nil when unknown) on behalf of the
// test tag (see Fiber.tag), to the hook. It
// reports whether the program goes on. Only a program's own errors qualify:
// an exit, an interrupt or a host failure still ends the run.
func (m *Machine) fault(err error, f *Fiber, tag int) bool {
	if m.onFault == nil {
		return false
	}
	switch err.(type) {
	case *Uncaught, *Trap:
	default:
		return false
	}
	if !m.onFault(err, tag) {
		return false
	}
	if f != nil {
		m.drop(f)
	}
	return true
}

// drop removes a fiber that died of an uncaught error from the scheduler.
func (m *Machine) drop(f *Fiber) {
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

package vm

import "io"

// Support for `tsv repl` (stage 26b, spec/repl.md): one machine lives for the
// whole session and each input is a new body of the entry function, applied
// with the machinery of hot reload. Nothing here is reachable from `tsv run`.

// NewReplMachine builds the session's machine for img. host carries the
// permissions; it is never nil.
func NewReplMachine(img *Image, out, errOut io.Writer, host *Host) (*Machine, error) {
	m, err := New(img.Prog, out, errOut)
	if err != nil {
		return nil, err
	}
	m.host = host
	return m, nil
}

// ReplLoad moves the machine from the image it runs to next, which only adds
// to it: the entry function is the new input's code, every other function,
// type and global of the old image keeps its index.
func (m *Machine) ReplLoad(old, next *Image) error {
	d, err := PlanAppend(old, next)
	if err != nil {
		return err
	}
	if err := m.Reload(d); err != nil {
		return err
	}
	// The Error classes may have joined the program with this input.
	for i, s := range m.shapes {
		if i == 0 || s.Info.Kind != TypeClass || !isError(s) {
			continue
		}
		if _, seen := m.errorClasses[s.Info.Name]; !seen {
			m.errorClasses[s.Info.Name] = i
		}
	}
	return nil
}

// ReplRun runs the entry function once, then the event loop until nothing is
// pending, and flushes the program's output. A failed or suspended earlier
// run leaves nothing behind that could confuse this one.
func (m *Machine) ReplRun() error {
	kept := m.fibers[:0]
	for _, f := range m.fibers {
		if !f.entry {
			kept = append(kept, f)
		}
	}
	clear(m.fibers[len(kept):])
	m.fibers = kept
	m.unhandled = nil
	err := m.runMain()
	if ferr := m.Flush(); err == nil {
		err = ferr
	}
	return err
}

// InspectGlobal formats global i the way the REPL prints a result: strings
// quoted, objects expanded. ok is false while the global is still in its
// temporal dead zone.
func (m *Machine) InspectGlobal(i int) (text string, ok bool) {
	if i < 0 || i >= len(m.globals) || isTDZ(m.globals[i]) {
		return "", false
	}
	v := m.globals[i]
	if o, isObj := tryObj(v); isObj && isError(o.Shape) {
		return errorText(o), true
	}
	return inspectNested(v, nil), true
}

// ReplClose stops what the session started (signal handlers, sockets) and
// flushes the output.
func (m *Machine) ReplClose() {
	m.stopSignals()
	m.stopNet()
	m.out.Flush()
}

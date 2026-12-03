package debugger

import (
	"bufio"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// repl is the command line front of the debugger: one command per line.
type repl struct {
	s      *Session
	out    io.Writer
	thread int
	frame  int // index into the selected thread's stack, 0 innermost
	live   bool
}

// RunREPL starts the program under cfg and reads commands from in. The
// program's own output and the debugger's share out, in order, because the
// program is parked whenever a command runs.
func RunREPL(cfg Config, in io.Reader, out io.Writer) error {
	cfg.StopOnEntry = false
	s, err := NewSession(cfg, out, out)
	if err != nil {
		return err
	}
	r := &repl{s: s, out: out}
	sc := bufio.NewScanner(in)
	fmt.Fprintf(out, "tsv debug: %s (break file:line, run, next, step, out, bt, locals, print, threads, thread N, quit)\n", cfg.Path)
	for sc.Scan() {
		if r.exec(strings.TrimSpace(sc.Text())) {
			break
		}
	}
	s.D.Terminate()
	return sc.Err()
}

func (r *repl) say(format string, args ...any) { fmt.Fprintf(r.out, format+"\n", args...) }

// exec runs one command; it reports whether to quit.
func (r *repl) exec(line string) bool {
	if line == "" {
		return false
	}
	cmd, rest, _ := strings.Cut(line, " ")
	rest = strings.TrimSpace(rest)
	d := r.s.D
	switch cmd {
	case "quit", "q", "exit":
		return true
	case "break", "b":
		r.breakAt(rest)
	case "run", "r", "continue", "c":
		if !r.live {
			r.live = true
			d.Start()
			r.wait()
		} else {
			r.resume(vm.Continue)
		}
	case "next", "n":
		r.resume(vm.StepOver)
	case "step", "s":
		r.resume(vm.StepInto)
	case "out", "o":
		r.resume(vm.StepOut)
	case "bt", "where":
		r.backtrace()
	case "locals":
		r.locals()
	case "print", "p":
		r.print(rest)
	case "threads":
		r.threads()
	case "thread":
		n, err := strconv.Atoi(rest)
		if err != nil || !r.known(n) {
			r.say("thread: give the number of a thread listed by `threads`")
			break
		}
		r.thread, r.frame = n, 0
		r.show()
	case "frame", "f":
		n, err := strconv.Atoi(rest)
		if err != nil || n < 0 {
			r.say("frame: give a frame number from `bt`")
			break
		}
		r.frame = n
		r.show()
	default:
		r.say("unknown command %q", cmd)
	}
	return false
}

func (r *repl) stopped() bool {
	if _, ok := r.s.D.Stopped(); !ok {
		r.say("the program is not stopped (use `run`)")
		return false
	}
	return true
}

func (r *repl) breakAt(spec string) {
	file, ln, ok := strings.Cut(spec, ":")
	line, err := strconv.Atoi(strings.TrimSpace(ln))
	if !ok || err != nil {
		r.say("break: usage is `break file:line`")
		return
	}
	name, found := r.s.D.ResolvePath(filepath.Join(filepath.Dir(r.s.Path), file))
	if !found {
		if name, found = r.s.D.ResolvePath(file); !found {
			r.say("break: %s is not part of the program", file)
			return
		}
	}
	// A breakpoint list per file is replaced as a whole, so keep the ones set.
	bps := append(r.s.bps[name], vm.BreakAt{Line: line})
	r.s.bps[name] = bps
	got := r.s.D.SetBreakpoints(name, bps)
	last := got[len(got)-1]
	if !last.Verified {
		r.say("break: no code at or after %s:%d", name, line)
		return
	}
	r.say("breakpoint %d at %s:%d", last.ID, name, last.Line)
}

func (r *repl) resume(mode vm.StepMode) {
	if !r.stopped() {
		return
	}
	if err := r.s.D.Resume(mode, r.thread); err != nil {
		r.say("%v", err)
		return
	}
	r.wait()
}

// wait blocks for the next stop or the end of the program and reports it.
func (r *repl) wait() {
	ev := <-r.s.D.Events()
	if ev.Exit != nil {
		if ev.Exit.Err != nil {
			r.say("%v", ev.Exit.Err)
		}
		r.say("program exited with code %d", ev.Exit.Code)
		r.live = false
		return
	}
	st := ev.Stop
	if st.Notice != "" {
		fmt.Fprint(r.out, st.Notice)
	}
	r.thread, r.frame = st.Thread, 0
	switch st.Reason {
	case "exception":
		r.say("stopped on exception: %s", st.Text)
	case "breakpoint":
		r.say("stopped at breakpoint %v", st.BPs)
	default:
		r.say("stopped (%s)", st.Reason)
	}
	r.show()
}

// show prints the selected frame and its source line.
func (r *repl) show() {
	frames, err := r.s.D.Stack(r.thread)
	if err != nil || r.frame >= len(frames) {
		return
	}
	f := frames[r.frame]
	r.say("  %s", Location(f))
	if src := r.s.sourceLine(f.File, f.Line); src != "" {
		r.say("  %d | %s", f.Line, src)
	}
}

func (r *repl) backtrace() {
	if !r.stopped() {
		return
	}
	frames, err := r.s.D.Stack(r.thread)
	if err != nil {
		r.say("%v", err)
		return
	}
	for i, f := range frames {
		mark := " "
		if i == r.frame {
			mark = "*"
		}
		r.say("%s #%d %s  %s", mark, i, f.Name, Location(f))
	}
}

// frameID is the id of the selected frame.
func (r *repl) frameID() (int, bool) {
	frames, err := r.s.D.Stack(r.thread)
	if err != nil || r.frame >= len(frames) {
		r.say("no such frame")
		return 0, false
	}
	return frames[r.frame].ID, true
}

func (r *repl) locals() {
	if !r.stopped() {
		return
	}
	id, ok := r.frameID()
	if !ok {
		return
	}
	scopes, err := r.s.D.Scopes(id)
	if err != nil || len(scopes) == 0 {
		r.say("%v", err)
		return
	}
	vars, _ := r.s.D.Variables(scopes[0].Ref, 0, 0)
	for _, v := range vars {
		r.say("  %s: %s = %s", v.Name, v.Type, v.Value)
	}
	if len(vars) == 0 {
		r.say("  (no locals)")
	}
}

func (r *repl) print(expr string) {
	if !r.stopped() {
		return
	}
	id, ok := r.frameID()
	if !ok {
		return
	}
	v, err := r.s.Eval(id, expr)
	if err != nil {
		r.say("%v", err)
		return
	}
	r.say("%s", v.Value)
	if v.Ref != 0 {
		kids, _ := r.s.D.Variables(v.Ref, 0, 0)
		for _, k := range kids {
			r.say("  %s = %s", k.Name, k.Value)
		}
	}
}

func (r *repl) known(n int) bool {
	for _, t := range r.s.D.Threads() {
		if t.ID == n {
			return true
		}
	}
	return false
}

func (r *repl) threads() {
	if !r.stopped() {
		return
	}
	for _, t := range r.s.D.Threads() {
		mark := " "
		if t.ID == r.thread {
			mark = "*"
		}
		r.say("%s thread %d  %s", mark, t.ID, t.Name)
	}
}

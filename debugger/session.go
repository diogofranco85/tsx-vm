// Package debugger is the front of `tsv debug`: one Session over a
// vm.Debugger, spoken to by the DAP server (dap.go) or the command line
// debugger (repl.go).
package debugger

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// Config says how to run the program.
type Config struct {
	Path         string
	Args         []string
	Perms        []string // --allow-* flags, as on `tsv run`
	StopOnEntry  bool
	VirtualClock bool
	// EvalLimits bounds each evaluation and breakpoint condition; zero takes
	// the defaults (5M steps, 1s).
	EvalLimits vm.EvalLimits
}

// Session is a program under the debugger plus what evaluating needs.
type Session struct {
	D    *vm.Debugger
	Path string
	// bps are the breakpoints set per program file, which SetBreakpoints
	// replaces as a whole (the REPL adds to the list).
	bps map[string][]vm.BreakAt
}

// NewSession compiles the program with debug info and prepares its run;
// nothing executes until D.Start. Output goes to out and errOut.
func NewSession(cfg Config, out, errOut io.Writer) (*Session, error) {
	abs, err := filepath.Abs(cfg.Path)
	if err != nil {
		return nil, err
	}
	prog, err := compiler.BuildFile(abs, compiler.BuildOptions{AllowDev: true})
	if err != nil {
		return nil, err
	}
	host := &vm.Host{Args: append([]string{cfg.Path}, cfg.Args...)}
	for _, a := range cfg.Perms {
		if a == "--allow-all" {
			host.Perms = vm.AllowAll()
			continue
		}
		class, scopes, ok := vm.ParsePermissionFlag(a)
		if !ok {
			return nil, fmt.Errorf("unknown permission flag %q", a)
		}
		host.Perms.Grant(class, scopes)
	}
	o := vm.Options{Host: host}
	if cfg.VirtualClock {
		o.Clock = vm.NewVirtualClock()
	}
	d, err := vm.NewDebugger(prog, filepath.Dir(abs), out, errOut, o, cfg.StopOnEntry)
	if err != nil {
		return nil, err
	}
	s := &Session{D: d, Path: abs, bps: map[string][]vm.BreakAt{}}
	d.Limits = cfg.EvalLimits
	d.Condition = func(bp *vm.Breakpoint, frame int) (bool, error) {
		v, err := s.Eval(frame, bp.Cond)
		return v.Value == "true", err
	}
	return s, nil
}

// Eval evaluates expr in a frame: the expression is compiled, by the real
// checker, as part of the module the frame belongs to and against the frame's
// variables, and run in a sandbox (spec/debug.md).
func (s *Session) Eval(frame int, expr string) (vm.Var, error) {
	module, err := s.D.FrameFile(frame)
	if err != nil {
		return vm.Var{}, err
	}
	path := s.D.SourcePath(module)
	src, err := os.ReadFile(path)
	if err != nil {
		return vm.Var{}, err
	}
	vars, err := s.D.EvalVars(frame)
	if err != nil {
		return vm.Var{}, err
	}
	params := make([]compiler.EvalParam, len(vars))
	for i, v := range vars {
		params[i] = compiler.EvalParam{Name: v.Name, Type: v.Type}
	}
	prog, err := compiler.EvalProgram(path, string(src), expr, params)
	if err != nil {
		return vm.Var{}, err
	}
	return s.D.Eval(frame, prog, compiler.EvalFunc, module)
}

// Location is "file:line" of a frame, for messages.
func Location(f vm.FrameInfo) string {
	if f.File == "" {
		return fmt.Sprintf("<library>:%d", f.Line)
	}
	return fmt.Sprintf("%s:%d:%d", f.File, f.Line, f.Col)
}

// sourceLine is line n (1-based) of a program file, trimmed, or "".
func (s *Session) sourceLine(file string, n int) string {
	data, err := os.ReadFile(s.D.SourcePath(file))
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	if n < 1 || n > len(lines) {
		return ""
	}
	return strings.TrimSpace(lines[n-1])
}

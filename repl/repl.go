// Package repl is `tsv repl` (stage 26b, spec/repl.md): a read-eval-print loop
// for the language, on one persistent VM.
package repl

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// Config says where the session runs and what it may touch.
type Config struct {
	// Dir is where relative imports and the project (tsv.config.json,
	// tsv.package.json) are looked up; "" is the current directory.
	Dir string
	// Host carries the permissions and process.argv; nil denies everything.
	Host *vm.Host
	// Build carries the import policy (stage 26a).
	Build compiler.BuildOptions
	// Prompt prints "> " and "... " before each line read (a terminal).
	Prompt bool
	// Clock overrides the scheduler's clock; tests pass a virtual one.
	Clock vm.Clock
}

const help = `.help          this text
.type <expr>   the static type of an expression, without running it
.exit          leave (so does end of input)
Anything else is TSX-VM code: declarations stay, expression values are printed,
and an open bracket continues the input on the next line.`

type session struct {
	cfg  Config
	sess *compiler.Session
	m    *vm.Machine
	out  io.Writer
	errw io.Writer
	exit error // set when the program called process.exit
}

// ExitError is returned by Run when the program called process.exit: the
// command ends the process with Code.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit %d", e.Code) }

// Run reads inputs from in until `.exit` or the end of input. Program output
// and printed values go to out, diagnostics and runtime errors to errOut.
func Run(cfg Config, in io.Reader, out, errOut io.Writer) error {
	if cfg.Host == nil {
		cfg.Host = &vm.Host{}
	}
	cs, err := compiler.NewSession(cfg.Dir, cfg.Build)
	if err != nil {
		return err
	}
	s := &session{cfg: cfg, sess: cs, out: out, errw: errOut}
	defer func() {
		if s.m != nil {
			s.m.ReplClose()
		}
	}()
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var buf strings.Builder
	prompt := func() {
		if !cfg.Prompt {
			return
		}
		if buf.Len() > 0 {
			fmt.Fprint(out, "... ")
		} else {
			fmt.Fprint(out, "> ")
		}
	}
	prompt()
	for sc.Scan() {
		line := sc.Text()
		if buf.Len() == 0 && strings.TrimSpace(line) == "" {
			prompt()
			continue
		}
		if buf.Len() == 0 && strings.HasPrefix(strings.TrimSpace(line), ".") {
			if quit := s.command(strings.TrimSpace(line)); quit {
				return nil
			}
			prompt()
			continue
		}
		buf.WriteString(line)
		buf.WriteByte('\n')
		if compiler.Incomplete(buf.String()) {
			prompt()
			continue
		}
		input := buf.String()
		buf.Reset()
		if quit := s.eval(input); quit {
			return s.exit
		}
		prompt()
	}
	if buf.Len() > 0 { // the input ended inside an open bracket: show why
		s.eval(buf.String())
	}
	return sc.Err()
}

func (s *session) command(line string) (quit bool) {
	cmd, rest, _ := strings.Cut(line, " ")
	switch cmd {
	case ".exit", ".quit":
		return true
	case ".help":
		fmt.Fprintln(s.out, help)
	case ".type":
		if strings.TrimSpace(rest) == "" {
			fmt.Fprintln(s.errw, "usage: .type <expression>")
			break
		}
		t, err := s.safeType(rest)
		if err != nil {
			fmt.Fprintln(s.errw, err)
			break
		}
		fmt.Fprintln(s.out, t)
	default:
		fmt.Fprintf(s.errw, "unknown command %s (try .help)\n", cmd)
	}
	return false
}

func (s *session) safeType(expr string) (t string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("internal error: %v", r)
		}
	}()
	return s.sess.TypeOf(expr)
}

// eval compiles one input and runs it. It reports whether the program asked
// to exit (process.exit).
func (s *session) eval(input string) (quit bool) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(s.errw, "internal error: %v\n", r)
		}
	}()
	step, err := s.sess.Add(input)
	if err != nil {
		fmt.Fprintln(s.errw, err)
		return false
	}
	if s.m == nil {
		m, err := vm.NewReplMachine(step.Image, s.out, s.errw, s.cfg.Host)
		if err != nil {
			fmt.Fprintln(s.errw, err)
			return false
		}
		if s.cfg.Clock != nil {
			m.SetClock(s.cfg.Clock)
		}
		s.m = m
	} else if err := s.m.ReplLoad(s.sess.Image(), step.Image); err != nil {
		fmt.Fprintln(s.errw, err)
		return false
	}
	s.sess.Commit(step)
	err = s.m.ReplRun()
	var exit *vm.ExitError
	switch {
	case errors.As(err, &exit):
		s.exit = &ExitError{Code: exit.Code}
		return true
	case err != nil:
		fmt.Fprintln(s.errw, err)
		return false
	}
	if step.Print >= 0 {
		if text, ok := s.m.InspectGlobal(step.Print); ok {
			fmt.Fprintln(s.out, text)
		}
	}
	return false
}

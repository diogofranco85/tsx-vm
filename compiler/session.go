package compiler

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// The incremental compiler of `tsv repl` (stage 26b, spec/repl.md).
//
// A session keeps the source of every input accepted so far. Each new input
// is appended to it and the whole text is checked again, so the checker sees
// every earlier declaration and an error is a normal diagnostic. Only the
// new input runs: the entry function keeps the top-level statements that lie
// after the accepted text (and those of modules not run yet), and the build is
// seeded with the running image (BuildImage's seed, plus the global names), so
// every function, type, constant and global keeps its index and the machine
// can be moved to the new program with vm.PlanAppend.

// ReplFile is the name diagnostics give the session's source.
const ReplFile = "<repl>"

// Session is the compiler's side of a REPL.
type Session struct {
	abs    string // where imports resolve from: <dir>/<repl>
	opts   BuildOptions
	src    string // accepted source
	lines  int    // number of lines of src
	img    *vm.Image
	ran    map[string]bool // modules whose top-level code already ran
	nvals  int             // results named so far ($1, $2...)
	starts []int           // first line of each accepted input
}

// NewSession starts a session whose relative imports resolve from dir.
func NewSession(dir string, opts ...BuildOptions) (*Session, error) {
	abs, err := filepath.Abs(filepath.Join(dir, ReplFile))
	if err != nil {
		return nil, err
	}
	return &Session{abs: abs, opts: firstOpts(opts), ran: map[string]bool{}}, nil
}

// Step is the outcome of one input.
type Step struct {
	// Image is the program after the input. Commit makes it the session's.
	Image *vm.Image
	// Print is the global that holds the value to print, or -1. Print >= 0
	// only for an input whose last statement is an expression with a value.
	Print int
	build *built
	input string
}

type built struct {
	mods []*Module
	info *Info
	src  string
}

func (s *Session) prior() []string {
	if s.img == nil {
		return nil
	}
	names := make([]string, len(s.img.Globals))
	for i, g := range s.img.Globals {
		names[i], _, _ = strings.Cut(g, ": ")
	}
	return names
}

// check loads and checks src; the Info is kept only when it is clean.
func (s *Session) check(src string) (*built, error) {
	mods, err := loadFrom(s.abs, src, osRead, s.opts)
	if err != nil {
		return nil, s.shift(err)
	}
	entry := mods[len(mods)-1]
	keep := func(m *Module, st Stmt) bool {
		if m != entry {
			return !s.ran[m.Key]
		}
		return st.Position().Line > s.lines
	}
	info, err := checkAll(mods, checkOpts{keep: keep, globals: s.prior(), inputs: s.starts})
	if err != nil {
		return nil, s.shift(err)
	}
	return &built{mods: mods, info: info, src: src}, nil
}

// shift reports an error of the new input with lines counted from it.
func (s *Session) shift(err error) error {
	if e, ok := err.(*Error); ok && e.File == ReplFile && e.Line > s.lines {
		c := *e
		c.Line -= s.lines
		return &c
	}
	return err
}

// Add compiles one input. The session is unchanged until Commit.
func (s *Session) Add(input string) (*Step, error) {
	if !strings.HasSuffix(input, "\n") {
		input += "\n"
	}
	b, err := s.check(s.src + input)
	if err != nil {
		return nil, err
	}
	printed := ""
	// The value of a final expression statement is printed: it is kept in a
	// global of its own, so the program that ran holds what was shown.
	if at, ok := s.lastValue(b, input); ok {
		name := fmt.Sprintf("$%d", s.nvals+1)
		rewritten := input[:at] + "const " + name + " = " + strings.TrimRight(input[at:], " \t\r\n;") + "\n"
		if b2, err := s.check(s.src + rewritten); err == nil {
			b, input, printed = b2, rewritten, name
		}
	}
	img, err := imageOf(b.mods, b.info, s.img)
	if err != nil {
		return nil, s.shift(err)
	}
	st := &Step{Image: img, Print: -1, build: b, input: input}
	for i, g := range b.info.Globals {
		if printed != "" && g == printed {
			st.Print = i
		}
	}
	return st, nil
}

// lastValue finds the byte offset in input where its last statement starts,
// when that is an expression statement with a value.
func (s *Session) lastValue(b *built, input string) (int, bool) {
	stmts := b.mods[len(b.mods)-1].File.Stmts
	var last Stmt
	for _, st := range stmts {
		if st.Position().Line > s.lines {
			last = st
		}
	}
	es, ok := last.(*ExprStmt)
	if !ok || es.Lowered != nil || b.info.Types[es.Expr] == TypeVoid || b.info.Types[es.Expr] == TypeInvalid {
		return 0, false
	}
	if _, isLit := es.Expr.(*FuncLit); isLit {
		return 0, false
	}
	line, col := es.Pos.Line-s.lines, es.Pos.Col
	off := 0
	for i := 1; i < line; i++ {
		n := strings.IndexByte(input[off:], '\n')
		if n < 0 {
			return 0, false
		}
		off += n + 1
	}
	// Columns count characters, not bytes.
	rest := []rune(input[off:])
	if col-1 > len(rest) {
		return 0, false
	}
	return off + len(string(rest[:col-1])), true
}

// Commit makes the step's program the session's: its source joins the accepted
// text and its modules count as run. Call it once the machine has the program.
func (s *Session) Commit(st *Step) {
	// The empty statement keeps the next input from continuing this one
	// (`"a"` then `[1]` would otherwise read as `"a"[1]`).
	s.src += st.input + ";\n"
	s.lines = strings.Count(s.src, "\n")
	s.starts = append(s.starts, s.lines) // the line of the `;` that ends this input
	s.img = st.Image
	for _, m := range st.build.mods {
		s.ran[m.Key] = true
	}
	if st.Print >= 0 {
		s.nvals++
	}
}

// Image is the program the session has accepted, nil before the first input.
func (s *Session) Image() *vm.Image { return s.img }

// TypeOf is the type of the expression expr in the session's scope, as text.
func (s *Session) TypeOf(expr string) (string, error) {
	expr = strings.TrimRight(strings.TrimSpace(expr), ";")
	b, err := s.check(s.src + "const $type = " + expr + "\n")
	if err != nil {
		if e, ok := err.(*Error); ok && e.File == ReplFile {
			c := *e          // check already counted the line from the input
			if c.Line == 1 { // only the first line carries the prefix
				c.Col = max(1, c.Col-len("const $type = "))
			}
			// An error at the end of the text (an unfinished expression) is
			// reported on the line after it: put it at the expression's end.
			rows := strings.Split(expr, "\n")
			if c.Line > len(rows) {
				c.Line, c.Col = len(rows), len([]rune(rows[len(rows)-1]))+1
			}
			return "", &c
		}
		return "", err
	}
	for i, g := range b.info.Globals {
		if g == "$type" && b.info.GlobalSyms[i] != nil {
			return b.info.GlobalSyms[i].Type.String(), nil
		}
	}
	return "", fmt.Errorf("cannot type %q", expr)
}

// Incomplete reports whether src is an unfinished input: a bracket or a
// template literal or a block comment is still open, so the REPL reads on.
func Incomplete(src string) bool {
	toks, _, err := tokenize(src, ReplFile)
	if err != nil {
		e, ok := err.(*Error)
		return ok && (strings.Contains(e.Detail, "unterminated template") || strings.Contains(e.Detail, "unterminated block comment"))
	}
	depth := 0
	for _, t := range toks {
		switch t.Kind {
		case PuncLParen, PuncLBrace, PuncLBracket:
			depth++
		case PuncRParen, PuncRBrace, PuncRBracket:
			depth--
		}
	}
	return depth > 0
}

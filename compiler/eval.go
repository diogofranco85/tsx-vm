package compiler

import (
	"path/filepath"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// EvalFunc is the name of the function EvalProgram adds to the program.
const EvalFunc = "__dbg_eval"

// EvalParam is one variable visible in the frame being evaluated: its name and
// its static type as the locals table records it.
type EvalParam struct{ Name, Type string }

// assignTokens are the tokens that would write somewhere. Evaluation is
// read-only (spec/debug.md), so an expression holding one is refused.
var assignTokens = map[TokenKind]bool{
	PuncAssign: true, PuncPlusAssign: true, PuncMinusAssign: true, PuncStarAssign: true,
	PuncSlashAssign: true, PuncPercentAssign: true, PuncStarStarAssign: true,
	PuncAndAssign: true, PuncOrAssign: true, PuncNullishAssign: true,
	PuncAmpAssign: true, PuncPipeAssign: true, PuncCaretAssign: true,
	PuncShlAssign: true, PuncShrAssign: true, PuncUshrAssign: true,
	PuncPlusPlus: true, PuncMinusMinus: true,
}

// EvalProgram compiles expr for the debugger: the text (source, at path) of
// the module the frame belongs to, which becomes the entry of the evaluation
// program so its names and types are the frame's own, plus one arrow function, EvalFunc, whose parameters are the frame's
// variables and whose body is the expression. The real checker types it, so a
// misspelled name or a type error is reported with a position inside the
// expression (file "<expr>", line 1). `this` is spelled `__this` inside, so a
// method frame can evaluate it. The returned program is meant for a sandbox
// machine; it is never run against the debuggee's heap.
func EvalProgram(path, source, expr string, params []EvalParam) (*vm.Program, error) {
	expr = strings.ReplaceAll(strings.TrimSpace(expr), "\n", " ")
	toks, _, err := tokenize(expr, "<expr>")
	if err != nil {
		return nil, err
	}
	var this []Token
	used := map[string]bool{}
	sp := &parser{toks: toks}
	for i, t := range toks {
		if t.Kind == TokIdent {
			used[t.Text] = true
		}
		if k, n := sp.shiftAt(i); n > 0 && compound[k] != 0 || assignTokens[t.Kind] {
			return nil, newError("<expr>", t.Line, t.Col, "evaluation is read-only: %q writes a variable", t.Text)
		}
		if t.Kind == KwThis {
			this = append(this, t)
		}
	}
	for i := len(this) - 1; i >= 0; i-- {
		c := this[i].Col - 1
		expr = expr[:c] + "__this" + expr[c+len("this"):]
	}
	// Only the variables the expression names become parameters, so the type
	// of an unrelated variable that cannot be written down never matters.
	var decls []string
	for _, p := range params {
		switch {
		case p.Name == "this" && len(this) > 0:
			decls = append(decls, "__this: "+p.Type)
		case p.Name != "this" && used[p.Name]:
			decls = append(decls, p.Name+": "+p.Type)
		}
	}
	prefix := "const " + EvalFunc + " = (" + strings.Join(decls, ", ") + ") => "
	src := strings.TrimRight(source, "\n") + "\n" + prefix + expr + "\n"
	last := strings.Count(src, "\n") // the line the arrow is on
	p, err := BuildSource(path, src)
	if e, ok := err.(*Error); ok && e.Line >= last && e.File == filepath.Base(path) {
		// A parse error at the end of the text is reported after the arrow's
		// line (the end of file): it is still the expression's.
		col := e.Col - len(prefix)
		if e.Line > last {
			col = len(expr) + 1
		}
		return nil, newError("<expr>", 1, min(max(1, col), len(expr)+1), "%s", e.Detail)
	}
	return p, err
}

package compiler

import (
	"sort"
	"strconv"
	"strings"
)

// A generic function ships as source text (the consumer monomorphizes it).
// So the text does not leak the author's local names, every local binding is
// renamed to `$0`, `$1`...: variables, inner functions, their parameters,
// catch variables, loop variables and `match` bindings. Kept: the generic
// function's own parameters (they are in the .d.tsv, and callers may name
// them), and everything that is not a local: module-level names, members,
// types, named-argument names of non-local callees.

type textEdit struct {
	off, n int // in runes of the library source
	text   string
}

type localBind struct{ name string }

type renamer struct {
	s     *libSource
	edits []textEdit
	scope []map[string]*localBind
	used  map[string]bool
	next  int
	err   error
}

// renameLocals returns the edits that make the locals of the generic function
// d (whose tokens are [from, to)) opaque.
func (s *libSource) renameLocals(d *FuncDecl, from, to int) ([]textEdit, error) {
	if s.unit { // a unit keeps the names: its instances must equal the source compile
		return nil, nil
	}
	r := &renamer{s: s, used: map[string]bool{}}
	for i := from; i < to && i < len(s.toks); i++ {
		if s.toks[i].Kind == TokIdent {
			r.used[s.toks[i].Text] = true
		}
	}
	r.push()
	r.fn(d, r.params(d, true))
	return r.edits, r.err
}

// renameMembers returns the edits that make the locals of the given members
// (and of the constructor, when given) opaque; the class spans tokens [from, to).
func (s *libSource) renameMembers(ms []*ClassMember, ctor *FuncDecl, from, to int) ([]textEdit, error) {
	if s.unit { // a unit keeps the names: its instances must equal the source compile
		return nil, nil
	}
	r := &renamer{s: s, used: map[string]bool{}}
	for i := from; i < to && i < len(s.toks); i++ {
		if s.toks[i].Kind == TokIdent {
			r.used[s.toks[i].Text] = true
		}
	}
	r.push()
	if ctor != nil {
		r.fn(ctor, r.params(ctor, true))
	}
	for _, m := range ms {
		switch {
		case m.Fn != nil:
			r.fn(m.Fn, r.params(m.Fn, true))
		case m.Value != nil:
			r.walk(m.Value)
		}
	}
	return r.edits, r.err
}

// renameFuncs is renameMembers for plain functions and trait defaults (class
// members given as `ms`) written inside the tokens [from, to).
func (s *libSource) renameFuncs(fns []*FuncDecl, ms []*ClassMember, from, to int) ([]textEdit, error) {
	if s.unit { // a unit keeps the names: its instances must equal the source compile
		return nil, nil
	}
	r := &renamer{s: s, used: map[string]bool{}}
	for i := from; i < to && i < len(s.toks); i++ {
		if s.toks[i].Kind == TokIdent {
			r.used[s.toks[i].Text] = true
		}
	}
	r.push()
	for _, f := range fns {
		r.fn(f, r.params(f, true))
	}
	for _, m := range ms {
		if m.Fn != nil {
			r.fn(m.Fn, r.params(m.Fn, true))
		}
	}
	return r.edits, r.err
}

func (r *renamer) push() { r.scope = append(r.scope, map[string]*localBind{}) }
func (r *renamer) pop()  { r.scope = r.scope[:len(r.scope)-1] }

func (r *renamer) fail(p Pos, format string, args ...any) {
	if r.err == nil {
		r.err = newError(r.s.m.Name, p.Line, p.Col, format, args...)
	}
}

func (r *renamer) fresh() string {
	for {
		n := "$" + strconv.Itoa(r.next)
		r.next++
		if !r.used[n] {
			return n
		}
	}
}

// edit replaces the name written at p by text, after checking it is there.
func (r *renamer) edit(p Pos, name, text string) {
	o := r.s.off(p)
	rn := []rune(name)
	if o+len(rn) > len(r.s.src) || string(r.s.src[o:o+len(rn)]) != name {
		r.fail(p, "internal error: %q is not written at this position", name)
		return
	}
	r.edits = append(r.edits, textEdit{o, len(rn), text})
}

// declare binds name in the innermost scope under a fresh name written at p.
// shorthand is a `{ name }` that must become `{ name: $n }`.
func (r *renamer) declare(name string, p Pos, shorthand bool) *localBind {
	nn := r.fresh()
	text := nn
	if shorthand {
		text = name + ": " + nn
	}
	r.edit(p, name, text)
	b := &localBind{nn}
	r.scope[len(r.scope)-1][name] = b
	return b
}

func (r *renamer) lookup(name string) *localBind {
	for i := len(r.scope) - 1; i >= 0; i-- {
		if b, ok := r.scope[i][name]; ok {
			return b
		}
	}
	return nil
}

// params plans the names of fn's parameters (kept for the generic function
// itself) and writes their edits.
func (r *renamer) params(fn *FuncDecl, keep bool) map[string]string {
	m := map[string]string{}
	for i := range fn.Params {
		p := &fn.Params[i]
		if p.Bind != nil {
			r.fail(p.Pos, "destructuring cannot be part of a generic function of a compiled library yet; read the parts one by one, or ship the source")
			return m
		}
		if keep {
			m[p.Name] = p.Name
			continue
		}
		m[p.Name] = r.fresh()
		r.edit(p.Pos, p.Name, m[p.Name])
	}
	return m
}

func (r *renamer) fn(fn *FuncDecl, params map[string]string) {
	r.push()
	defer r.pop()
	for name, nn := range params {
		r.scope[len(r.scope)-1][name] = &localBind{nn}
	}
	for i := range fn.Params {
		if d := fn.Params[i].Default; d != nil {
			r.walk(d)
		}
	}
	if fn.Body != nil {
		r.walk(fn.Body)
	}
	if fn.ExprBody != nil {
		r.walk(fn.ExprBody)
	}
}

func (r *renamer) lit(l *FuncLit) {
	if !l.SelfName {
		r.fn(l.Fn, r.params(l.Fn, false))
		return
	}
	r.push()
	defer r.pop()
	r.declare(l.Fn.Name, l.Fn.NamePos, false)
	r.fn(l.Fn, r.params(l.Fn, false))
}

// stmts walks a statement list in the current scope. Nested functions are
// hoisted: their names exist from the start, and their bodies are walked at
// the end, when every `let` of the list is declared.
func (r *renamer) stmts(list []Stmt) {
	var later []func()
	for _, st := range list {
		if fs, ok := st.(*FuncStmt); ok {
			r.declare(fs.Fn.Name, fs.Fn.NamePos, false)
			later = append(later, func() { r.fn(fs.Fn, r.params(fs.Fn, false)) })
		}
	}
	for _, st := range list {
		if _, ok := st.(*FuncStmt); !ok {
			r.walk(st)
		}
	}
	for _, f := range later {
		f()
	}
}

func (r *renamer) pattern(p Pattern) {
	switch x := p.(type) {
	case *PBind:
		r.declare(x.Name, x.Pos, false)
	case *PObject:
		for _, pr := range x.Props {
			if pr.Pat == nil {
				r.declare(pr.Name, pr.Pos, true)
			} else {
				r.pattern(pr.Pat)
			}
		}
	case *PArray:
		for _, e := range x.Elems {
			r.pattern(e)
		}
	case *PQual:
		for _, e := range x.Args {
			r.pattern(e)
		}
	}
}

func (r *renamer) walk(n Node) {
	if n == nil || r.err != nil {
		return
	}
	switch x := n.(type) {
	case *Ident:
		if b := r.lookup(x.Name); b != nil && b.name != x.Name {
			r.edit(x.Pos, x.Name, b.name)
		}
	case *Block:
		r.push()
		r.stmts(x.Stmts)
		r.pop()
	case *BlockExpr:
		r.push()
		r.stmts(x.Block.Stmts)
		r.walk(x.Value)
		r.pop()
	case *VarDecl:
		if _, bound := x.Value.(*PatGet); bound || isHidden(x.Name) {
			r.fail(x.Pos, "destructuring cannot be part of a generic function of a compiled library yet; read the parts one by one, or ship the source")
			return
		}
		r.walk(x.Value)
		r.declare(x.Name, x.NamePos, false)
	case *For:
		r.push()
		r.walk(x.Init)
		r.walk(x.Cond)
		r.walk(x.Post)
		r.walk(x.Body)
		r.pop()
	case *ForOf:
		if isHidden(x.Name) {
			r.fail(x.Pos, "destructuring cannot be part of a generic function of a compiled library yet; read the parts one by one, or ship the source")
			return
		}
		r.walk(x.Iter)
		r.push()
		r.declare(x.Name, x.NamePos, false)
		r.walk(x.Body)
		r.pop()
	case *Try:
		r.walk(x.Block)
		if x.Catch != nil {
			r.push()
			if x.Name != "" {
				r.declare(x.Name, x.NamePos, false)
			}
			r.walk(x.Catch)
			r.pop()
			for _, m := range x.More {
				r.push()
				if m.Name != "" {
					r.declare(m.Name, m.NamePos, false)
				}
				r.walk(m.Body)
				r.pop()
			}
		}
		if x.Finally != nil {
			r.walk(x.Finally)
		}
	case *Switch:
		r.walk(x.Disc)
		r.push()
		for _, c := range x.Cases {
			if c.Test != nil {
				r.walk(c.Test)
			}
			r.stmts(c.Body)
		}
		r.pop()
	case *Match:
		r.walk(x.Subject)
		for _, a := range x.Arms {
			r.push()
			if a.Pat != nil {
				r.pattern(a.Pat)
			}
			if a.Guard != nil {
				r.walk(a.Guard)
			}
			r.walk(a.Body)
			r.pop()
		}
	case *FuncLit:
		r.lit(x)
	case *FuncStmt: // outside a statement list
		r.declare(x.Fn.Name, x.Fn.NamePos, false)
		r.fn(x.Fn, r.params(x.Fn, false))
	case *ObjectLit:
		for _, p := range x.Props {
			if id, ok := p.Value.(*Ident); ok && id.Pos == p.NamePos {
				if b := r.lookup(id.Name); b != nil {
					r.edit(id.Pos, id.Name, id.Name+": "+b.name)
				}
				continue
			}
			r.walk(p.Value)
		}
	case *Call:
		r.walk(x.Callee)
		for _, a := range x.Args {
			r.walk(a)
		}
	case *ClassStmt:
		r.fail(x.Decl.Pos, "a class inside a generic function cannot be part of a compiled library")
	default:
		for _, c := range children(n) {
			r.walk(c)
		}
	}
}

// rewrite is text[a:b] with the edits applied and the comments removed.
func (s *libSource) rewrite(a, b int, edits []textEdit) string {
	all := append([]textEdit{}, edits...)
	for _, c := range s.comms {
		o := s.off(Pos{Line: c.Line, Col: c.Col})
		if o >= a && o < b {
			n, text := min(len([]rune(c.Text)), b-o), ""
			if s.unit { // blank, keep the newlines: later lines stay where they are
				text = strings.Map(func(r rune) rune {
					if r == '\n' {
						return r
					}
					return ' '
				}, string([]rune(c.Text)[:n]))
			}
			all = append(all, textEdit{o, n, text})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].off < all[j].off })
	out := make([]rune, 0, b-a)
	at := a
	for _, e := range all {
		if e.off < at || e.off >= b {
			continue
		}
		out = append(out, s.src[at:e.off]...)
		out = append(out, []rune(e.text)...)
		at = min(e.off+e.n, b)
	}
	out = append(out, s.src[at:b]...)
	return string(out)
}

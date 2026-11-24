package compiler

import (
	"github.com/diogofranco85/tsx-vm/stdlib"
	"github.com/diogofranco85/tsx-vm/vm"
)

// Exceptions, do-while and tuples (stage 10); see spec/types.md §10 and §2b.

// preludeClasses are the classes stdlib/error.tsv declares. A program that
// names one, or uses `try` or `throw`, gets the prelude.
var preludeClasses = map[string]bool{
	"Error": true, "TypeError": true, "RangeError": true, "SyntaxError": true, "ReferenceError": true,
}

// addPrelude puts the Error hierarchy before the program's own classes. It
// is written in TSX-VM (stdlib/error.tsv), as AGENTS.md asks of whatever the
// language can express, and compiled with the program: there is one module,
// so there is nothing to link.
func (c *checker) addPrelude(f *File) error {
	if !f.UsesErrors {
		return nil
	}
	for _, d := range f.Classes {
		if preludeClasses[d.Name] {
			return c.errAt(d.NamePos, "cannot redeclare the built-in class %q", d.Name)
		}
	}
	for _, d := range f.Interfaces {
		if preludeClasses[d.Name] {
			return c.errAt(d.NamePos, "cannot redeclare the built-in class %q", d.Name)
		}
	}
	for _, d := range f.Aliases {
		if preludeClasses[d.Name] {
			return c.errAt(d.NamePos, "cannot redeclare the built-in class %q", d.Name)
		}
	}
	for _, d := range f.Enums {
		if preludeClasses[d.Name] {
			return c.errAt(d.NamePos, "cannot redeclare the built-in class %q", d.Name)
		}
	}
	pre, err := Parse(stdlib.ErrorPrelude, "error.tsv")
	if err != nil {
		return err
	}
	f.Classes = append(pre.Classes, f.Classes...)
	f.Stmts = append(pre.Stmts, f.Stmts...)
	return nil
}

// errorType is the class Error, present whenever a program can throw.
func (c *checker) errorType() Type { return c.classes["Error"].typ }

// isErrorType reports a non-null Error, an Error subclass or a union of them.
func (c *checker) isErrorType(t Type) bool {
	k, ok := c.classes["Error"]
	return ok && !t.IsNullable() && t.classy() && t.every(func(p Type) bool {
		return p.obj().class.extends(k)
	})
}

// throwStmt checks `throw e`: e must be an Error (spec/types.md §10), so a
// catch block always knows what it holds.
func (c *checker) throwStmt(x *Throw) error {
	t, err := c.value(x.Value, "'throw'")
	if err != nil {
		return err
	}
	if c.isErrorType(t) {
		return nil
	}
	if s, ok := x.Value.(*StringLit); ok {
		return c.errAt(x.Value.Position(), "only an Error can be thrown, found string; use 'throw new Error(%q)'", s.Value)
	}
	return c.errAt(x.Value.Position(), "only an Error can be thrown, found %s; use 'throw new Error(...)'", t)
}

// tryStmt checks try/catch/finally. The catch and finally blocks may run
// after any point of the try (and finally after any point of the catch), so
// they start without the refinements those blocks may break.
func (c *checker) tryStmt(x *Try) error {
	if err := c.stmt(x.Block); err != nil {
		return err
	}
	if x.Catch != nil {
		c.invalidateEffects(x.Block)
		if err := c.catchClause(x); err != nil {
			return err
		}
	}
	if x.Finally != nil {
		regions := []Node{x.Block}
		if x.Catch != nil {
			regions = append(regions, x.Catch)
		}
		c.invalidateEffects(regions...)
		return c.stmt(x.Finally)
	}
	return nil
}

// catchClause declares the binding, of type Error, in the catch block's own
// scope, so redeclaring it there is an error as in JavaScript.
func (c *checker) catchClause(x *Try) error {
	pop := c.pushScope()
	defer pop()
	if x.Name != "" {
		et := c.errorType()
		if x.Declared != nil {
			t, err := c.resolve(x.Declared)
			if err != nil {
				return err
			}
			if t != et {
				return c.errAt(x.Declared.Pos, "a catch variable can only be annotated as 'Error', found %s; narrow it with 'instanceof'", t)
			}
		}
		c.declare(x, x.Name, et, false)
	}
	if err := c.checkStmts(x.Catch.Stmts); err != nil {
		return err
	}
	c.info.ScopeSyms[x.Catch] = c.scope.order
	return nil
}

// doWhile checks `do body while (cond)`. The condition runs after the body,
// in the loop's scope, and the next iteration sees what the body assigned.
func (c *checker) doWhile(x *DoWhile) error {
	c.invalidateEffects(x.Cond, x.Body)
	c.fn.loopDepth++
	err := c.branch(x.Body, nil)
	c.fn.loopDepth--
	if err != nil {
		return err
	}
	return c.condition(x.Cond, "do...while")
}

// callsNever reports an expression statement calling a function that
// returns never: control does not come back from it.
func (c *checker) callsNever(s Stmt) bool {
	es, ok := s.(*ExprStmt)
	if !ok {
		return false
	}
	_, isCall := es.Expr.(*Call)
	return isCall && c.info.Types[es.Expr] == TypeNever
}

// tryEnds reports whether a try statement never completes normally by f:
// its finally does not, or its try block and its catch (if any) do not.
func tryEnds(x *Try, f func(Stmt) bool) bool {
	if x.Finally != nil && f(x.Finally) {
		return true
	}
	return f(x.Block) && (x.Catch == nil || f(x.Catch))
}

// hasLoopJump reports a break or continue in s outside nested functions; a
// do-while whose body has one may finish even if the body seems to return.
func hasLoopJump(n Node) bool {
	switch n.(type) {
	case *Break, *Continue:
		return true
	case *FuncLit, *FuncStmt:
		return false
	}
	for _, ch := range children(n) {
		if hasLoopJump(ch) {
			return true
		}
	}
	return false
}

// --- tuples ---

// resolveTuple resolves `[A, B]`.
func (c *checker) resolveTuple(n *TypeNode) (Type, error) {
	elems := make([]Type, len(n.Tuple))
	for i, e := range n.Tuple {
		t, err := c.resolve(e)
		if err != nil {
			return TypeInvalid, err
		}
		if t == TypeVoid {
			return TypeInvalid, c.errAt(e.Pos, "'void' cannot be a tuple element type")
		}
		elems[i] = t
	}
	return TupleOf(elems), nil
}

// tupleLit checks an array literal against an expected tuple type: one
// element per position, each assignable to that position's type.
func (c *checker) tupleLit(lit *ArrayLit, want Type) (Type, error) {
	elems := want.TupleElems()
	if len(lit.Elems) != len(elems) {
		return TypeInvalid, c.errAt(lit.Pos, "the tuple %s needs %d element(s), found %d", want, len(elems), len(lit.Elems))
	}
	for i, el := range lit.Elems {
		got, err := c.expect(el, elems[i])
		if err != nil {
			return TypeInvalid, err
		}
		if !assignable(got, elems[i]) {
			return TypeInvalid, c.errAt(el.Position(), "tuple element %d expects %s, found %s", i+1, elems[i], got)
		}
	}
	c.info.Types[lit] = want
	return want, nil
}

// tupleIndex is the type of `t[i]` on a tuple: the position's type for a
// constant index, which must be in range, or the union of every element
// type for a computed one.
func (c *checker) tupleIndex(x *Index, t Type) (Type, error) {
	elems := t.TupleElems()
	n, ok := x.Index.(*NumberLit)
	if !ok {
		return UnionOf(elems), nil
	}
	if n.Value != float64(int(n.Value)) || n.Value < 0 || int(n.Value) >= len(elems) {
		return TypeInvalid, c.errAt(x.Index.Position(), "index %s is out of range for the tuple %s of length %d",
			vm.FormatNumber(n.Value), t, len(elems))
	}
	return elems[int(n.Value)], nil
}

// tupleElem is the type a for-of over a tuple binds: any element's.
func tupleElem(t Type) Type { return UnionOf(t.TupleElems()) }

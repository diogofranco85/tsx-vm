package compiler

import (
	"github.com/diogofranco85/tsx-vm/vm"
)

// Exceptions, do-while and tuples (stage 10); see spec/types.md §10 and §2b.

// preludeClasses are the classes stdlib/error.tsv declares. A program that
// names one, or uses `try` or `throw`, gets the prelude.
var preludeClasses = map[string]bool{
	"Error": true, "TypeError": true, "RangeError": true, "SyntaxError": true, "ReferenceError": true, "URIError": true,
	"NetError": true, "FetchError": true,
	"BufferRangeError": true, "BufferTypeError": true, "SuppressedError": true,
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
		if err := c.catchClauses(x); err != nil {
			return err
		}
	}
	if x.Finally != nil {
		regions := []Node{x.Block}
		if x.Catch != nil {
			regions = append(regions, x.Catch)
			for _, m := range x.More {
				regions = append(regions, m.Body)
			}
		}
		c.invalidateEffects(regions...)
		return c.stmt(x.Finally)
	}
	return nil
}

// catchClauses checks every catch clause in order. A clause typed with an
// Error class (or a union of them) only catches those; an untyped one, or
// one typed `Error`, catches everything and must be the last.
func (c *checker) catchClauses(x *Try) error {
	var seen []Type // the classes earlier clauses catch
	caughtAll := false
	each := func(key Node, name string, declared *TypeNode, body *Block, at Pos) error {
		if caughtAll {
			return c.errAt(at, "this catch clause is unreachable: an earlier catch clause without a type (or typed 'Error') catches everything; put it last")
		}
		et := c.errorType()
		t := et
		if declared != nil {
			if name == "" {
				return c.errAt(declared.Pos, "a catch type needs a variable name, as in 'catch (e: %s)'", declared)
			}
			var err error
			if t, err = c.resolve(declared); err != nil {
				return err
			}
			if !c.isErrorType(t) {
				return c.errAt(declared.Pos, "a catch variable can only be typed as an Error class or a union of them, found %s", t)
			}
		}
		if containsPart(t, et) {
			caughtAll = true
		} else {
			if c.coveredBy(t, seen) {
				return c.errAt(declared.Pos, "this catch clause is unreachable: %s is already caught by an earlier clause", t)
			}
			c.info.Catches[key] = t
			seen = append(seen, t.parts()...)
		}
		return c.catchBody(key, name, t, body)
	}
	if err := each(x, x.Name, x.Declared, x.Catch, x.Catch.Pos); err != nil {
		return err
	}
	for _, m := range x.More {
		c.invalidateEffects(x.Block)
		if err := each(m, m.Name, m.Declared, m.Body, m.Pos); err != nil {
			return err
		}
	}
	return nil
}

func containsPart(t, p Type) bool {
	for _, q := range t.parts() {
		if q == p {
			return true
		}
	}
	return false
}

// coveredBy reports whether every class of t is, or extends, a class in by.
func (c *checker) coveredBy(t Type, by []Type) bool {
	return t.every(func(p Type) bool {
		for _, q := range by {
			if p.obj().class.extends(q.obj().class) {
				return true
			}
		}
		return false
	})
}

// catchBody declares the binding, of type t, in the catch block's own
// scope, so redeclaring it there is an error as in JavaScript.
func (c *checker) catchBody(key Node, name string, t Type, body *Block) error {
	pop := c.pushScope()
	defer pop()
	if name != "" {
		c.declare(key, name, t, false)
	}
	if err := c.checkStmts(body.Stmts); err != nil {
		return err
	}
	c.info.ScopeSyms[body] = c.scope.order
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
	if !f(x.Block) {
		return false
	}
	if x.Catch == nil {
		return true
	}
	// A filtering catch may not run: the error then leaves the function, so
	// the try itself ends too, but the others still have to end.
	if !f(x.Catch) {
		return false
	}
	for _, m := range x.More {
		if !f(m.Body) {
			return false
		}
	}
	return true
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
	for _, el := range lit.Elems {
		if sp, ok := el.(*Spread); ok {
			if _, packed := c.restLits[lit]; packed {
				return TypeInvalid, c.errAt(sp.Pos, "cannot spread into the rest parameter of tuple type %s; its arguments are written one by one", want)
			}
			return TypeInvalid, c.errAt(sp.Pos, "cannot spread into the tuple %s; spread into an array instead", want)
		}
	}
	_, packed := c.restLits[lit]
	if len(lit.Elems) != len(elems) && packed {
		return TypeInvalid, c.restArity(lit, want)
	}
	if len(lit.Elems) != len(elems) {
		return TypeInvalid, c.errAt(lit.Pos, "the tuple %s needs %d element(s), found %d", want, len(elems), len(lit.Elems))
	}
	for i, el := range lit.Elems {
		got, err := c.expect(el, elems[i])
		if err != nil {
			return TypeInvalid, err
		}
		if !assignable(got, elems[i]) && packed {
			return TypeInvalid, c.restElem(lit, i, elems[i], got, el)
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

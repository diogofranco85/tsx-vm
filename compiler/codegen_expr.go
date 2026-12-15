package compiler

import "github.com/diogofranco85/tsx-vm/vm"

// Code generation of the stage-20 expressions. A pipe and a postfix `?` are
// emitted from the block expression the checker lowered them to.

// blockExpr emits the statements of a block expression, then its value.
func (g *gen) blockExpr(x *BlockExpr) error {
	if err := g.enterScope(x.Block); err != nil {
		return err
	}
	if err := g.block(x.Block); err != nil {
		return err
	}
	return g.expr(x.Value)
}

// match emits the arms in order: each tests its steps, jumping to the next
// arm when one fails, and leaves its body's value for the end label. The
// checker proved the match exhaustive, so the last arm's failure jumps are
// never taken.
func (g *gen) match(x *Match) error {
	plan := g.info.Matches[x]
	if err := g.enterScope(x); err != nil {
		return err
	}
	if err := g.stmt(plan.Subject); err != nil {
		return err
	}
	var ends []int
	for i, arm := range x.Arms {
		if err := g.enterScope(arm); err != nil {
			return err
		}
		var fails []int
		for _, st := range plan.Arms[i] {
			if st.Decl != nil {
				if err := g.stmt(st.Decl); err != nil {
					return err
				}
				continue
			}
			g.mark(st.Test.Position())
			if err := g.expr(st.Test); err != nil {
				return err
			}
			fails = append(fails, g.emitJump(vm.OpJumpIfFalse))
			g.pop(1)
		}
		if err := g.expr(arm.Body); err != nil {
			return err
		}
		ends = append(ends, g.emitJump(vm.OpJump))
		if plan.Result != TypeVoid {
			g.pop(1)
		}
		for _, at := range fails {
			g.patch(at)
		}
		if i == len(x.Arms)-1 && len(fails) > 0 && plan.Result != TypeVoid {
			// Exhaustive, so this is never reached; it gives the failure
			// jumps a target that leaves no value expected on the stack.
			g.emit(vm.OpHalt)
		}
	}
	for _, at := range ends {
		g.patch(at)
	}
	if plan.Result != TypeVoid {
		g.push(1)
	}
	return nil
}

// args emits call arguments left to right. When the checker reordered named
// arguments, each is evaluated in source order into a temporary and then
// loaded in parameter order.
func (g *gen) args(args []Expr) error {
	order := g.info.ArgOrder[firstArg(args)]
	temps := map[Expr]int{}
	for _, e := range order {
		if err := g.expr(e); err != nil {
			return err
		}
		temps[e] = g.temp()
		g.emitU16(vm.OpStoreLocal, temps[e])
		g.pop(1)
	}
	for _, arg := range args {
		if t, ok := temps[arg]; ok {
			g.emitU16(vm.OpLoadLocal, t)
			g.push(1)
		} else if err := g.expr(arg); err != nil {
			return err
		}
	}
	return nil
}

func firstArg(args []Expr) Expr {
	if len(args) == 0 {
		return nil
	}
	return args[0]
}

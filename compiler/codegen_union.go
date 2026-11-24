package compiler

import (
	"encoding/binary"
	"sort"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Switch and literal constants (stage 9c); see spec/bytecode.md, "Control
// flow".

// pushLiteral pushes the value of a literal type, such as an enum member.
func (g *gen) pushLiteral(t Type) error {
	l := t.lit()
	switch l.base {
	case TypeString:
		idx, err := g.constString(l.str)
		if err != nil {
			return err
		}
		g.emitU32(vm.OpPushConst, idx)
		g.push(1)
	case TypeNumber:
		return g.pushNumber(l.num)
	default:
		g.emit(map[bool]vm.Opcode{true: vm.OpPushTrue, false: vm.OpPushFalse}[l.b])
		g.push(1)
	}
	return nil
}

// switchStmt emits a switch: a jump table when every case is a constant
// and the scrutinee fits one (SWITCH_STR for strings, SWITCH_I32 when every
// possible value is an integer in i32 range), otherwise a chain of
// comparisons. Either way the clause bodies follow in source order, so a
// clause without a break falls into the next, as in JavaScript.
func (g *gen) switchStmt(x *Switch) error {
	g.mark(x.Pos)
	if err := g.expr(x.Disc); err != nil {
		return err
	}
	var entries [][]int // where each clause's jump targets are patched
	var toDefault int
	switch g.tableKind(x) {
	case vm.OpSwitchStr:
		entries, toDefault = g.switchTable(x, vm.OpSwitchStr)
	case vm.OpSwitchI32:
		g.emit(vm.OpNumToI32)
		entries, toDefault = g.switchTable(x, vm.OpSwitchI32)
	default:
		var err error
		if entries, toDefault, err = g.compareChain(x); err != nil {
			return err
		}
	}
	ctx := &loopCtx{isSwitch: true}
	g.loops = append(g.loops, ctx)
	defaultAt := -1
	for i, cl := range x.Cases {
		for _, at := range entries[i] {
			g.patch(at)
		}
		if cl.Test == nil {
			defaultAt = len(g.code)
		}
		if err := g.enterScope(cl); err != nil {
			return err
		}
		for _, s := range cl.Body {
			if err := g.stmt(s); err != nil {
				return err
			}
		}
	}
	g.loops = g.loops[:len(g.loops)-1]
	if defaultAt >= 0 {
		g.patchTo(toDefault, defaultAt)
	} else {
		g.patch(toDefault)
	}
	for _, at := range ctx.breaks {
		g.patch(at)
	}
	return nil
}

// tableKind picks SWITCH_STR or SWITCH_I32, or 0 for a compare chain.
func (g *gen) tableKind(x *Switch) vm.Opcode {
	for _, cl := range x.Cases {
		if _, ok := g.info.CaseConsts[cl]; cl.Test != nil && !ok {
			return 0
		}
	}
	st := g.info.Types[x.Disc]
	switch g.info.SwitchBase[x] {
	case TypeString:
		return vm.OpSwitchStr
	case TypeNumber:
		// NUM_TO_I32 traps on a fraction, so only a scrutinee whose every
		// value is a small integer may take the table.
		if finite(st) && st.every(func(p Type) bool { return isInt32(p.lit().num) }) {
			return vm.OpSwitchI32
		}
	}
	return 0
}

// switchTable emits the jump table with placeholder targets. Keys are
// sorted, as the loader requires; each case's target is patched to its
// clause, the default to the default clause or the end.
func (g *gen) switchTable(x *Switch, op vm.Opcode) ([][]int, int) {
	type entry struct {
		clause int
		num    int32
		str    string
		key    uint32
	}
	var es []entry
	for i, cl := range x.Cases {
		if lit, ok := g.info.CaseConsts[cl]; ok {
			l := lit.lit()
			e := entry{clause: i, num: int32(l.num), str: l.str}
			if op == vm.OpSwitchStr {
				idx, _ := g.constString(l.str)
				e.key = uint32(idx)
			} else {
				e.key = uint32(e.num)
			}
			es = append(es, e)
		}
	}
	sort.Slice(es, func(i, j int) bool {
		if op == vm.OpSwitchStr {
			return vm.LessUTF16(es[i].str, es[j].str)
		}
		return es[i].num < es[j].num
	})
	g.code = append(g.code, byte(op))
	g.code = binary.LittleEndian.AppendUint32(g.code, uint32(len(es)))
	entries := make([][]int, len(x.Cases))
	for _, e := range es {
		g.code = binary.LittleEndian.AppendUint32(g.code, e.key)
		entries[e.clause] = append(entries[e.clause], len(g.code))
		g.code = binary.LittleEndian.AppendUint32(g.code, 0)
	}
	toDefault := len(g.code)
	g.code = binary.LittleEndian.AppendUint32(g.code, 0)
	g.pop(1)
	return entries, toDefault
}

// compareChain stores the scrutinee and tests each case in order, the way
// JavaScript evaluates them, jumping to the first that is equal.
func (g *gen) compareChain(x *Switch) ([][]int, int, error) {
	tmp := Ref{Slot: g.temp()}
	g.store(tmp)
	entries := make([][]int, len(x.Cases))
	for i, cl := range x.Cases {
		if cl.Test == nil {
			continue
		}
		g.mark(cl.Pos)
		g.load(tmp)
		if err := g.expr(cl.Test); err != nil {
			return nil, 0, err
		}
		if err := g.operator(cl.Pos, PuncStrictEq, g.info.SwitchBase[x]); err != nil {
			return nil, 0, err
		}
		entries[i] = append(entries[i], g.emitJump(vm.OpJumpIfTrue))
		g.pop(1)
	}
	return entries, g.emitJump(vm.OpJump), nil
}

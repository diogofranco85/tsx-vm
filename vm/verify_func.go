package vm

import (
	"fmt"
	"slices"
)

// vstate is the abstract machine state before an instruction: the type of
// every operand stack slot and of every local slot.
type vstate struct {
	stack []uint32
	loc   []uint32
}

func (s *vstate) clone() *vstate {
	return &vstate{stack: append([]uint32(nil), s.stack...), loc: append([]uint32(nil), s.loc...)}
}

// fverify checks one function.
type fverify struct {
	v     *verifier
	a     *arena
	p     *Program
	f     *Function
	idx   int
	decl  []uint32 // declared type of every local
	in    map[int]*vstate
	todo  []int
	insts map[int]instruction
	hints map[int]uint32
	// work and slots bound the verifier's own cost, which the instruction
	// count does not: every state cloned, merged or compared costs its
	// locals and stack, and every state kept costs memory (a 65535-local
	// function with 20000 jump targets would hold 5 GB).
	work, slots int
	hlast       map[int][]uint32 // handler pc -> locals last merged into it
}

// Budgets of one function's verification, in state slots.
const (
	maxVerifyWork  = 100_000_000
	maxVerifySlots = 32_000_000
)

func (fv *fverify) charge(n int, keep bool) error {
	fv.work += n
	if keep {
		fv.slots += n
	}
	if fv.work > maxVerifyWork || fv.slots > maxVerifySlots {
		return fmt.Errorf("verify: function %q: its %d locals and %d jump targets and handlers make the verifier copy more than %d state slots (%d kept); it is rejected as too costly to verify",
			fv.f.Name, fv.f.LocalCount, len(fv.in), maxVerifyWork, maxVerifySlots)
	}
	return nil
}

func (v *verifier) function(idx int, f *Function) error {
	fv := &fverify{v: v, a: v.a, p: v.p, f: f, idx: idx, in: map[int]*vstate{}, insts: map[int]instruction{}, hints: map[int]uint32{}, hlast: map[int][]uint32{}}
	fv.decl = make([]uint32, len(f.LocalTypes))
	for i, t := range f.LocalTypes {
		fv.decl[i] = v.canon[t]
	}
	for _, h := range f.Hints {
		fv.hints[int(h.PC)] = v.canon[h.VT]
	}
	for pc := 0; pc < len(f.Code); {
		ins, err := decode(f.Code, pc)
		if err != nil {
			return fmt.Errorf("verify: function %q: %w", f.Name, err)
		}
		fv.insts[pc] = ins
		pc += ins.Size
	}
	entry := &vstate{loc: append([]uint32(nil), fv.decl...)}
	for i := 0; i < int(f.ParamCount); i++ {
		entry.loc[i] = fv.unwrapCell(fv.decl[i])
	}
	fv.in[0] = entry
	fv.todo = []int{0}
	budget := 64*len(fv.insts) + 1024
	for len(fv.todo) > 0 {
		pc := fv.todo[len(fv.todo)-1]
		fv.todo = fv.todo[:len(fv.todo)-1]
		if budget--; budget < 0 {
			return fv.fail(pc, "verification did not converge")
		}
		if err := fv.run(pc); err != nil {
			return err
		}
	}
	return nil
}

// unwrapCell is the type a parameter holds on entry: its argument, whatever
// cell the compiler later puts in the slot.
func (fv *fverify) unwrapCell(t uint32) uint32 {
	if c := fv.a.ext(t, VTCell); c != 0 && fv.a.only(t, VTCell) {
		return fv.a.nodes[c].Elem
	}
	return t
}

type vfail struct{ msg string }

func (fv *fverify) fail(pc int, format string, args ...any) error {
	op := "?"
	if ins, ok := fv.insts[pc]; ok {
		op = ins.Op.Name()
	}
	return fmt.Errorf("verify: function %q at %#x (%s): %s", fv.f.Name, pc, op, fmt.Sprintf(format, args...))
}

// merge records st as the state at target and queues it when it grew.
func (fv *fverify) merge(from, target int, st *vstate) error {
	n := len(st.loc) + len(st.stack)
	old := fv.in[target]
	if err := fv.charge(n, old == nil); err != nil {
		return err
	}
	if old == nil {
		fv.in[target] = st.clone()
		fv.todo = append(fv.todo, target)
		return nil
	}
	if len(old.stack) != len(st.stack) {
		return fv.fail(from, "the stack holds %d value(s) here but %d on another path reaching %#x", len(st.stack), len(old.stack), target)
	}
	changed := false
	for i, t := range st.stack {
		if j := fv.a.join(old.stack[i], t); j != old.stack[i] {
			old.stack[i], changed = j, true
		}
	}
	for i, t := range st.loc {
		if j := fv.a.join(old.loc[i], t); j != old.loc[i] {
			old.loc[i], changed = j, true
		}
	}
	if changed {
		fv.todo = append(fv.todo, target)
	}
	return nil
}

// run interprets straight-line code from pc until a terminator or a point
// already merged.
func (fv *fverify) run(pc int) error {
	st := fv.in[pc].clone()
	f := fv.f
	if err := fv.charge(len(st.loc)+len(st.stack), false); err != nil {
		return err
	}
	for {
		ins, ok := fv.insts[pc]
		if !ok {
			return fv.fail(pc, "execution reaches the middle of an instruction")
		}
		// Every handler covering pc may receive control with the locals as
		// they are before this instruction.
		for _, h := range f.Handlers {
			if int(h.StartPC) <= pc && pc < int(h.EndPC) {
				// Unchanged locals add nothing to what the last pass merged.
				if slices.Equal(fv.hlast[int(h.HandlerPC)], st.loc) {
					if err := fv.charge(len(st.loc)+1, false); err != nil {
						return err
					}
					continue
				}
				if err := fv.charge(len(st.loc), true); err != nil {
					return err
				}
				fv.hlast[int(h.HandlerPC)] = append([]uint32(nil), st.loc...)
				hs := &vstate{stack: []uint32{fv.a.objAny}, loc: st.loc}
				if err := fv.merge(pc, int(h.HandlerPC), hs); err != nil {
					return err
				}
			}
		}
		next := pc + ins.Size
		term, targets, err := fv.step(pc, ins, st)
		if err != nil {
			return err
		}
		if fv.a.spent {
			return fv.fail(pc, "the program's type declarations make the verifier compare more than %d type pairs; it is rejected as too costly to verify", maxOverlapWork)
		}
		if len(st.stack) > int(f.MaxStack) {
			return fv.fail(pc, "the stack reaches %d value(s) but maxStack is %d", len(st.stack), f.MaxStack)
		}
		for _, t := range targets {
			if err := fv.merge(pc, t, st); err != nil {
				return err
			}
		}
		if term {
			return nil
		}
		if next >= len(f.Code) {
			return fv.fail(pc, "execution falls off the end of the function")
		}
		// A point other code already reaches is merged, not re-walked.
		if _, seen := fv.in[next]; seen {
			return fv.merge(pc, next, st)
		}
		pc = next
	}
}

func (fv *fverify) pop(pc int, st *vstate, n int) ([]uint32, error) {
	if len(st.stack) < n {
		return nil, fv.fail(pc, "needs %d operand(s) but the stack holds %d", n, len(st.stack))
	}
	vals := append([]uint32(nil), st.stack[len(st.stack)-n:]...)
	st.stack = st.stack[:len(st.stack)-n]
	return vals, nil
}

func (fv *fverify) push(st *vstate, t uint32) { st.stack = append(st.stack, t) }

// pushRet pushes a call's result, nothing for void.
func (fv *fverify) pushRet(st *vstate, t uint32) {
	if t != 0 {
		fv.push(st, t)
	}
}

// want checks that operand i (1 is the deepest of n) can have kind k.
func (fv *fverify) want(pc int, vals []uint32, i int, k VTKind) error {
	if !fv.a.has(vals[i], k) {
		return fv.fail(pc, "operand %d is %s, expected %s", i+1, fv.a.text(vals[i]), vtKindNames[k])
	}
	return nil
}

func (fv *fverify) wantType(pc int, what string, got, want uint32) error {
	if !fv.a.overlap(got, want) {
		return fv.fail(pc, "%s is %s, expected %s", what, fv.a.text(got), fv.a.text(want))
	}
	return nil
}

func (fv *fverify) wantAll(pc int, vals []uint32, k VTKind) error {
	for i := range vals {
		if err := fv.want(pc, vals, i, k); err != nil {
			return err
		}
	}
	return nil
}

// numeric opcodes: operands and result kind, by opcode group.
func numKind(op Opcode) (VTKind, bool) {
	switch {
	case op >= OpAddNum && op <= OpNegNum:
		return VTNumber, true
	case op >= OpAddI32 && op <= OpNegI32:
		return VTI32, true
	case op >= OpAddI64 && op <= OpNegI64:
		return VTI64, true
	case op >= OpAddBig && op <= OpNegBig:
		return VTBigint, true
	}
	return 0, false
}

func isNeg(op Opcode) bool {
	return op == OpNegNum || op == OpNegI32 || op == OpNegI64 || op == OpNegBig
}

func cmpKind(op Opcode) (VTKind, bool) {
	switch {
	case op >= OpEqNum && op <= OpGeNum:
		return VTNumber, true
	case op >= OpEqI32 && op <= OpGeI32:
		return VTI32, true
	case op >= OpEqI64 && op <= OpGeI64:
		return VTI64, true
	case op >= OpEqBig && op <= OpLeBig:
		return VTBigint, true
	case op == OpEqBool || op == OpNeBool:
		return VTBool, true
	case op == OpEqStr || op == OpNeStr || op == OpLtStr:
		return VTString, true
	}
	return 0, false
}

func (fv *fverify) kindType(k VTKind) uint32 {
	return fv.a.intern(VTNode{Kind: k})
}

// step applies one instruction to st. It reports whether control cannot fall
// through, and the offsets control may jump to.
func (fv *fverify) step(pc int, ins instruction, st *vstate) (term bool, targets []int, err error) {
	a, p, f := fv.a, fv.p, fv.f
	op := ins.Op

	if k, ok := numKind(op); ok {
		n := 2
		if isNeg(op) {
			n = 1
		}
		vals, err := fv.pop(pc, st, n)
		if err != nil {
			return false, nil, err
		}
		if err := fv.wantAll(pc, vals, k); err != nil {
			return false, nil, err
		}
		fv.push(st, fv.kindType(k))
		return false, nil, nil
	}
	if k, ok := cmpKind(op); ok {
		vals, err := fv.pop(pc, st, 2)
		if err != nil {
			return false, nil, err
		}
		if err := fv.wantAll(pc, vals, k); err != nil {
			return false, nil, err
		}
		fv.push(st, a.boolean)
		return false, nil, nil
	}

	switch op {
	case OpHalt:
		return true, nil, nil
	case OpPop:
		_, err = fv.pop(pc, st, 1)
	case OpDup:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err == nil {
			fv.push(st, v[0])
			fv.push(st, v[0])
		}
	case OpSwap:
		var v []uint32
		if v, err = fv.pop(pc, st, 2); err == nil {
			fv.push(st, v[1])
			fv.push(st, v[0])
		}
	case OpPushConst:
		t := a.str
		switch p.Constants[ins.u32(0)].Kind {
		case ConstNumber:
			t = a.num
		case ConstI32:
			t = a.i32
		case ConstI64:
			t = a.i64
		case ConstBigint:
			t = a.big
		}
		fv.push(st, t)
	case OpPushTrue, OpPushFalse:
		fv.push(st, a.boolean)
	case OpPushNull:
		fv.push(st, a.null)
	case OpPushI32_0, OpPushI32_1:
		fv.push(st, a.i32)

	case OpLoadLocal:
		fv.push(st, st.loc[ins.u16(0)])
	case OpStoreLocal:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err == nil {
			slot := ins.u16(0)
			err = fv.wantType(pc, "the value stored in local "+fmt.Sprint(slot), v[0], fv.decl[slot])
		}
	case OpLoadUpvalue:
		fv.push(st, fv.v.canon[f.Upvalues[ins.u16(0)].VT])
	case OpStoreUpvalue:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err == nil {
			err = fv.wantType(pc, "the value stored in upvalue", v[0], fv.v.canon[f.Upvalues[ins.u16(0)].VT])
		}
	case OpLoadGlobal:
		fv.push(st, fv.v.canon[p.GlobalTypes[ins.u32(0)]])
	case OpStoreGlobal:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err == nil {
			err = fv.wantType(pc, "the value stored in global "+p.Globals[ins.u32(0)], v[0], fv.v.canon[p.GlobalTypes[ins.u32(0)]])
		}
	case OpNewCell:
		slot := ins.u16(0)
		if !a.only(fv.decl[slot], VTCell) {
			return false, nil, fv.fail(pc, "local %d is declared %s, not a cell", slot, a.text(fv.decl[slot]))
		}
		st.loc[slot] = fv.decl[slot]
	case OpLoadCell:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err == nil {
			if err = fv.want(pc, v, 0, VTCell); err == nil {
				fv.push(st, a.elemOf(v[0], VTCell))
			}
		}
	case OpStoreCell:
		var v []uint32
		if v, err = fv.pop(pc, st, 2); err == nil {
			if err = fv.want(pc, v, 1, VTCell); err == nil {
				err = fv.wantType(pc, "operand 1", v[0], a.elemOf(v[1], VTCell))
			}
		}

	case OpConcatStr:
		var v []uint32
		if v, err = fv.pop(pc, st, 2); err == nil {
			if err = fv.wantAll(pc, v, VTString); err == nil {
				fv.push(st, a.str)
			}
		}
	case OpEqRef, OpNeRef:
		if _, err = fv.pop(pc, st, 2); err == nil {
			fv.push(st, a.boolean)
		}
	case OpEqNull, OpNeNull:
		if _, err = fv.pop(pc, st, 1); err == nil {
			fv.push(st, a.boolean)
		}
	case OpNot:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err == nil {
			if err = fv.want(pc, v, 0, VTBool); err == nil {
				fv.push(st, a.boolean)
			}
		}
	case OpBitAnd, OpBitOr, OpBitXor, OpShl, OpShr, OpUshr, OpBitNot:
		n := 2
		if op == OpBitNot {
			n = 1
		}
		var v []uint32
		if v, err = fv.pop(pc, st, n); err == nil {
			res, kind := a.i32, VTI32
			switch {
			case a.has(v[0], VTI32):
			case a.has(v[0], VTI64):
				res, kind = a.i64, VTI64
			case a.has(v[0], VTNumber):
				res, kind = a.num, VTNumber
			case a.has(v[0], VTBigint) && op != OpUshr:
				res, kind = a.big, VTBigint
			default:
				err = fv.fail(pc, "operand is %s, expected i32, i64, number or bigint (no USHR on bigint)", a.text(v[0]))
			}
			for i := 1; err == nil && i < len(v); i++ {
				if !a.has(v[i], kind) {
					err = fv.fail(pc, "operands are %s and %s, expected the same type", a.text(v[0]), a.text(v[i]))
				}
			}
			if err == nil {
				fv.push(st, res)
			}
		}

	case OpNumToI32, OpNumToI64, OpI32ToNum, OpI64ToNum, OpI32ToI64, OpI64ToI32, OpBigToI64, OpToBig, OpToStr:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err != nil {
			break
		}
		from, to := VTNumber, a.num
		switch op {
		case OpNumToI32:
			to = a.i32
		case OpNumToI64:
			to = a.i64
		case OpI32ToNum:
			from = VTI32
		case OpI64ToNum:
			from = VTI64
		case OpI32ToI64:
			from, to = VTI32, a.i64
		case OpI64ToI32:
			from, to = VTI64, a.i32
		case OpBigToI64:
			from, to = VTBigint, a.i64
		case OpToBig:
			to = a.big
			if !a.has(v[0], VTNumber) && !a.has(v[0], VTI32) && !a.has(v[0], VTI64) {
				err = fv.fail(pc, "operand 1 is %s, expected a number, i32 or i64", a.text(v[0]))
			}
		case OpToStr:
			to = a.str
		}
		if err == nil && op != OpToBig && op != OpToStr {
			err = fv.want(pc, v, 0, from)
		}
		if err == nil {
			fv.push(st, to)
		}

	case OpJump:
		return true, []int{int(ins.u32(0))}, nil
	case OpJumpIfFalse, OpJumpIfTrue, OpJumpIfNull, OpJumpIfNotNull:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err != nil {
			break
		}
		if op == OpJumpIfFalse || op == OpJumpIfTrue {
			if err = fv.want(pc, v, 0, VTBool); err != nil {
				break
			}
		}
		if int(ins.u32(0)) <= pc && op != OpJumpIfTrue {
			return false, nil, fv.fail(pc, "a loop closes with JUMP or JUMP_IF_TRUE; the interpreter checks for an interrupt only there")
		}
		return false, []int{int(ins.u32(0))}, nil
	case OpSwitchI32, OpSwitchStr:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err != nil {
			break
		}
		k := VTI32
		if op == OpSwitchStr {
			k = VTString
		}
		if err = fv.want(pc, v, 0, k); err != nil {
			break
		}
		for _, e := range ins.Table {
			targets = append(targets, int(e.Target))
		}
		targets = append(targets, int(ins.Defalt))
		for _, t := range targets {
			if t <= pc {
				return true, nil, fv.fail(pc, "a switch jumps backward; a loop closes with JUMP or JUMP_IF_TRUE, where the interpreter checks for an interrupt")
			}
		}
		return true, targets, nil

	case OpCall:
		fn := p.Functions[ins.u32(0)]
		argc := int(ins.u8(4))
		if fn.Gen {
			err = fv.fail(pc, "calls %q, a generator body, which only GEN_RESUME may run", fn.Name)
			break
		}
		var v []uint32
		if v, err = fv.pop(pc, st, argc); err != nil {
			break
		}
		for i, t := range v {
			pt := fv.unwrapCell(fv.v.canon[fn.LocalTypes[i]])
			if err = fv.wantType(pc, fmt.Sprintf("argument %d of %q", i+1, fn.Name), t, pt); err != nil {
				break
			}
		}
		if err == nil {
			fv.pushRet(st, fv.callResult(fn))
		}
	case OpCallClosure, OpSpawn:
		argc := int(ins.u8(0))
		var v []uint32
		if v, err = fv.pop(pc, st, argc+1); err != nil {
			break
		}
		var ret uint32
		if ret, err = fv.closureCall(pc, v[0], v[1:]); err != nil {
			break
		}
		if op == OpCallClosure {
			fv.expect(pc, ret != 0)
			fv.pushRet(st, ret)
		} else if e := a.elemOf(ret, VTPromise); a.only(ret, VTPromise) {
			fv.push(st, a.intern(VTNode{Kind: VTPromise, Elem: fv.nullToVoid(e)}))
		} else {
			fv.push(st, a.intern(VTNode{Kind: VTPromise, Elem: ret}))
		}
	case OpInvokeVirtual, OpInvokeInterface:
		typ, slot, argc := ins.u32(0), ins.u16(4), int(ins.u8(6))
		var v []uint32
		if v, err = fv.pop(pc, st, argc+1); err != nil {
			break
		}
		recv := a.intern(VTNode{Kind: VTObject, Type: typ})
		if err = fv.wantType(pc, "the receiver", v[0], recv); err != nil {
			break
		}
		sig, ok := fv.v.methodAt[typ][slot]
		if !ok {
			err = fv.fail(pc, "type %s has no method at slot %d", p.Types[typ].Name, slot)
			break
		}
		sn := a.nodes[sig]
		if len(sn.List) != argc {
			err = fv.fail(pc, "calls %s.%s with %d argument(s), it takes %d", p.Types[typ].Name, p.Types[typ].Methods[fv.methodIdx(typ, slot)].Name, argc, len(sn.List))
			break
		}
		for i, t := range v[1:] {
			if err = fv.wantType(pc, fmt.Sprintf("argument %d", i+1), t, sn.List[i]); err != nil {
				break
			}
		}
		if err == nil {
			fv.expect(pc, sn.Elem != 0)
			fv.pushRet(st, sn.Elem)
		}
	case OpCallNative:
		nat := p.Natives[ins.u32(0)]
		argc := int(ins.u8(4))
		var v []uint32
		if v, err = fv.pop(pc, st, argc); err != nil {
			break
		}
		for i, t := range v {
			if err = fv.wantType(pc, fmt.Sprintf("argument %d of native %q", i+1, nat.Name), t, fv.v.canon[nat.Params[i]]); err != nil {
				break
			}
		}
		if err == nil {
			fv.pushRet(st, fv.v.canon[nat.Result])
		}
	case OpRet:
		if f.Result != 0 {
			return true, nil, fv.fail(pc, "RET in a function that returns %s", p.vtString(f.Result))
		}
		return true, nil, nil
	case OpRetVal:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err != nil {
			break
		}
		if f.Result == 0 {
			return true, nil, fv.fail(pc, "RET_VAL in a function that returns nothing")
		}
		want := fv.v.canon[f.Result]
		if f.Async {
			want = a.union([]uint32{want, a.intern(VTNode{Kind: VTPromise, Elem: want})})
		}
		return true, nil, fv.wantType(pc, "the returned value", v[0], want)
	case OpMakeClosure:
		fn := p.Functions[ins.u32(0)]
		for i, u := range fn.Upvalues {
			src := fv.v.canon[u.VT]
			if u.FromLocal {
				if u.Cell && !a.only(st.loc[u.Index], VTCell) {
					return false, nil, fv.fail(pc, "upvalue %d of %q captures local %d as a cell, but it holds %s", i, fn.Name, u.Index, a.text(st.loc[u.Index]))
				}
				err = fv.wantType(pc, fmt.Sprintf("upvalue %d of %q", i, fn.Name), fv.decl[u.Index], src)
			} else {
				err = fv.wantType(pc, fmt.Sprintf("upvalue %d of %q", i, fn.Name), fv.v.canon[f.Upvalues[u.Index].VT], src)
			}
			if err != nil {
				break
			}
		}
		if err == nil {
			fv.push(st, fv.closureType(fn))
		}

	case OpNew:
		fv.push(st, a.intern(VTNode{Kind: VTObject, Type: ins.u32(0)}))
	case OpGetField, OpGetProp:
		typ, slot := ins.u32(0), ins.u16(4)
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err != nil {
			break
		}
		if err = fv.wantType(pc, "the receiver", v[0], a.intern(VTNode{Kind: VTObject, Type: typ})); err == nil {
			fv.push(st, fv.v.fieldAt[typ][slot])
		}
	case OpSetField, OpSetProp:
		typ, slot := ins.u32(0), ins.u16(4)
		var v []uint32
		if v, err = fv.pop(pc, st, 2); err != nil {
			break
		}
		if err = fv.wantType(pc, "the receiver", v[0], a.intern(VTNode{Kind: VTObject, Type: typ})); err == nil {
			err = fv.wantType(pc, "the value stored in "+p.Types[typ].Name+"."+p.Types[typ].Fields[fv.fieldIdx(typ, slot)].Name, v[1], fv.v.fieldAt[typ][slot])
		}
	case OpIsType, OpTypeofIs:
		if _, err = fv.pop(pc, st, 1); err == nil {
			fv.push(st, a.boolean)
		}
	case OpCast:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err == nil {
			t := a.intern(VTNode{Kind: VTObject, Type: ins.u32(0)})
			if a.mask[v[0]]&(1<<VTNull|1<<VTTop) != 0 {
				t = a.union([]uint32{t, a.null})
			}
			fv.push(st, t)
		}
	case OpNewArray:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err != nil {
			break
		}
		if err = fv.want(pc, v, 0, VTNumber); err == nil {
			var t uint32
			if t, err = fv.hint(pc, VTArray); err == nil {
				fv.push(st, t)
			}
		}
	case OpArrayLit:
		n := int(ins.u32(1))
		var v []uint32
		if v, err = fv.pop(pc, st, n); err != nil {
			break
		}
		var t uint32
		if t, err = fv.hint(pc, VTArray); err != nil {
			break
		}
		elem := a.nodes[t].Elem
		if Repr(ins.u8(0)) == ReprNumber && !a.only(elem, VTNumber) {
			err = fv.fail(pc, "a compact number array literal is typed %s", a.text(t))
			break
		}
		for i, x := range v {
			if err = fv.wantType(pc, fmt.Sprintf("element %d", i), x, elem); err != nil {
				break
			}
		}
		if err == nil {
			fv.push(st, t)
		}
	case OpArrayGet:
		var v []uint32
		if v, err = fv.pop(pc, st, 2); err == nil {
			if err = fv.want(pc, v, 0, VTArray); err == nil {
				if err = fv.want(pc, v, 1, VTNumber); err == nil {
					fv.push(st, a.elemOf(v[0], VTArray))
				}
			}
		}
	case OpArraySet:
		var v []uint32
		if v, err = fv.pop(pc, st, 3); err == nil {
			if err = fv.want(pc, v, 0, VTArray); err == nil {
				if err = fv.want(pc, v, 1, VTNumber); err == nil {
					err = fv.wantType(pc, "the stored element", v[2], a.elemOf(v[0], VTArray))
				}
			}
		}
	case OpArrayLen:
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err == nil {
			if err = fv.want(pc, v, 0, VTArray); err == nil {
				fv.push(st, a.num)
			}
		}
	case OpArrayPush:
		var v []uint32
		if v, err = fv.pop(pc, st, 2); err == nil {
			if err = fv.want(pc, v, 0, VTArray); err == nil {
				if err = fv.wantType(pc, "the pushed element", v[1], a.elemOf(v[0], VTArray)); err == nil {
					fv.push(st, a.num)
				}
			}
		}

	case OpThrow, OpRethrow:
		_, err = fv.pop(pc, st, 1)
		return true, nil, err
	case OpEndTry, OpYield:

	case OpAwait:
		if !f.Async && !f.Gen && fv.idx != p.Entry {
			return false, nil, fv.fail(pc, "AWAIT outside an async function, an async generator body or the entry function (top-level await)")
		}
		var v []uint32
		if v, err = fv.pop(pc, st, 1); err != nil {
			break
		}
		if err = fv.want(pc, v, 0, VTPromise); err == nil && ins.u8(0) != AwaitSettle {
			fv.push(st, a.elemOf(v[0], VTPromise))
		}
	case OpPromiseNew:
		var t uint32
		if t, err = fv.hint(pc, VTPromise); err == nil {
			fv.push(st, t)
		}
	case OpPromiseResolve, OpPromiseReject:
		var v []uint32
		if v, err = fv.pop(pc, st, 2); err == nil {
			err = fv.want(pc, v, 0, VTPromise)
		}
	case OpGenResume:
		var v []uint32
		if v, err = fv.pop(pc, st, 2); err == nil {
			if err = fv.want(pc, v, 0, VTGen); err == nil {
				fv.push(st, a.boolean)
			}
		}
	case OpGenYield:
		if !f.Gen {
			return false, nil, fv.fail(pc, "GEN_YIELD outside a generator body")
		}
		if _, err = fv.pop(pc, st, 1); err == nil {
			h, ok := fv.hints[pc]
			if !ok {
				err = fv.fail(pc, "has no type hint for the value it receives")
				break
			}
			fv.push(st, h)
		}
	default:
		err = fv.fail(pc, "the verifier does not know this opcode")
	}
	return false, nil, err
}

// hint is the declared type of the array or Promise the instruction at pc
// creates; without a hint, an array of anything or a Promise of anything.
func (fv *fverify) hint(pc int, k VTKind) (uint32, error) {
	a := fv.a
	if h, ok := fv.hints[pc]; ok {
		if !a.only(h, k) {
			return 0, fv.fail(pc, "its type hint is %s, expected %s", a.text(h), vtKindNames[k])
		}
		return h, nil
	}
	return a.intern(VTNode{Kind: k, Elem: a.top}), nil
}

// expect records, for the interpreter's frame-boundary check, whether the
// call at pc leaves a value (Machine.expectResult).
func (fv *fverify) expect(pc int, value bool) {
	if fv.f.expect == nil {
		fv.f.expect = make([]uint8, len(fv.f.Code))
	}
	w := uint8(expectNone)
	if value {
		w = expectValue
	}
	fv.f.expect[pc] = w
}

func (fv *fverify) nullToVoid(t uint32) uint32 {
	if t == fv.a.null {
		return 0
	}
	return t
}

func (fv *fverify) callResult(fn *Function) uint32 { return fv.v.callResult(fn) }

// closureType is the type of a closure made from fn.
func (fv *fverify) closureType(fn *Function) uint32 {
	ps := make([]uint32, fn.ParamCount)
	for i := range ps {
		ps[i] = fv.unwrapCell(fv.v.canon[fn.LocalTypes[i]])
	}
	return fv.a.intern(VTNode{Kind: VTClosure, List: ps, Elem: fv.callResult(fn)})
}

// closureCall checks a call of the function value fn with args and returns
// its result type.
func (fv *fverify) closureCall(pc int, fn uint32, args []uint32) (uint32, error) {
	a := fv.a
	c := a.ext(fn, VTClosure)
	if c == 0 {
		return 0, fv.fail(pc, "the function operand is %s, expected a function type", a.text(fn))
	}
	var rets []uint32
	voids := 0
	for _, m := range a.members(c) {
		n := a.nodes[m]
		if len(n.List) != len(args) {
			return 0, fv.fail(pc, "calls %s with %d argument(s)", a.text(m), len(args))
		}
		for i, t := range args {
			if err := fv.wantType(pc, fmt.Sprintf("argument %d", i+1), t, n.List[i]); err != nil {
				return 0, err
			}
		}
		if n.Elem == 0 {
			voids++
		}
		rets = append(rets, n.Elem)
	}
	if voids != 0 && voids != len(rets) {
		return 0, fv.fail(pc, "the function operand %s both returns and does not return a value", a.text(fn))
	}
	return a.union(rets), nil
}

func (fv *fverify) methodIdx(typ uint32, slot uint16) int {
	for i, m := range fv.p.Types[typ].Methods {
		if m.Slot == slot {
			return i
		}
	}
	return 0
}

func (fv *fverify) fieldIdx(typ uint32, slot uint16) int {
	for i, f := range fv.p.Types[typ].Fields {
		if f.Slot == slot {
			return i
		}
	}
	return 0
}

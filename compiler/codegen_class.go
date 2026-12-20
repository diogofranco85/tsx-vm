package compiler

import (
	"encoding/binary"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Objects, classes and structural views (stage 9b); see spec/bytecode.md,
// "Objects and fields".

// typeIndex returns the type table entry of an object type, adding it on
// first use. A class lists its whole layout and vtable, inherited slots
// first. A structural type is a view: its properties are its fields and its
// methods its method slots, both in declaration order, which is what
// GET_PROP, SET_PROP and INVOKE_INTERFACE address. The anonymous type of an
// object literal is also the shape NEW creates.
func (g *gen) typeIndex(t Type) int {
	t = t.NonNull()
	if idx, ok := g.typeIdx[t]; ok {
		return idx
	}
	idx := g.claim(t)
	g.typeIdx[t] = idx
	var sigs []string
	info := vm.TypeInfo{Name: t.String()}
	if t.IsClass() {
		k := t.obj().class
		info.Kind = vm.TypeClass
		if k.decl != nil {
			info.File, info.Line = g.fileIndex(k.decl.Pos.File), uint32(k.decl.Pos.Line)
			info.Stub = k.decl.Linked
		}
		if k.base != nil {
			info.SuperIndex = uint32(g.typeIndex(k.base.typ))
		}
		for _, it := range k.impls {
			info.Interfaces = append(info.Interfaces, uint32(g.typeIndex(it)))
		}
		for _, f := range k.fields {
			info.Fields = append(info.Fields, vm.Field{Name: f.name, Slot: uint16(f.slot), Repr: vm.Repr(repr(f.typ)), VT: g.vtValue(f.typ)})
		}
		for _, f := range k.fields {
			sigs = append(sigs, f.name+": "+f.typ.String())
		}
		for _, mi := range k.vtable {
			sigs = append(sigs, mi.name+": "+mi.typ.String())
			fn := 0
			if mi.fn != nil {
				fn = g.fnIdx(g.info.FuncOf[mi.fn])
			}
			info.Methods = append(info.Methods, vm.Method{Name: mi.name, Slot: uint16(mi.slot), FuncIndex: uint32(fn), Sig: g.methodSig(mi.typ)})
		}
		info.VTableSize = uint16(len(k.vtable))
	} else {
		info.Kind = vm.TypeObject
		// A structural type with methods (`Readonly<I>`) is a view like an
		// interface: nothing is ever an instance of it.
		for _, m := range t.obj().members {
			if m.Method {
				info.Kind = vm.TypeInterface
			}
		}
		if t.obj().name != "" {
			info.Kind = vm.TypeInterface
		}
		for _, m := range t.obj().members {
			sigs = append(sigs, m.Name+": "+m.Type.String())
			if m.Method {
				info.Methods = append(info.Methods, vm.Method{Name: m.Name, Slot: uint16(len(info.Methods)), Sig: g.methodSig(m.Type)})
			} else {
				info.Fields = append(info.Fields, vm.Field{Name: m.Name, Slot: uint16(len(info.Fields)), Repr: vm.Repr(repr(m.Type)), VT: g.vtValue(m.Type)})
			}
		}
		info.VTableSize = uint16(len(info.Methods))
	}
	g.types[idx] = info
	g.typeSigs[idx] = sigs
	return idx
}

// emitTyped writes an opcode with a u32 type and a u16 slot.
func (g *gen) emitTyped(op vm.Opcode, t Type, slot int) {
	g.code = append(g.code, byte(op))
	g.code = binary.LittleEndian.AppendUint32(g.code, uint32(g.typeIndex(t)))
	g.code = binary.LittleEndian.AppendUint16(g.code, uint16(slot))
}

// emitInvoke writes INVOKE_VIRTUAL or INVOKE_INTERFACE: type, slot, and the
// argument count after the receiver.
func (g *gen) emitInvoke(op vm.Opcode, t Type, slot, argc int) {
	g.emitTyped(op, t, slot)
	g.code = append(g.code, byte(argc))
}

// member emits a property read, a static member, or a bound method.
func (g *gen) member(m *Member) error {
	if ref, ok := g.info.Refs[m]; ok {
		g.load(ref)
		return nil
	}
	if idx, ok := g.info.FuncValues[m]; ok {
		g.emitU32(vm.OpMakeClosure, idx)
		g.push(1)
		return nil
	}
	if b, ok := g.info.Bound[m]; ok {
		// The receiver is evaluated once, into a hidden local the closure
		// captures (spec/types.md §8).
		if err := g.expr(m.Object); err != nil {
			return err
		}
		g.store(Ref{Slot: b.Recv.Slot, sym: b.Recv})
		g.emitU32(vm.OpMakeClosure, g.info.FuncValues[b.Lit])
		g.push(1)
		return nil
	}
	if acc := g.info.Access[m]; acc != nil && acc.Static {
		g.getMember(acc)
		return nil
	}
	if err := g.expr(m.Object); err != nil {
		return err
	}
	g.getMember(g.info.Access[m])
	return nil
}

// callAccessor emits the call of a getter or setter: the receiver (absent
// for a static one) and the argument, if any, are on the stack. A getter
// leaves its value; the setter leaves nothing.
func (g *gen) callAccessor(call *Access, static bool, argc int) {
	switch call.Kind {
	case AccDirect:
		g.emitCall(vm.OpCall, call.Func, argc+1-b2i(static))
	default:
		g.emitInvoke(vm.OpInvokeVirtual, call.Type, call.Slot, argc)
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (g *gen) getMember(acc *Access) {
	if acc.Kind == AccAccessor {
		g.callAccessor(acc.Get, acc.Static, 0)
		if acc.Static {
			g.push(1)
		}
		return
	}
	op := vm.OpGetField
	if acc.Kind == AccProp {
		op = vm.OpGetProp
	}
	g.emitTyped(op, acc.Type, acc.Slot)
}

func (g *gen) setMember(acc *Access, keep bool) {
	var saved Ref
	if keep {
		saved = Ref{Slot: g.temp()}
		g.emit(vm.OpDup)
		g.push(1)
		g.store(saved)
	}
	op := vm.OpSetField
	if acc.Kind == AccProp {
		op = vm.OpSetProp
	}
	if acc.Kind == AccAccessor {
		g.callAccessor(acc.Set, acc.Static, 1)
		g.pop(2 - b2i(acc.Static))
		if keep {
			g.load(saved)
		}
		return
	}
	g.emitTyped(op, acc.Type, acc.Slot)
	g.pop(2)
	if keep {
		g.load(saved)
	}
}

// assignMember emits `o.x = v` and `o.x op= v`, evaluating o once.
func (g *gen) assignMember(x *Assign, m *Member, keep bool) error {
	value := x.Value
	if x.Combined != nil {
		value = x.Combined
	}
	if ref, ok := g.info.Refs[m]; ok {
		if err := g.expr(value); err != nil {
			return err
		}
		g.store(ref)
		if keep {
			g.load(ref)
		}
		return nil
	}
	acc := g.info.Access[m]
	switch {
	case acc.Static:
		g.reloads[m] = func() error { g.getMember(acc); return nil }
		defer delete(g.reloads, m)
	case x.Combined == nil:
		if err := g.expr(m.Object); err != nil {
			return err
		}
	default:
		reload, err := g.once(m.Object, true)
		if err != nil {
			return err
		}
		g.reloads[m] = func() error {
			reload()
			g.getMember(acc)
			return nil
		}
		defer delete(g.reloads, m)
	}
	if err := g.expr(value); err != nil {
		return err
	}
	g.setMember(acc, keep)
	return nil
}

// updateMember emits `o.x++` and the other forms, evaluating o once.
func (g *gen) updateMember(x *Update, m *Member, keep bool, step func() error) error {
	if ref, ok := g.info.Refs[m]; ok {
		g.load(ref)
		if keep && !x.Prefix {
			g.emit(vm.OpDup)
			g.push(1)
		}
		if err := step(); err != nil {
			return err
		}
		if keep && x.Prefix {
			g.emit(vm.OpDup)
			g.push(1)
		}
		g.store(ref)
		return nil
	}
	acc := g.info.Access[m]
	if acc.Static {
		g.getMember(acc)
	} else {
		reload, err := g.once(m.Object, true)
		if err != nil {
			return err
		}
		reload()
		g.getMember(acc)
	}
	if !keep || x.Prefix {
		if err := step(); err != nil {
			return err
		}
		g.setMember(acc, keep)
		return nil
	}
	old := Ref{Slot: g.temp()}
	g.emit(vm.OpDup)
	g.push(1)
	g.store(old)
	if err := step(); err != nil {
		return err
	}
	g.setMember(acc, false)
	g.load(old)
	return nil
}

// methodCall emits a call the checker resolved to a method, a constructor
// or `super(...)`. It reports false when the call is something else.
func (g *gen) methodCall(x *Call) (bool, error) {
	acc, ok := g.info.Access[x]
	if !ok {
		return false, nil
	}
	switch callee := x.Callee.(type) {
	case *SuperExpr:
		g.load(g.info.Refs[callee])
	case *Member:
		if err := g.expr(callee.Object); err != nil {
			return true, err
		}
	}
	if err := g.args(x.Args); err != nil {
		return true, err
	}
	n := len(x.Args)
	switch acc.Kind {
	case AccDirect:
		g.emitCall(vm.OpCall, acc.Func, n+1)
	case AccVirtual:
		g.emitInvoke(vm.OpInvokeVirtual, acc.Type, acc.Slot, n)
	case AccInterface:
		g.emitInvoke(vm.OpInvokeInterface, acc.Type, acc.Slot, n)
	}
	g.pop(n + 1)
	if g.info.Types[x] != TypeVoid {
		g.push(1)
	}
	return true, nil
}

// newExpr emits `new C(args)`: allocate, then run the constructor on a copy
// of the reference.
func (g *gen) newExpr(x *NewExpr) error {
	acc := g.info.Access[x]
	g.emitU32(vm.OpNew, g.typeIndex(acc.Type))
	g.push(1)
	g.emit(vm.OpDup)
	g.push(1)
	if err := g.args(x.Args); err != nil {
		return err
	}
	g.emitCall(vm.OpCall, acc.Func, len(x.Args)+1)
	g.pop(len(x.Args) + 1)
	return nil
}

// objectLit allocates the literal's shape and stores each entry, in source
// order. An omitted optional property stays null.
func (g *gen) objectLit(x *ObjectLit) error {
	if plan := g.info.Spreads[x]; plan != nil {
		return g.objSpreadLit(x, plan)
	}
	shape := g.info.Shapes[x]
	g.emitU32(vm.OpNew, g.typeIndex(shape))
	g.push(1)
	for _, p := range x.Props {
		_, slot, _ := viewSlot(shape, p.Name)
		g.emit(vm.OpDup)
		g.push(1)
		if err := g.expr(p.Value); err != nil {
			return err
		}
		g.emitTyped(vm.OpSetField, shape, slot)
		g.pop(2)
	}
	return nil
}

// classStmt initializes a class's static fields where it is declared.
func (g *gen) classStmt(s *ClassStmt) error {
	for _, k := range g.info.Classes {
		if k.decl != s.Decl || k.decl.Linked != "" {
			continue // a compiled library's class: its code ran its own statics and decorators
		}
		// Decorators run before the static fields, as in TC39.
		for _, r := range s.Runs {
			if err := g.runDecorator(k, r); err != nil {
				return err
			}
		}
		for _, st := range k.statics {
			if st.member.Value == nil {
				g.emit(vm.OpPushNull)
				g.push(1)
			} else {
				g.mark(st.member.Pos)
				if err := g.expr(st.member.Value); err != nil {
					return err
				}
			}
			g.store(Ref{Slot: st.sym.Slot, Global: true, sym: st.sym})
		}
		for _, e := range s.Register {
			if err := g.discard(e); err != nil {
				return err
			}
		}
	}
	return nil
}

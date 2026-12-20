package vm

import (
	"encoding/binary"
	"fmt"
)

// noIdx marks a table entry that nothing may refer to (the init function of a
// unit, which linking concatenates instead of keeping).
const noIdx = ^uint32(0)

// idxMap rewrites the indices a function carries. Link, Split and LinkUnits
// each have their own tables; the rewriting is shared. A lookup answers false
// for an index it does not have. File and VT cannot fail: an index out of
// range is the lookup's own panic (Link and LinkUnits recover from it).
type idxMap struct {
	Const, Global, Func, Native, Type func(uint32) (uint32, bool)
	File, VT                          func(uint32) uint32
}

// operands rewrites, in code, the indices the instruction carries.
func (m *idxMap) operands(code []byte, ins instruction) error {
	at := ins.PC + 1
	put := func(off int, look func(uint32) (uint32, bool)) error {
		old := binary.LittleEndian.Uint32(code[at+off:])
		n, ok := look(old)
		if !ok {
			return fmt.Errorf("%s at offset %d has the index %d out of range", ins.Op.Name(), ins.PC, old)
		}
		binary.LittleEndian.PutUint32(code[at+off:], n)
		return nil
	}
	switch ins.Op {
	case OpPushConst:
		return put(0, m.Const)
	case OpLoadGlobal, OpStoreGlobal:
		return put(0, m.Global)
	case OpCall, OpMakeClosure:
		return put(0, m.Func)
	case OpCallNative:
		return put(0, m.Native)
	case OpNew, OpIsType, OpCast, OpGetField, OpSetField, OpGetProp, OpSetProp, OpInvokeVirtual, OpInvokeInterface:
		return put(0, m.Type)
	case OpSwitchStr:
		for k := range ins.Table {
			old := binary.LittleEndian.Uint32(code[at+4+k*8:])
			n, ok := m.Const(old)
			if !ok {
				return fmt.Errorf("SWITCH_STR at offset %d has the constant %d out of range", ins.PC, old)
			}
			binary.LittleEndian.PutUint32(code[at+4+k*8:], n)
		}
	}
	return nil
}

// function copies f with every index rewritten.
func (m *idxMap) function(f *Function) (*Function, error) {
	g := *f
	g.expect = nil
	g.Stub = ""
	g.Code = append([]byte(nil), f.Code...)
	for pc := 0; pc < len(g.Code); {
		ins, err := decode(g.Code, pc)
		if err != nil {
			return nil, err
		}
		if err := m.operands(g.Code, ins); err != nil {
			return nil, err
		}
		pc += ins.Size
	}
	g.Handlers = append([]Handler(nil), f.Handlers...)
	for i, h := range g.Handlers {
		if h.TypeIndex != 0 {
			t, ok := m.Type(h.TypeIndex)
			if !ok {
				return nil, fmt.Errorf("handler %d catches type %d, which does not exist", i, h.TypeIndex)
			}
			g.Handlers[i].TypeIndex = t
		}
	}
	g.Lines = append([]Line(nil), f.Lines...)
	for i := range g.Lines {
		g.Lines[i].File = m.File(g.Lines[i].File)
	}
	g.Upvalues = append([]Upvalue(nil), f.Upvalues...)
	for i := range g.Upvalues {
		g.Upvalues[i].VT = m.VT(g.Upvalues[i].VT)
	}
	g.LocalTypes = make([]uint32, len(f.LocalTypes))
	for i, t := range f.LocalTypes {
		g.LocalTypes[i] = m.VT(t)
	}
	g.Result = m.VT(f.Result)
	g.Hints = append([]Hint(nil), f.Hints...)
	for i := range g.Hints {
		g.Hints[i].VT = m.VT(g.Hints[i].VT)
	}
	return &g, nil
}

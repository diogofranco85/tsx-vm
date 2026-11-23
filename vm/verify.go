package vm

import (
	"encoding/binary"
	"fmt"
)

// instruction is one decoded instruction: its opcode, its offset, and the
// total number of bytes it occupies. Decoding is shared by the loader's
// verifier, the disassembler and the stack-trace machinery, so a
// variable-width opcode is decoded in exactly one place.
type instruction struct {
	Op     Opcode
	PC     int
	Size   int
	Immed  []byte // the immediate bytes, without the opcode
	Table  []tableEntry
	Defalt uint32 // the default target of a switch
}

type tableEntry struct {
	Key    uint32
	Target uint32
}

// decode reads the instruction at pc. It never reads past the code slice.
func decode(code []byte, pc int) (instruction, error) {
	if pc >= len(code) {
		return instruction{}, fmt.Errorf("offset %d is past the end of the code", pc)
	}
	op := Opcode(code[pc])
	n, known := op.OperandBytes()
	if !known {
		return instruction{}, fmt.Errorf("unknown opcode %#02x at offset %d", code[pc], pc)
	}

	if !op.HasVariableOperands() {
		if pc+1+n > len(code) {
			return instruction{}, fmt.Errorf("truncated operand for %s at offset %d", op.Name(), pc)
		}
		return instruction{Op: op, PC: pc, Size: 1 + n, Immed: code[pc+1 : pc+1+n]}, nil
	}

	// A jump table is u32 count, count x (u32 key, u32 target), u32 default.
	at := pc + 1
	if at+4 > len(code) {
		return instruction{}, fmt.Errorf("truncated jump table for %s at offset %d", op.Name(), pc)
	}
	count := int(binary.LittleEndian.Uint32(code[at:]))
	at += 4

	need := count*8 + 4
	if count < 0 || at+need > len(code) {
		return instruction{}, fmt.Errorf("jump table for %s at offset %d claims %d entries, which do not fit",
			op.Name(), pc, count)
	}

	ins := instruction{Op: op, PC: pc, Table: make([]tableEntry, 0, count)}
	for k := 0; k < count; k++ {
		ins.Table = append(ins.Table, tableEntry{
			Key:    binary.LittleEndian.Uint32(code[at:]),
			Target: binary.LittleEndian.Uint32(code[at+4:]),
		})
		at += 8
	}
	ins.Defalt = binary.LittleEndian.Uint32(code[at:])
	at += 4
	ins.Size = at - pc
	return ins, nil
}

// u16 and u32 read an immediate at a byte offset within the instruction.
func (i instruction) u16(at int) uint16 { return binary.LittleEndian.Uint16(i.Immed[at:]) }
func (i instruction) u32(at int) uint32 { return binary.LittleEndian.Uint32(i.Immed[at:]) }
func (i instruction) u8(at int) byte    { return i.Immed[at] }

// validate rejects structurally invalid bytecode before anything runs:
// unknown opcodes, truncated immediates, out-of-range indices, jumps that miss
// an instruction boundary, and malformed handler ranges. This is why the
// interpreter performs no bounds checks of its own.
//
// Stack depth and operand types are deliberately not verified: the compiler is
// the only producer. A full verifier is required before running untrusted
// bytecode, and is noted as optional in spec/bytecode.md.
func (p *Program) validate() error {
	for i, f := range p.Functions {
		if err := p.validateFunction(f); err != nil {
			return fmt.Errorf("function %d (%q): %w", i, f.Name, err)
		}
	}
	for i, t := range p.Types {
		if int(t.SuperIndex) >= len(p.Types) {
			return fmt.Errorf("type %d (%q): super index %d out of range", i, t.Name, t.SuperIndex)
		}
		for _, idx := range t.Interfaces {
			if int(idx) >= len(p.Types) {
				return fmt.Errorf("type %d (%q): interface index %d out of range", i, t.Name, idx)
			}
		}
		for _, m := range t.Methods {
			if int(m.FuncIndex) >= len(p.Functions) {
				return fmt.Errorf("type %d (%q): method %q points at function %d, out of range",
					i, t.Name, m.Name, m.FuncIndex)
			}
			if m.Slot >= t.VTableSize {
				return fmt.Errorf("type %d (%q): method %q has slot %d but the vtable holds %d",
					i, t.Name, m.Name, m.Slot, t.VTableSize)
			}
		}
	}
	return nil
}

func (p *Program) validateFunction(f *Function) error {
	if f.ParamCount > f.LocalCount {
		return fmt.Errorf("%d params but only %d local slots", f.ParamCount, f.LocalCount)
	}

	// Pass 1: decode every instruction, recording boundaries so jump targets
	// can be checked.
	boundary := make([]bool, len(f.Code)+1)
	boundary[len(f.Code)] = true
	var decoded []instruction
	for pc := 0; pc < len(f.Code); {
		ins, err := decode(f.Code, pc)
		if err != nil {
			return err
		}
		if ins.Op.Stage() > StageCore && !p.stageEnabled(ins.Op) {
			return fmt.Errorf("opcode %s at offset %d belongs to stage %d, which this VM does not implement yet",
				ins.Op.Name(), pc, ins.Op.Stage())
		}
		boundary[pc] = true
		decoded = append(decoded, ins)
		pc += ins.Size
	}

	// Pass 2: check indices and targets, now that boundaries are known.
	for _, ins := range decoded {
		if err := p.validateOperands(f, ins, boundary); err != nil {
			return err
		}
	}

	for _, h := range f.Handlers {
		if h.StartPC >= h.EndPC {
			return fmt.Errorf("handler range [%d,%d) is empty or inverted", h.StartPC, h.EndPC)
		}
		if int(h.EndPC) > len(f.Code) {
			return fmt.Errorf("handler range [%d,%d) runs past the code", h.StartPC, h.EndPC)
		}
		if int(h.HandlerPC) >= len(f.Code) || !boundary[h.HandlerPC] {
			return fmt.Errorf("handler target %d is not an instruction boundary", h.HandlerPC)
		}
		if int(h.TypeIndex) >= len(p.Types) && h.TypeIndex != 0 {
			return fmt.Errorf("handler catches type %d, which is out of range", h.TypeIndex)
		}
	}

	for i, l := range f.Lines {
		if int(l.Offset) > len(f.Code) {
			return fmt.Errorf("line entry %d points at offset %d, past the code", i, l.Offset)
		}
		if i > 0 && l.Offset < f.Lines[i-1].Offset {
			return fmt.Errorf("line table is not sorted at entry %d", i)
		}
	}
	return nil
}

// stageEnabled reports whether this VM build implements an opcode's stage.
// Stages land in order, so one ceiling is enough.
func (p *Program) stageEnabled(op Opcode) bool {
	return op.Stage() <= implementedStage
}

// implementedStage is the highest roadmap stage this VM can execute. Raising
// it is the last step of landing a stage, which keeps "the compiler emits it"
// and "the VM runs it" from drifting apart silently.
const implementedStage = StageCore

func (p *Program) validateOperands(f *Function, ins instruction, boundary []bool) error {
	checkJump := func(target uint32) error {
		if int(target) > len(f.Code) || !boundary[target] {
			return fmt.Errorf("%s at offset %d jumps to %d, which is not an instruction boundary",
				ins.Op.Name(), ins.PC, target)
		}
		return nil
	}

	switch ins.Op {
	case OpPushConst:
		if idx := int(ins.u32(0)); idx >= len(p.Constants) {
			return fmt.Errorf("constant index %d out of range at offset %d", idx, ins.PC)
		}

	case OpLoadLocal, OpStoreLocal:
		if slot := int(ins.u16(0)); slot >= int(f.LocalCount) {
			return fmt.Errorf("local slot %d out of range at offset %d", slot, ins.PC)
		}

	case OpLoadGlobal, OpStoreGlobal:
		if idx := int(ins.u32(0)); idx >= len(p.Globals) {
			return fmt.Errorf("global index %d out of range at offset %d", idx, ins.PC)
		}

	case OpLoadUpvalue, OpStoreUpvalue:
		if idx := int(ins.u16(0)); idx >= len(f.Upvalues) {
			return fmt.Errorf("upvalue index %d out of range at offset %d", idx, ins.PC)
		}

	case OpJump, OpJumpIfFalse, OpJumpIfTrue, OpJumpIfNull, OpJumpIfNotNull:
		return checkJump(ins.u32(0))

	case OpSwitchI32, OpSwitchStr:
		for _, e := range ins.Table {
			if err := checkJump(e.Target); err != nil {
				return err
			}
		}
		return checkJump(ins.Defalt)

	case OpCall:
		if idx := int(ins.u32(0)); idx >= len(p.Functions) {
			return fmt.Errorf("function index %d out of range at offset %d", idx, ins.PC)
		}

	case OpCallNative:
		if idx := int(ins.u32(0)); idx >= len(p.Natives) {
			return fmt.Errorf("native index %d out of range at offset %d", idx, ins.PC)
		}

	case OpMakeClosure:
		if idx := int(ins.u32(0)); idx >= len(p.Functions) {
			return fmt.Errorf("closure target %d out of range at offset %d", idx, ins.PC)
		}

	case OpNew, OpIsType, OpCast:
		if idx := int(ins.u32(0)); idx == 0 || idx >= len(p.Types) {
			return fmt.Errorf("type index %d out of range at offset %d", idx, ins.PC)
		}

	case OpInvokeInterface:
		if idx := int(ins.u32(0)); idx == 0 || idx >= len(p.Types) {
			return fmt.Errorf("interface type %d out of range at offset %d", idx, ins.PC)
		}
	}
	return nil
}

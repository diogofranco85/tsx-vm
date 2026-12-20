package vm

import (
	"encoding/binary"
	"fmt"
	"math"
)

// Joining init functions (stage 55b). Each module of a unit-mode build has its
// own init function; the linked program runs them as one entry function, as
// the whole-program build's <module> does, so a top-level await, an uncaught
// error and the stack trace look the same.

// concatInits joins fs into one function: each body but the last loses its
// trailing RET, and everything that is a code offset (jumps, handlers, line
// entries, hints, the locals table) or a local slot (LOAD_LOCAL, STORE_LOCAL,
// NEW_CELL, the locals table) is rebased by where the part lands. bases is the
// first local slot of each part: a closure made inside part k that captures a
// local of it (Upvalue.FromLocal) must add bases[k] to the index.
func concatInits(name string, fs []*Function) (*Function, []uint16, error) {
	out := &Function{Name: name}
	bases := make([]uint16, len(fs))
	for k, f := range fs {
		if len(f.Upvalues) > 0 || f.ParamCount != 0 {
			return nil, nil, fmt.Errorf("init %q takes parameters or has upvalues", f.Name)
		}
		code, err := initBody(f, k == len(fs)-1)
		if err != nil {
			return nil, nil, err
		}
		off, base := uint32(len(out.Code)), uint32(out.LocalCount)
		if base+uint32(f.LocalCount) > math.MaxUint16 {
			return nil, nil, fmt.Errorf("the module inits need more than %d local slots together", math.MaxUint16)
		}
		bases[k] = uint16(base)
		if err := rebaseCode(code, off, base); err != nil {
			return nil, nil, fmt.Errorf("init %q: %w", f.Name, err)
		}
		out.Code = append(out.Code, code...)
		for _, h := range f.Handlers {
			h.StartPC, h.EndPC, h.HandlerPC = h.StartPC+off, h.EndPC+off, h.HandlerPC+off
			out.Handlers = append(out.Handlers, h)
		}
		for _, l := range f.Lines {
			l.Offset += off
			out.Lines = append(out.Lines, l)
		}
		for _, h := range f.Hints {
			h.PC += off
			out.Hints = append(out.Hints, h)
		}
		for _, lv := range f.Locals {
			lv.Slot, lv.Start, lv.End = lv.Slot+uint16(base), lv.Start+off, lv.End+off
			out.Locals = append(out.Locals, lv)
		}
		out.LocalNames = append(out.LocalNames, padded(f.LocalNames, int(f.LocalCount), "")...)
		out.LocalTypes = append(out.LocalTypes, padded(f.LocalTypes, int(f.LocalCount), 0)...)
		out.LocalCount += f.LocalCount
		out.MaxStack = max(out.MaxStack, f.MaxStack)
	}
	return out, bases, nil
}

func padded[T any](s []T, n int, zero T) []T {
	out := append([]T(nil), s...)
	for len(out) < n {
		out = append(out, zero)
	}
	return out
}

// initBody is f's code without the RET that ends it, unless last.
func initBody(f *Function, last bool) ([]byte, error) {
	lastPC := -1
	for pc := 0; pc < len(f.Code); {
		ins, err := decode(f.Code, pc)
		if err != nil {
			return nil, err
		}
		lastPC = pc
		pc += ins.Size
	}
	if lastPC < 0 || Opcode(f.Code[lastPC]) != OpRet {
		return nil, fmt.Errorf("init %q does not end in RET", f.Name)
	}
	if last {
		return append([]byte(nil), f.Code...), nil
	}
	return append([]byte(nil), f.Code[:lastPC]...), nil
}

// rebaseCode adds off to every jump target and base to every local slot.
func rebaseCode(code []byte, off, base uint32) error {
	for pc := 0; pc < len(code); {
		ins, err := decode(code, pc)
		if err != nil {
			return err
		}
		at := pc + 1
		switch ins.Op {
		case OpLoadLocal, OpStoreLocal, OpNewCell:
			slot := uint32(binary.LittleEndian.Uint16(code[at:])) + base
			if slot > math.MaxUint16 {
				return fmt.Errorf("local slot %d does not fit", slot)
			}
			binary.LittleEndian.PutUint16(code[at:], uint16(slot))
		case OpJump, OpJumpIfFalse, OpJumpIfTrue, OpJumpIfNull, OpJumpIfNotNull:
			binary.LittleEndian.PutUint32(code[at:], binary.LittleEndian.Uint32(code[at:])+off)
		case OpSwitchI32, OpSwitchStr:
			for k := range ins.Table {
				p := at + 4 + k*8 + 4
				binary.LittleEndian.PutUint32(code[p:], binary.LittleEndian.Uint32(code[p:])+off)
			}
			p := at + 4 + len(ins.Table)*8
			binary.LittleEndian.PutUint32(code[p:], binary.LittleEndian.Uint32(code[p:])+off)
		}
		pc += ins.Size
	}
	return nil
}

// closureTargets lists the functions code makes closures of.
func closureTargets(code []byte) ([]uint32, error) {
	var out []uint32
	for pc := 0; pc < len(code); {
		ins, err := decode(code, pc)
		if err != nil {
			return nil, err
		}
		if ins.Op == OpMakeClosure {
			out = append(out, binary.LittleEndian.Uint32(code[pc+1:]))
		}
		pc += ins.Size
	}
	return out, nil
}

// rebaseCaptures moves the locals a closure captures from its init's frame to
// where the init's slots landed.
func rebaseCaptures(f *Function, base uint16) error {
	if base == 0 {
		return nil
	}
	for i := range f.Upvalues {
		if u := &f.Upvalues[i]; u.FromLocal {
			if int(u.Index)+int(base) > math.MaxUint16 {
				return fmt.Errorf("closure %q captures a local slot that does not fit once the inits are joined", f.Name)
			}
			u.Index += base
		}
	}
	return nil
}

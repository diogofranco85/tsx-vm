package vm

import "testing"

// TestInstructionSizeCoversJumpTables: a SWITCH carries a table, so its size
// cannot come from OperandBytes. A walker that used it would never advance.
func TestInstructionSizeCoversJumpTables(t *testing.T) {
	code := asm(OpSwitchI32, u32b(1), u32b(7), u32b(0), u32b(0), OpRet)
	if n, err := InstructionSize(code, 0); err != nil || n != 17 {
		t.Errorf("SWITCH_I32 size = %d, %v; want 17", n, err)
	}
	if n, err := InstructionSize(code, 17); err != nil || n != 1 {
		t.Errorf("RET size = %d, %v; want 1", n, err)
	}
	if _, err := InstructionSize(code, 99); err == nil {
		t.Error("an offset past the code must be an error")
	}
}

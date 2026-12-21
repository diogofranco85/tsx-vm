package vm

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func readSpec(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("../spec/bytecode.md")
	if err != nil {
		t.Fatalf("reading spec: %v", err)
	}
	return string(src)
}

// TestSpecMatchesOpcodes fails when spec/bytecode.md and opcode.go disagree on
// any byte assignment. The spec is the contract for any reimplementation of
// the VM, so it must not drift silently.
//
// Opcodes appear in the spec in two shapes: a row in an opcode table, and a
// cell in the arithmetic/comparison matrices, where several opcodes share one
// row. Both are matched by looking for `NAME` followed by its hex byte.
func TestSpecMatchesOpcodes(t *testing.T) {
	spec := readSpec(t)

	for _, op := range Opcodes() {
		name := op.Name()
		re := regexp.MustCompile("`" + regexp.QuoteMeta(name) + "`" + `\s*\|?\s*(0x[0-9A-Fa-f]{2})`)
		m := re.FindStringSubmatch(spec)
		if m == nil {
			t.Errorf("opcode %s (%#02x) is missing from spec/bytecode.md", name, byte(op))
			continue
		}
		want, err := strconv.ParseUint(m[1][2:], 16, 8)
		if err != nil {
			t.Fatalf("invalid spec byte for %s: %v", name, err)
		}
		if byte(op) != byte(want) {
			t.Errorf("%s: code has %#02x, spec has %#02x", name, byte(op), want)
		}
	}
}

// TestSpecHasNoUnimplementedOpcodes catches the other direction: a mnemonic
// documented in the spec but absent from the table.
func TestSpecHasNoUnimplementedOpcodes(t *testing.T) {
	spec := readSpec(t)

	known := map[string]bool{}
	for _, op := range Opcodes() {
		known[op.Name()] = true
	}

	// An opcode mnemonic is SCREAMING_SNAKE_CASE in backticks, followed by a
	// hex byte. Type names and field names never match that shape.
	re := regexp.MustCompile("`([A-Z][A-Z0-9_]{2,})`" + `\s*\|?\s*0x[0-9A-Fa-f]{2}`)
	for _, m := range re.FindAllStringSubmatch(spec, -1) {
		if !known[m[1]] {
			t.Errorf("spec documents opcode %s, which opcode.go does not define", m[1])
		}
	}
}

func TestBytesAreUnique(t *testing.T) {
	seen := map[Opcode]string{}
	for _, op := range Opcodes() {
		if prev, dup := seen[op]; dup {
			t.Errorf("byte %#02x is used by both %s and %s", byte(op), prev, op.Name())
		}
		seen[op] = op.Name()
	}
}

func TestNamesAreUnique(t *testing.T) {
	seen := map[string]Opcode{}
	for _, op := range Opcodes() {
		if prev, dup := seen[op.Name()]; dup {
			t.Errorf("name %s is used by both %#02x and %#02x", op.Name(), byte(prev), byte(op))
		}
		seen[op.Name()] = op
	}
}

func TestOperandBytesAreSane(t *testing.T) {
	for _, op := range Opcodes() {
		n, ok := op.OperandBytes()
		if !ok {
			t.Errorf("%s is not in the table", op.Name())
			continue
		}
		if op.HasVariableOperands() {
			if n != variableOperands {
				t.Errorf("%s: variable operands reported as %d", op.Name(), n)
			}
			continue
		}
		// The widest fixed immediate is INVOKE_INTERFACE at 7 bytes.
		if n < 0 || n > 7 {
			t.Errorf("%s: unexpected immediate size %d", op.Name(), n)
		}
	}
}

func TestEveryOpcodeHasAStage(t *testing.T) {
	valid := map[Stage]bool{
		StageCore: true, StageStdlib: true, StageObjects: true,
		StageExceptions: true, StageAsync: true, StageFlow: true, StageDebug: true,
	}
	for _, op := range Opcodes() {
		if !valid[op.Stage()] {
			t.Errorf("%s has stage %d, which is not a roadmap stage", op.Name(), op.Stage())
		}
	}
}

// TestCoreStageIsSelfSufficient guards the stage-6 milestone: the opcodes
// marked StageCore must be enough to run arithmetic, control flow and calls
// without reaching for a later stage.
func TestCoreStageIsSelfSufficient(t *testing.T) {
	required := []Opcode{
		OpHalt, OpPop, OpPushConst, OpPushTrue, OpPushFalse, OpPushNull,
		OpLoadLocal, OpStoreLocal,
		OpAddNum, OpSubNum, OpMulNum, OpDivNum, OpNegNum,
		OpConcatStr,
		OpEqNum, OpNeNum, OpLtNum, OpLeNum, OpGtNum, OpGeNum,
		OpEqStr, OpEqBool, OpEqNull,
		OpNot,
		OpJump, OpJumpIfFalse, OpJumpIfTrue,
		OpCall, OpRet, OpRetVal,
	}
	for _, op := range required {
		if op.Stage() != StageCore {
			t.Errorf("%s is stage %d but is needed by the core interpreter", op.Name(), op.Stage())
		}
	}
}

func TestUnknownOpcode(t *testing.T) {
	// 0xFF is deliberately unassigned, so an unknown byte is reported rather
	// than silently decoded.
	if got := Opcode(0xff).Name(); got != "OP_0xff" {
		t.Errorf("Name() of an unknown opcode = %q", got)
	}
	if _, ok := Opcode(0xff).OperandBytes(); ok {
		t.Error("OperandBytes() should report an unknown opcode")
	}
	if Opcode(0xff).HasVariableOperands() {
		t.Error("an unknown opcode must not claim variable operands")
	}
}

// TestNumericSemanticsAreDocumented pins down the v1-to-v2 decision: number is
// float64, i32/i64 are opt-in, and the spec says so in both places that matter.
func TestNumericSemanticsAreDocumented(t *testing.T) {
	spec := readSpec(t)
	for _, want := range []string{
		"`number` | float64",
		"Version 2",
		"7 / 2` is `3.5",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("spec/bytecode.md does not state %q", want)
		}
	}

	types, err := os.ReadFile("../spec/types.md")
	if err != nil {
		t.Fatalf("reading spec/types.md: %v", err)
	}
	for _, want := range []string{"IEEE-754 float64", "`i32`", "`i64`", "There is no `undefined`"} {
		if !strings.Contains(string(types), want) {
			t.Errorf("spec/types.md does not state %q", want)
		}
	}
}

// TestVersionBumpIsDeliberate: v1 used int/float with different division
// semantics, so the loader must reject a v1 image instead of reinterpreting it.
func TestVersionBumpIsDeliberate(t *testing.T) {
	if Version != 13 {
		t.Fatalf("Version = %d, want 13", Version)
	}
	// Normalize wrapping before searching, so reflowing a paragraph does not
	// break the test.
	flat := strings.Join(strings.Fields(readSpec(t)), " ")
	if !strings.Contains(flat, "rejects a v1 image rather than attempting to interpret it") {
		t.Error("spec does not record that v1 images are rejected")
	}
}

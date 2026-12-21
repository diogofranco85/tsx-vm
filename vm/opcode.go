// Package vm implements the TSX-VM bytecode format and its virtual machine.
//
// This file is the single source of truth for opcodes and mirrors
// spec/bytecode.md; vm/opcode_test.go fails if the two disagree. The compiler
// imports from here, and nothing here imports the compiler, so the VM can be
// reimplemented against the spec alone.
package vm

import "fmt"

// Opcode is the byte identifying an instruction.
type Opcode byte

// Bytecode v9 opcodes. See spec/bytecode.md for stack effects and traps.
const (
	// Stack and constants, 0x00-0x0F.
	OpHalt      Opcode = 0x00
	OpPop       Opcode = 0x01
	OpDup       Opcode = 0x02
	OpSwap      Opcode = 0x03
	OpPushConst Opcode = 0x04
	OpPushTrue  Opcode = 0x05
	OpPushFalse Opcode = 0x06
	OpPushNull  Opcode = 0x07
	OpPushI32_0 Opcode = 0x08
	OpPushI32_1 Opcode = 0x09

	// Locals, upvalues and globals, 0x10-0x1F.
	OpLoadLocal    Opcode = 0x10
	OpStoreLocal   Opcode = 0x11
	OpLoadUpvalue  Opcode = 0x12
	OpStoreUpvalue Opcode = 0x13
	OpLoadGlobal   Opcode = 0x14
	OpStoreGlobal  Opcode = 0x15
	OpNewCell      Opcode = 0x16
	OpLoadCell     Opcode = 0x17
	OpStoreCell    Opcode = 0x18

	// Arithmetic on number (float64), 0x20-0x27.
	OpAddNum Opcode = 0x20
	OpSubNum Opcode = 0x21
	OpMulNum Opcode = 0x22
	OpDivNum Opcode = 0x23
	OpRemNum Opcode = 0x24
	OpPowNum Opcode = 0x25
	OpNegNum Opcode = 0x26

	// Arithmetic on i32, 0x28-0x2F.
	OpAddI32 Opcode = 0x28
	OpSubI32 Opcode = 0x29
	OpMulI32 Opcode = 0x2a
	OpDivI32 Opcode = 0x2b
	OpRemI32 Opcode = 0x2c
	OpNegI32 Opcode = 0x2d

	// Arithmetic on i64, 0x30-0x37.
	OpAddI64 Opcode = 0x30
	OpSubI64 Opcode = 0x31
	OpMulI64 Opcode = 0x32
	OpDivI64 Opcode = 0x33
	OpRemI64 Opcode = 0x34
	OpNegI64 Opcode = 0x35

	// Arithmetic on bigint, 0x38-0x3F.
	OpAddBig Opcode = 0x38
	OpSubBig Opcode = 0x39
	OpMulBig Opcode = 0x3a
	OpDivBig Opcode = 0x3b
	OpRemBig Opcode = 0x3c
	OpPowBig Opcode = 0x3d
	OpNegBig Opcode = 0x3e

	// Strings, 0x40.
	OpConcatStr Opcode = 0x40

	// Comparison on number, 0x50-0x55.
	OpEqNum Opcode = 0x50
	OpNeNum Opcode = 0x51
	OpLtNum Opcode = 0x52
	OpLeNum Opcode = 0x53
	OpGtNum Opcode = 0x54
	OpGeNum Opcode = 0x55

	// Comparison on i32, 0x56-0x5B.
	OpEqI32 Opcode = 0x56
	OpNeI32 Opcode = 0x57
	OpLtI32 Opcode = 0x58
	OpLeI32 Opcode = 0x59
	OpGtI32 Opcode = 0x5a
	OpGeI32 Opcode = 0x5b

	// Comparison on i64, 0x5C-0x61.
	OpEqI64 Opcode = 0x5c
	OpNeI64 Opcode = 0x5d
	OpLtI64 Opcode = 0x5e
	OpLeI64 Opcode = 0x5f
	OpGtI64 Opcode = 0x60
	OpGeI64 Opcode = 0x61

	// Comparison on bigint, 0x62-0x65.
	OpEqBig Opcode = 0x62
	OpNeBig Opcode = 0x63
	OpLtBig Opcode = 0x64
	OpLeBig Opcode = 0x65

	// Comparison on the remaining types, 0x66-0x6F.
	OpEqBool Opcode = 0x66
	OpNeBool Opcode = 0x67
	OpEqStr  Opcode = 0x68
	OpNeStr  Opcode = 0x69
	OpEqRef  Opcode = 0x6a
	OpNeRef  Opcode = 0x6b
	OpEqNull Opcode = 0x6c
	OpNeNull Opcode = 0x6d
	OpLtStr  Opcode = 0x6e

	// Logic and bitwise, 0x70-0x7F.
	OpNot    Opcode = 0x70
	OpBitAnd Opcode = 0x71
	OpBitOr  Opcode = 0x72
	OpBitXor Opcode = 0x73
	OpBitNot Opcode = 0x74
	OpShl    Opcode = 0x75
	OpShr    Opcode = 0x76
	OpUshr   Opcode = 0x77

	// Conversions, 0x80-0x8F. Every lossy one traps; see spec/types.md.
	OpNumToI32 Opcode = 0x80
	OpNumToI64 Opcode = 0x81
	OpI32ToNum Opcode = 0x82
	OpI64ToNum Opcode = 0x83
	OpI32ToI64 Opcode = 0x84
	OpI64ToI32 Opcode = 0x85
	OpToBig    Opcode = 0x86
	OpBigToI64 Opcode = 0x87
	OpToStr    Opcode = 0x88

	// Control flow, 0x90-0x9F.
	OpJump          Opcode = 0x90
	OpJumpIfFalse   Opcode = 0x91
	OpJumpIfTrue    Opcode = 0x92
	OpJumpIfNull    Opcode = 0x93
	OpJumpIfNotNull Opcode = 0x94
	OpSwitchI32     Opcode = 0x95
	OpSwitchStr     Opcode = 0x96

	// Calls, 0xA0-0xAF.
	OpCall            Opcode = 0xa0
	OpCallClosure     Opcode = 0xa1
	OpInvokeVirtual   Opcode = 0xa2
	OpInvokeInterface Opcode = 0xa3
	OpCallNative      Opcode = 0xa4
	OpRet             Opcode = 0xa5
	OpRetVal          Opcode = 0xa6
	OpMakeClosure     Opcode = 0xa7

	// Objects and fields, 0xB0-0xBF.
	OpNew      Opcode = 0xb0
	OpGetField Opcode = 0xb1
	OpSetField Opcode = 0xb2
	OpIsType   Opcode = 0xb3
	OpCast     Opcode = 0xb4
	OpGetProp  Opcode = 0xb5
	OpSetProp  Opcode = 0xb6
	OpTypeofIs Opcode = 0xb7

	// Arrays, 0xC0-0xCF.
	OpNewArray  Opcode = 0xc0
	OpArrayLit  Opcode = 0xc1
	OpArrayGet  Opcode = 0xc2
	OpArraySet  Opcode = 0xc3
	OpArrayLen  Opcode = 0xc4
	OpArrayPush Opcode = 0xc5

	// Exceptions, 0xD0-0xDF.
	OpThrow   Opcode = 0xd0
	OpRethrow Opcode = 0xd1
	OpEndTry  Opcode = 0xd2

	// Concurrency, 0xE0-0xEF.
	OpAwait          Opcode = 0xe0
	OpSpawn          Opcode = 0xe1
	OpPromiseNew     Opcode = 0xe2
	OpPromiseResolve Opcode = 0xe3
	OpPromiseReject  Opcode = 0xe4
	OpYield          Opcode = 0xe5
	OpGenResume      Opcode = 0xe6
	OpGenYield       Opcode = 0xe7

	// Debugging, 0xF0. Never in an image: the debugger patches it over the
	// first byte of an instruction in its own copy of the code.
	OpBreak Opcode = 0xf0
)

// Stage marks when an opcode becomes reachable from source code. The whole
// table exists from the start so byte assignments never move, but the loader
// can reject an opcode whose stage has not landed, which turns "codegen emitted
// something the VM cannot run" into a clear load-time error.
type Stage uint8

// Roadmap stages, matching the numbered stages in the project plan.
const (
	StageCore       Stage = 6  // the non-recursive interpreter loop
	StageStdlib     Stage = 8  // arrays, strings, natives
	StageObjects    Stage = 9  // classes, interfaces, enums, closures
	StageExceptions Stage = 10 // try/catch/finally
	StageAsync      Stage = 12 // fibers, promises, await
	StageFlow       Stage = 21 // generators
	StageDebug      Stage = 24 // the debugger's BREAK
)

// opInfo describes an opcode: its mnemonic, how many immediate bytes follow,
// and the stage at which it becomes usable.
type opInfo struct {
	Name     string
	Operands int
	Stage    Stage
}

// variableOperands marks opcodes whose immediates are not a fixed width; their
// length depends on an embedded jump table, so the loader decodes them
// specially rather than skipping a constant number of bytes.
const variableOperands = -1

var opTable = map[Opcode]opInfo{
	OpHalt:      {"HALT", 0, StageCore},
	OpPop:       {"POP", 0, StageCore},
	OpDup:       {"DUP", 0, StageCore},
	OpSwap:      {"SWAP", 0, StageCore},
	OpPushConst: {"PUSH_CONST", 4, StageCore},
	OpPushTrue:  {"PUSH_TRUE", 0, StageCore},
	OpPushFalse: {"PUSH_FALSE", 0, StageCore},
	OpPushNull:  {"PUSH_NULL", 0, StageCore},
	OpPushI32_0: {"PUSH_I32_0", 0, StageCore},
	OpPushI32_1: {"PUSH_I32_1", 0, StageCore},

	OpLoadLocal:    {"LOAD_LOCAL", 2, StageCore},
	OpStoreLocal:   {"STORE_LOCAL", 2, StageCore},
	OpLoadUpvalue:  {"LOAD_UPVALUE", 2, StageObjects},
	OpStoreUpvalue: {"STORE_UPVALUE", 2, StageObjects},
	OpLoadGlobal:   {"LOAD_GLOBAL", 4, StageCore},
	OpStoreGlobal:  {"STORE_GLOBAL", 4, StageCore},
	OpNewCell:      {"NEW_CELL", 2, StageObjects},
	OpLoadCell:     {"LOAD_CELL", 0, StageObjects},
	OpStoreCell:    {"STORE_CELL", 0, StageObjects},

	OpAddNum: {"ADD_NUM", 0, StageCore},
	OpSubNum: {"SUB_NUM", 0, StageCore},
	OpMulNum: {"MUL_NUM", 0, StageCore},
	OpDivNum: {"DIV_NUM", 0, StageCore},
	OpRemNum: {"REM_NUM", 0, StageCore},
	OpPowNum: {"POW_NUM", 0, StageCore},
	OpNegNum: {"NEG_NUM", 0, StageCore},

	OpAddI32: {"ADD_I32", 0, StageCore},
	OpSubI32: {"SUB_I32", 0, StageCore},
	OpMulI32: {"MUL_I32", 0, StageCore},
	OpDivI32: {"DIV_I32", 0, StageCore},
	OpRemI32: {"REM_I32", 0, StageCore},
	OpNegI32: {"NEG_I32", 0, StageCore},

	OpAddI64: {"ADD_I64", 0, StageCore},
	OpSubI64: {"SUB_I64", 0, StageCore},
	OpMulI64: {"MUL_I64", 0, StageCore},
	OpDivI64: {"DIV_I64", 0, StageCore},
	OpRemI64: {"REM_I64", 0, StageCore},
	OpNegI64: {"NEG_I64", 0, StageCore},

	OpAddBig: {"ADD_BIG", 0, StageStdlib},
	OpSubBig: {"SUB_BIG", 0, StageStdlib},
	OpMulBig: {"MUL_BIG", 0, StageStdlib},
	OpDivBig: {"DIV_BIG", 0, StageStdlib},
	OpRemBig: {"REM_BIG", 0, StageStdlib},
	OpPowBig: {"POW_BIG", 0, StageStdlib},
	OpNegBig: {"NEG_BIG", 0, StageStdlib},

	OpConcatStr: {"CONCAT_STR", 0, StageCore},

	OpEqNum: {"EQ_NUM", 0, StageCore},
	OpNeNum: {"NE_NUM", 0, StageCore},
	OpLtNum: {"LT_NUM", 0, StageCore},
	OpLeNum: {"LE_NUM", 0, StageCore},
	OpGtNum: {"GT_NUM", 0, StageCore},
	OpGeNum: {"GE_NUM", 0, StageCore},

	OpEqI32: {"EQ_I32", 0, StageCore},
	OpNeI32: {"NE_I32", 0, StageCore},
	OpLtI32: {"LT_I32", 0, StageCore},
	OpLeI32: {"LE_I32", 0, StageCore},
	OpGtI32: {"GT_I32", 0, StageCore},
	OpGeI32: {"GE_I32", 0, StageCore},

	OpEqI64: {"EQ_I64", 0, StageCore},
	OpNeI64: {"NE_I64", 0, StageCore},
	OpLtI64: {"LT_I64", 0, StageCore},
	OpLeI64: {"LE_I64", 0, StageCore},
	OpGtI64: {"GT_I64", 0, StageCore},
	OpGeI64: {"GE_I64", 0, StageCore},

	OpEqBig: {"EQ_BIG", 0, StageStdlib},
	OpNeBig: {"NE_BIG", 0, StageStdlib},
	OpLtBig: {"LT_BIG", 0, StageStdlib},
	OpLeBig: {"LE_BIG", 0, StageStdlib},

	OpEqBool: {"EQ_BOOL", 0, StageCore},
	OpNeBool: {"NE_BOOL", 0, StageCore},
	OpEqStr:  {"EQ_STR", 0, StageCore},
	OpNeStr:  {"NE_STR", 0, StageCore},
	OpEqRef:  {"EQ_REF", 0, StageStdlib},
	OpNeRef:  {"NE_REF", 0, StageStdlib},
	OpEqNull: {"EQ_NULL", 0, StageCore},
	OpNeNull: {"NE_NULL", 0, StageCore},
	OpLtStr:  {"LT_STR", 0, StageStdlib},

	OpNot:    {"NOT", 0, StageCore},
	OpBitAnd: {"BIT_AND", 0, StageCore},
	OpBitOr:  {"BIT_OR", 0, StageCore},
	OpBitXor: {"BIT_XOR", 0, StageCore},
	OpBitNot: {"BIT_NOT", 0, StageCore},
	OpShl:    {"SHL", 0, StageCore},
	OpShr:    {"SHR", 0, StageCore},
	OpUshr:   {"USHR", 0, StageCore},

	OpNumToI32: {"NUM_TO_I32", 0, StageCore},
	OpNumToI64: {"NUM_TO_I64", 0, StageCore},
	OpI32ToNum: {"I32_TO_NUM", 0, StageCore},
	OpI64ToNum: {"I64_TO_NUM", 0, StageCore},
	OpI32ToI64: {"I32_TO_I64", 0, StageCore},
	OpI64ToI32: {"I64_TO_I32", 0, StageCore},
	OpToBig:    {"TO_BIG", 0, StageStdlib},
	OpBigToI64: {"BIG_TO_I64", 0, StageStdlib},
	OpToStr:    {"TO_STR", 0, StageCore},

	OpJump:          {"JUMP", 4, StageCore},
	OpJumpIfFalse:   {"JUMP_IF_FALSE", 4, StageCore},
	OpJumpIfTrue:    {"JUMP_IF_TRUE", 4, StageCore},
	OpJumpIfNull:    {"JUMP_IF_NULL", 4, StageCore},
	OpJumpIfNotNull: {"JUMP_IF_NOT_NULL", 4, StageCore},
	OpSwitchI32:     {"SWITCH_I32", variableOperands, StageObjects},
	OpSwitchStr:     {"SWITCH_STR", variableOperands, StageObjects},

	OpCall:            {"CALL", 5, StageCore},
	OpCallClosure:     {"CALL_CLOSURE", 1, StageObjects},
	OpInvokeVirtual:   {"INVOKE_VIRTUAL", 7, StageObjects},
	OpInvokeInterface: {"INVOKE_INTERFACE", 7, StageObjects},
	// CALL_NATIVE is core, not stage 8: console.log is a native from stage 1,
	// because output has to exist before anything else can be demonstrated.
	OpCallNative:  {"CALL_NATIVE", 5, StageCore},
	OpRet:         {"RET", 0, StageCore},
	OpRetVal:      {"RET_VAL", 0, StageCore},
	OpMakeClosure: {"MAKE_CLOSURE", 4, StageObjects},

	OpNew:      {"NEW", 4, StageObjects},
	OpGetField: {"GET_FIELD", 6, StageObjects},
	OpSetField: {"SET_FIELD", 6, StageObjects},
	OpIsType:   {"IS_TYPE", 4, StageObjects},
	OpCast:     {"CAST", 4, StageObjects},
	OpGetProp:  {"GET_PROP", 6, StageObjects},
	OpSetProp:  {"SET_PROP", 6, StageObjects},
	OpTypeofIs: {"TYPEOF_IS", 1, StageObjects},

	OpNewArray:  {"NEW_ARRAY", 1, StageStdlib},
	OpArrayLit:  {"ARRAY_LIT", 5, StageStdlib},
	OpArrayGet:  {"ARRAY_GET", 0, StageStdlib},
	OpArraySet:  {"ARRAY_SET", 0, StageStdlib},
	OpArrayLen:  {"ARRAY_LEN", 0, StageStdlib},
	OpArrayPush: {"ARRAY_PUSH", 0, StageStdlib},

	OpThrow:   {"THROW", 0, StageExceptions},
	OpRethrow: {"RETHROW", 0, StageExceptions},
	OpEndTry:  {"END_TRY", 0, StageExceptions},

	OpAwait:          {"AWAIT", 1, StageAsync},
	OpSpawn:          {"SPAWN", 1, StageAsync},
	OpPromiseNew:     {"PROMISE_NEW", 0, StageAsync},
	OpPromiseResolve: {"PROMISE_RESOLVE", 0, StageAsync},
	OpPromiseReject:  {"PROMISE_REJECT", 0, StageAsync},
	OpYield:          {"YIELD", 0, StageAsync},
	OpGenResume:      {"GEN_RESUME", 1, StageFlow},
	OpGenYield:       {"GEN_YIELD", 0, StageFlow},

	// BREAK is not Implemented: the loader refuses it, so it can only come
	// from the debugger's own patching (vm/debug.go).
	OpBreak: {"BREAK", 0, StageDebug},
}

// Name returns the opcode mnemonic, or a hex form when unknown.
func (o Opcode) Name() string {
	if info, ok := opTable[o]; ok {
		return info.Name
	}
	return fmt.Sprintf("OP_%#02x", byte(o))
}

// OperandBytes returns how many immediate bytes follow the opcode, and whether
// the opcode is known. A result of variableOperands means the width depends on
// an embedded jump table; use HasVariableOperands to detect that case.
func (o Opcode) OperandBytes() (int, bool) {
	info, ok := opTable[o]
	return info.Operands, ok
}

// HasVariableOperands reports whether the opcode carries a jump table instead
// of fixed-width immediates.
func (o Opcode) HasVariableOperands() bool {
	info, ok := opTable[o]
	return ok && info.Operands == variableOperands
}

// Stage returns the roadmap stage at which the opcode becomes usable.
func (o Opcode) Stage() Stage {
	return opTable[o].Stage
}

// Opcodes returns every known opcode, in unspecified order.
func Opcodes() []Opcode {
	all := make([]Opcode, 0, len(opTable))
	for op := range opTable {
		all = append(all, op)
	}
	return all
}

// File format constants.
const (
	Magic   uint32 = 0x56535400
	Version uint16 = 13

	// FlagDebugInfo marks an image that carries columns in the line tables
	// and the locals table; without it (a release image) the line table holds
	// only offset, line and file, which is what stack traces need.
	FlagDebugInfo uint16 = 1 << 0

	// FlagLibrary marks the image embedded in a compiled package (.tsvl): its
	// top level is only the package's own initialization, and its stubs and
	// markers are meaningful only to Program.Link. Unmarshal refuses it, so an
	// image extracted from a .tsvl and renamed .tsvc never runs; Link clears it.
	FlagLibrary uint16 = 1 << 1

	// MaxFrames bounds one fiber's call stack. Frames live on the VM heap, so
	// this is a policy limit rather than a host stack limit.
	MaxFrames = 10000

	// StepBudget bounds how many instructions one fiber runs before the
	// scheduler reschedules it. It affects fairness, never semantics.
	StepBudget = 10000
)

// ConstKind tags a constant pool entry.
type ConstKind byte

// Constant pool tags.
const (
	ConstNumber ConstKind = 0
	ConstI32    ConstKind = 1
	ConstI64    ConstKind = 2
	ConstString ConstKind = 3
	ConstBigint ConstKind = 4
)

// TypeofKind is the TYPEOF_IS immediate: the JavaScript typeof result it
// tests for.
type TypeofKind byte

// typeof results, in TYPEOF_IS order.
const (
	TypeofString   TypeofKind = 0
	TypeofNumber   TypeofKind = 1
	TypeofBigint   TypeofKind = 2
	TypeofBoolean  TypeofKind = 3
	TypeofObject   TypeofKind = 4
	TypeofFunction TypeofKind = 5
)

// Repr is how a value is stored in a field or array slot. The garbage
// collector needs this to find pointers without consulting type information.
type Repr byte

// Slot representations.
const (
	ReprValue  Repr = 0 // number, i32, i64, boolean
	ReprPtr    Repr = 1 // string, object, array, closure, promise, bigint
	ReprNumber Repr = 2 // number only; ARRAY_LIT builds an unboxed []float64
)

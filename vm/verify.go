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

// InstructionSize returns the total byte length of the instruction at pc,
// including a jump table. Tools that walk code must use it rather than
// OperandBytes, which has no fixed answer for SWITCH_I32 and SWITCH_STR.
func InstructionSize(code []byte, pc int) (int, error) {
	ins, err := decode(code, pc)
	if err != nil {
		return 0, err
	}
	return ins.Size, nil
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
// Stack depth and operand types are the job of Verify (verify_flow.go), which
// runs on every image loaded from a file and, under TSV_VERIFY or `tsv run
// --verify`, on what the compiler produces.
func (p *Program) validate() error {
	if len(p.Functions[p.Entry].Upvalues) > 0 {
		return fmt.Errorf("entry function %q has upvalues", p.Functions[p.Entry].Name)
	}
	for i, f := range p.Functions {
		if err := p.validateFunction(f); err != nil {
			return fmt.Errorf("function %d (%q): %w", i, f.Name, err)
		}
	}
	for i := range p.Types {
		if i == 0 {
			continue // the reserved "no type"
		}
		if err := p.validateType(i); err != nil {
			return fmt.Errorf("type %d (%q): %w", i, p.Types[i].Name, err)
		}
	}
	if err := p.validateSupers(); err != nil {
		return err
	}
	return p.validateClasses()
}

// validateSupers rejects an inheritance cycle in time linear in the types
// (walking each chain to its end is quadratic on a long one). The super
// indices are in range: validateType checked them.
func (p *Program) validateSupers() error {
	const onPath, done = 1, 2
	state := make([]uint8, len(p.Types))
	for i := range p.Types {
		var path []int
		cur := i
		for cur != 0 && state[cur] != done {
			if state[cur] == onPath {
				return fmt.Errorf("type %d (%q): inherits from itself", cur, p.Types[cur].Name)
			}
			state[cur] = onPath
			path = append(path, cur)
			cur = int(p.Types[cur].SuperIndex)
		}
		for _, j := range path {
			state[j] = done
		}
	}
	return nil
}

// validateClasses checks the metadata table: each entry names a distinct
// class, every type descriptor is well formed and points at the right kind
// of type entry, and every decorator site names a known file and a coherent
// target.
func (p *Program) validateClasses() error {
	seen := map[uint32]bool{}
	for i, c := range p.Classes {
		if c.Type == 0 || int(c.Type) >= len(p.Types) || p.Types[c.Type].Kind != TypeClass {
			return fmt.Errorf("class metadata %d names type %d, which is not a class", i, c.Type)
		}
		if seen[c.Type] {
			return fmt.Errorf("class metadata %d repeats type %d (%q)", i, c.Type, p.Types[c.Type].Name)
		}
		seen[c.Type] = true
		for k, prm := range c.Ctor {
			if err := p.validateTypeRef(prm.Type); err != nil {
				return fmt.Errorf("class %q constructor parameter %d: %w", p.Types[c.Type].Name, k, err)
			}
		}
		names := map[string]bool{}
		for k, f := range c.Fields {
			if names[f.Name] {
				return fmt.Errorf("class %q repeats field %q", p.Types[c.Type].Name, f.Name)
			}
			names[f.Name] = true
			if err := p.validateTypeRef(f.Type); err != nil {
				return fmt.Errorf("class %q field %d: %w", p.Types[c.Type].Name, k, err)
			}
		}
		for k, s := range c.Sites {
			if err := p.validateSite(s); err != nil {
				return fmt.Errorf("class %q decorator site %d: %w", p.Types[c.Type].Name, k, err)
			}
		}
		if c.Provider != nil {
			if err := p.validateProvider(c.Provider, len(c.Ctor)); err != nil {
				return fmt.Errorf("class %q provider: %w", p.Types[c.Type].Name, err)
			}
		}
	}
	return nil
}

// validateProvider checks a providers-table entry: a known lifecycle, a scope
// only on a scoped one, interfaces that are interfaces, and one dependency
// per constructor parameter, each naming a type of the right kind.
func (p *Program) validateProvider(pi *ProviderInfo, params int) error {
	if pi.Lifecycle >= lifecycles {
		return fmt.Errorf("unknown lifecycle %d", pi.Lifecycle)
	}
	if (pi.Lifecycle == LifeScoped) != (pi.Scope != "") {
		return fmt.Errorf("only a scoped provider has a scope, found lifecycle %d with scope %q", pi.Lifecycle, pi.Scope)
	}
	if pi.Lifecycle == LifeScoped && pi.Eager {
		return fmt.Errorf("a scoped provider cannot be eager")
	}
	for _, t := range pi.Provides {
		if int(t) >= len(p.Types) || t == 0 || p.Types[t].Kind != TypeInterface {
			return fmt.Errorf("provides type %d, which is not an interface", t)
		}
	}
	if len(pi.Deps) != params {
		return fmt.Errorf("has %d dependencies for %d constructor parameters", len(pi.Deps), params)
	}
	for i, d := range pi.Deps {
		var want TypeKind
		switch {
		case d.Kind >= depKinds:
			return fmt.Errorf("dependency %d has unknown kind %d", i, d.Kind)
		case d.Kind == DepClass:
			want = TypeClass
		case d.Kind == DepInterface || d.Kind == DepAll:
			want = TypeInterface
		default:
			if d.Type != 0 || d.Name == "" {
				return fmt.Errorf("dependency %d by name must have a name and no type", i)
			}
			continue
		}
		if d.Type == 0 || int(d.Type) >= len(p.Types) || p.Types[d.Type].Kind != want {
			return fmt.Errorf("dependency %d names type %d, which is not of the kind it asks for", i, d.Type)
		}
	}
	return nil
}

func (p *Program) validateTypeRef(t TypeRefInfo) error {
	if t.Kind >= refKinds {
		return fmt.Errorf("unknown type descriptor kind %d", t.Kind)
	}
	if t.Class != 0 {
		if t.Kind != RefClass && t.Kind != RefInterface {
			return fmt.Errorf("%q is not a class or interface descriptor but names type %d", t.Name, t.Class)
		}
		want, noun := TypeClass, "a class"
		if t.Kind == RefInterface {
			want, noun = TypeInterface, "an interface"
		}
		if int(t.Class) >= len(p.Types) || p.Types[t.Class].Kind != want {
			return fmt.Errorf("%q names type %d, which is not %s", t.Name, t.Class, noun)
		}
	}
	for _, a := range t.Args {
		if err := p.validateTypeRef(a); err != nil {
			return err
		}
	}
	return nil
}

func (p *Program) validateSite(s DecoratorSite) error {
	if s.Target >= siteTargets {
		return fmt.Errorf("unknown target %d", s.Target)
	}
	if int(s.File) >= len(p.Files) {
		return fmt.Errorf("file index %d out of range", s.File)
	}
	if s.Name == "" {
		return fmt.Errorf("a decorator site has no name")
	}
	if (s.Target == SiteClass) != (s.Member == "") {
		return fmt.Errorf("only a class site has no member, found target %d with member %q", s.Target, s.Member)
	}
	if s.Target != SiteParam && s.Param != 0 {
		return fmt.Errorf("only a parameter site has an index")
	}
	if s.Target == SiteClass && s.Static {
		return fmt.Errorf("a class site cannot be static")
	}
	return nil
}

// validateType checks one type table entry: its kind, that its fields
// occupy slots 0..n-1 exactly once, that a class's base chain is made of
// classes and ends, and that every vtable entry is a method (a function
// taking the receiver, without upvalues) and every slot is in range.
func (p *Program) validateType(i int) error {
	t := p.Types[i]
	if t.Kind > TypeObject {
		return fmt.Errorf("unknown kind %d", t.Kind)
	}
	if int(t.SuperIndex) >= len(p.Types) {
		return fmt.Errorf("super index %d out of range", t.SuperIndex)
	}
	if t.SuperIndex != 0 && (t.Kind != TypeClass || p.Types[t.SuperIndex].Kind != TypeClass) {
		return fmt.Errorf("only a class can extend, and only a class")
	}
	if t.File != 0 && int(t.File) >= len(p.Files) {
		return fmt.Errorf("file index %d out of range for %d files", t.File, len(p.Files))
	}
	for _, idx := range t.Interfaces {
		if int(idx) >= len(p.Types) || idx == 0 || p.Types[idx].Kind != TypeInterface {
			return fmt.Errorf("interface index %d does not name an interface", idx)
		}
	}
	used := make([]bool, len(t.Fields))
	for _, f := range t.Fields {
		if int(f.Slot) >= len(t.Fields) || used[f.Slot] {
			return fmt.Errorf("field %q has slot %d, but the %d fields need slots 0 to %d, each once",
				f.Name, f.Slot, len(t.Fields), len(t.Fields)-1)
		}
		if f.Repr != ReprValue && f.Repr != ReprPtr {
			return fmt.Errorf("field %q has unknown repr %d", f.Name, f.Repr)
		}
		used[f.Slot] = true
	}
	for _, m := range t.Methods {
		if int(m.FuncIndex) >= len(p.Functions) {
			return fmt.Errorf("method %q points at function %d, out of range", m.Name, m.FuncIndex)
		}
		if m.Slot >= t.VTableSize {
			return fmt.Errorf("method %q has slot %d but the vtable holds %d", m.Name, m.Slot, t.VTableSize)
		}
		if t.Kind != TypeClass {
			if m.FuncIndex != 0 {
				return fmt.Errorf("method %q of a view cannot have a body", m.Name)
			}
			continue
		}
		if fn := p.Functions[m.FuncIndex]; m.FuncIndex != 0 && (fn.ParamCount == 0 || len(fn.Upvalues) > 0) {
			return fmt.Errorf("method %q points at %q, which does not take a receiver or has upvalues", m.Name, fn.Name)
		}
	}
	if t.Kind != TypeClass && int(t.VTableSize) != len(t.Methods) {
		return fmt.Errorf("a view lists %d methods but declares %d", len(t.Methods), t.VTableSize)
	}
	return nil
}

func (p *Program) validateFunction(f *Function) error {
	if f.ParamCount > f.LocalCount {
		return fmt.Errorf("%d params but only %d local slots", f.ParamCount, f.LocalCount)
	}
	if len(f.LocalNames) > int(f.LocalCount) {
		return fmt.Errorf("%d local names but only %d local slots", len(f.LocalNames), f.LocalCount)
	}

	if err := validateLocals(f); err != nil {
		return err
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
		if !ins.Op.Implemented() {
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

	if err := p.validateHandlers(f, boundary); err != nil {
		return err
	}

	for i, l := range f.Lines {
		if int(l.Offset) > len(f.Code) {
			return fmt.Errorf("line entry %d points at offset %d, past the code", i, l.Offset)
		}
		if int(l.File) >= max(len(p.Files), 1) {
			return fmt.Errorf("line entry %d names file %d, but there are %d", i, l.File, len(p.Files))
		}
		if i > 0 && l.Offset < f.Lines[i-1].Offset {
			return fmt.Errorf("line table is not sorted at entry %d", i)
		}
	}
	return nil
}

// validateLocals checks the debug locals table: slots in range, ranges inside
// the code, rows ordered by where they start.
func validateLocals(f *Function) error {
	for i, lv := range f.Locals {
		if lv.Slot >= f.LocalCount {
			return fmt.Errorf("local %q has slot %d but there are %d local slots", lv.Name, lv.Slot, f.LocalCount)
		}
		if lv.Start > lv.End || int(lv.End) > len(f.Code) {
			return fmt.Errorf("local %q has range [%d,%d), outside the %d bytes of code", lv.Name, lv.Start, lv.End, len(f.Code))
		}
		if i > 0 && lv.Start < f.Locals[i-1].Start {
			return fmt.Errorf("locals table is not sorted at entry %d", i)
		}
	}
	return nil
}

// validateHandlers checks the handler table: each range is non-empty, within
// the code and on instruction boundaries; each target is an instruction;
// each caught type is 0 or a class; and two ranges are disjoint or nested,
// the inner one listed first, so the first match is the innermost.
func (p *Program) validateHandlers(f *Function, boundary []bool) error {
	for i, h := range f.Handlers {
		if h.StartPC >= h.EndPC {
			return fmt.Errorf("handler %d: range [%d,%d) is empty or inverted", i, h.StartPC, h.EndPC)
		}
		if int(h.EndPC) > len(f.Code) {
			return fmt.Errorf("handler %d: range [%d,%d) runs past the code", i, h.StartPC, h.EndPC)
		}
		if !boundary[h.StartPC] || !boundary[h.EndPC] {
			return fmt.Errorf("handler %d: range [%d,%d) does not start and end on instruction boundaries", i, h.StartPC, h.EndPC)
		}
		if int(h.HandlerPC) >= len(f.Code) || !boundary[h.HandlerPC] {
			return fmt.Errorf("handler %d: target %d is not an instruction boundary", i, h.HandlerPC)
		}
		if h.TypeIndex != 0 && (int(h.TypeIndex) >= len(p.Types) || p.Types[h.TypeIndex].Kind != TypeClass) {
			return fmt.Errorf("handler %d: caught type %d is not a class", i, h.TypeIndex)
		}
		for j, o := range f.Handlers[:i] {
			disjoint := o.EndPC <= h.StartPC || h.EndPC <= o.StartPC
			inner := h.StartPC <= o.StartPC && o.EndPC <= h.EndPC
			if !disjoint && !inner {
				return fmt.Errorf("handler %d: range [%d,%d) overlaps handler %d [%d,%d) without nesting inside it, or is listed after a range it contains",
					i, h.StartPC, h.EndPC, j, o.StartPC, o.EndPC)
			}
		}
	}
	return nil
}

// Implemented reports whether this VM can execute an opcode: its stage has
// landed and it is not one of the stage's opcodes still to come. Raising
// implementedStage, and emptying pending, is the last step of landing a
// stage, which keeps "the compiler emits it" and "the VM runs it" from
// drifting apart silently.
func (o Opcode) Implemented() bool {
	return o.Stage() <= implementedStage && !pending[o]
}

// implementedStage is the highest roadmap stage this VM can execute.
const implementedStage = StageFlow

// pending are the opcodes of implementedStage that arrive later. Stage 12 is
// complete, so there are none; the next stage raises implementedStage and
// lists here whatever of it is still to come.
var pending = map[Opcode]bool{}

// validateCaptures checks that each upvalue of target, made into a closure
// inside f, names a local slot or an upvalue that f has.
func validateCaptures(f, target *Function, pc int) error {
	for i, u := range target.Upvalues {
		limit, what := len(f.Upvalues), "upvalue"
		if u.FromLocal {
			limit, what = int(f.LocalCount), "local slot"
		}
		if int(u.Index) >= limit {
			return fmt.Errorf("MAKE_CLOSURE at offset %d: upvalue %d of %q captures %s %d, but %q has %d",
				pc, i, target.Name, what, u.Index, f.Name, limit)
		}
	}
	return nil
}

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

	case OpLoadLocal, OpStoreLocal, OpNewCell:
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
		if err := p.validateTable(ins); err != nil {
			return err
		}
		for _, e := range ins.Table {
			if err := checkJump(e.Target); err != nil {
				return err
			}
		}
		return checkJump(ins.Defalt)

	case OpTypeofIs:
		if k := TypeofKind(ins.u8(0)); k > TypeofFunction {
			return fmt.Errorf("TYPEOF_IS at offset %d has unknown kind %d", ins.PC, k)
		}

	case OpCall:
		idx := int(ins.u32(0))
		if idx >= len(p.Functions) {
			return fmt.Errorf("function index %d out of range at offset %d", idx, ins.PC)
		}
		if len(p.Functions[idx].Upvalues) > 0 {
			return fmt.Errorf("CALL at offset %d targets %q, which has upvalues and needs MAKE_CLOSURE",
				ins.PC, p.Functions[idx].Name)
		}
		if argc := ins.u8(4); int(argc) != int(p.Functions[idx].ParamCount) {
			return fmt.Errorf("CALL at offset %d passes %d argument(s) to %q, which takes %d",
				ins.PC, argc, p.Functions[idx].Name, p.Functions[idx].ParamCount)
		}

	case OpCallNative:
		if idx := int(ins.u32(0)); idx >= len(p.Natives) {
			return fmt.Errorf("native index %d out of range at offset %d", idx, ins.PC)
		} else if argc, want := int(ins.u8(4)), int(p.Natives[idx].ArgCount); argc != want {
			return fmt.Errorf("CALL_NATIVE at offset %d passes %d argument(s) to %q, which takes %d", ins.PC, argc, p.Natives[idx].Name, want)
		}

	case OpMakeClosure:
		idx := int(ins.u32(0))
		if idx >= len(p.Functions) {
			return fmt.Errorf("closure target %d out of range at offset %d", idx, ins.PC)
		}
		return validateCaptures(f, p.Functions[idx], ins.PC)

	case OpNew, OpIsType, OpCast, OpGetField, OpSetField, OpGetProp, OpSetProp, OpInvokeVirtual, OpInvokeInterface:
		return p.validateObjectOp(ins)

	case OpAwait:
		if m := ins.u8(0); m > AwaitSettle {
			return fmt.Errorf("AWAIT at offset %d has unknown mode %d", ins.PC, m)
		}

	case OpGenResume:
		if m := ins.u8(0); m > GenThrow {
			return fmt.Errorf("GEN_RESUME at offset %d has unknown mode %d", ins.PC, m)
		}

	case OpNewArray, OpArrayLit:
		r := Repr(ins.u8(0))
		if r == ReprNumber && ins.Op == OpNewArray {
			return fmt.Errorf("NEW_ARRAY at offset %d cannot use the number repr: its elements start as null", ins.PC)
		}
		if r != ReprValue && r != ReprPtr && r != ReprNumber {
			return fmt.Errorf("%s at offset %d has unknown element repr %d", ins.Op.Name(), ins.PC, r)
		}

	}
	return nil
}

// validateTable checks a jump table's keys: strictly increasing, so the
// VM can binary search, and for SWITCH_STR each a string constant, ordered
// by UTF-16 code units like LT_STR.
func (p *Program) validateTable(ins instruction) error {
	for i, e := range ins.Table {
		if ins.Op == OpSwitchStr {
			if int(e.Key) >= len(p.Constants) || p.Constants[e.Key].Kind != ConstString {
				return fmt.Errorf("SWITCH_STR at offset %d: key %d is not a string constant", ins.PC, e.Key)
			}
		}
		if i > 0 && !p.keyLess(ins.Op, ins.Table[i-1].Key, e.Key) {
			return fmt.Errorf("%s at offset %d: keys are not sorted and unique at entry %d", ins.Op.Name(), ins.PC, i)
		}
	}
	return nil
}

func (p *Program) keyLess(op Opcode, a, b uint32) bool {
	if op == OpSwitchI32 {
		return int32(a) < int32(b)
	}
	return LessUTF16(p.Constants[a].Str, p.Constants[b].Str)
}

// validateObjectOp checks an object opcode's type index, that the type has
// the right kind, and that its field or method slot exists.
func (p *Program) validateObjectOp(ins instruction) error {
	idx := int(ins.u32(0))
	if idx == 0 || idx >= len(p.Types) {
		return fmt.Errorf("%s at offset %d: type index %d out of range", ins.Op.Name(), ins.PC, idx)
	}
	t := p.Types[idx]
	var ok bool
	switch ins.Op {
	case OpNew:
		ok = t.Kind != TypeInterface
	case OpIsType, OpCast, OpInvokeVirtual:
		ok = t.Kind == TypeClass
	case OpGetField, OpSetField:
		ok = t.Kind != TypeInterface
	default: // the view opcodes
		ok = t.Kind != TypeClass
	}
	if !ok {
		return fmt.Errorf("%s at offset %d cannot use %q, which is a %s", ins.Op.Name(), ins.PC, t.Name, kindName(t.Kind))
	}
	slot := 0
	switch ins.Op {
	case OpGetField, OpSetField, OpGetProp, OpSetProp:
		if slot = int(ins.u16(4)); slot >= len(t.Fields) {
			return fmt.Errorf("%s at offset %d: field slot %d out of range for %q, which has %d fields",
				ins.Op.Name(), ins.PC, slot, t.Name, len(t.Fields))
		}
	case OpInvokeVirtual:
		if slot = int(ins.u16(4)); slot >= int(t.VTableSize) {
			return fmt.Errorf("%s at offset %d: vtable slot %d out of range for %q, which has %d",
				ins.Op.Name(), ins.PC, slot, t.Name, t.VTableSize)
		}
	case OpInvokeInterface:
		if slot = int(ins.u16(4)); slot >= len(t.Methods) {
			return fmt.Errorf("%s at offset %d: method slot %d out of range for %q, which has %d methods",
				ins.Op.Name(), ins.PC, slot, t.Name, len(t.Methods))
		}
	}
	return nil
}

func kindName(k TypeKind) string {
	switch k {
	case TypeClass:
		return "class"
	case TypeInterface:
		return "interface"
	}
	return "object shape"
}

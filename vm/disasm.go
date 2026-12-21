package vm

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// FormatNumber renders a `number` the way console.log and the disassembler do.
// It follows JavaScript's Number-to-string rules, which is what makes output
// from ported TypeScript match: an integral value prints without a decimal
// point, so 3 is "3" rather than "3.0".
func FormatNumber(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0" // String(-0) is "0"; Go would print "-0"
	}
	// JavaScript uses the shortest decimal that round-trips, which is what
	// 'g' with precision -1 produces. Rounding to fewer digits would hide
	// float64 behaviour: 0.1 + 0.2 must still print 0.30000000000000004.
	s := strconv.FormatFloat(f, 'g', -1, 64)

	// Go and JavaScript disagree on when to use exponent form. JavaScript uses
	// plain digits for exponents in [-7, 21), so rewrite those.
	if e := strings.IndexAny(s, "eE"); e >= 0 {
		if exp, err := strconv.Atoi(s[e+1:]); err == nil && exp >= -6 && exp < 21 {
			return strconv.FormatFloat(f, 'f', -1, 64)
		}
	}
	return s
}

// describeConstant renders a constant for the disassembler's comment column.
func describeConstant(c Constant) string {
	switch c.Kind {
	case ConstNumber:
		return "number " + FormatNumber(c.Num)
	case ConstI32:
		return "i32    " + strconv.FormatInt(int64(c.I32), 10)
	case ConstI64:
		return "i64    " + strconv.FormatInt(c.I64, 10)
	case ConstString:
		return "string " + strconv.Quote(c.Str)
	case ConstBigint:
		return "bigint " + c.Str + "n"
	default:
		return fmt.Sprintf("<tag %d>", c.Kind)
	}
}

// Disassemble renders the program as readable text. The format is stable so
// tests can assert on it; see spec/bytecode.md.
func (p *Program) Disassemble() string {
	var sb strings.Builder

	entry := "?"
	if p.Entry < len(p.Functions) {
		entry = p.Functions[p.Entry].Name
	}
	fmt.Fprintf(&sb, "TSX-VM bytecode v%d  entry=%s  globals=%d\n", Version, entry, len(p.Globals))
	if p.Checksum != "" {
		fmt.Fprintf(&sb, "checksum sha256:%s\n", p.Checksum)
	}
	if p.Flags&FlagLibrary != 0 {
		sb.WriteString("flags: library image (the code of a compiled package; not a program)\n")
	}

	if len(p.Files) > 1 {
		sb.WriteString("\nfiles:\n")
		for i, name := range p.Files {
			if i > 0 {
				fmt.Fprintf(&sb, "  %%%-3d %s\n", i, name)
			}
		}
	}

	sb.WriteString("\nconstants:\n")
	if len(p.Constants) == 0 {
		sb.WriteString("  (none)\n")
	}
	for i, c := range p.Constants {
		fmt.Fprintf(&sb, "  #%-3d %s\n", i, describeConstant(c))
	}

	if len(p.Types) > 1 {
		sb.WriteString("\ntypes:\n")
		for i, t := range p.Types {
			if i == 0 {
				continue // index 0 is the reserved "no type"
			}
			kind := kindName(t.Kind)
			fmt.Fprintf(&sb, "  @%-3d %s %s", i, kind, t.Name)
			if t.SuperIndex != 0 && int(t.SuperIndex) < len(p.Types) {
				fmt.Fprintf(&sb, " extends %s", p.Types[t.SuperIndex].Name)
			}
			if len(t.Fields) > 0 {
				names := make([]string, len(t.Fields))
				for k, f := range t.Fields {
					repr := "value"
					if f.Repr == ReprPtr {
						repr = "ptr"
					}
					names[k] = fmt.Sprintf("%s:%d %s", f.Name, f.Slot, repr)
				}
				fmt.Fprintf(&sb, "  fields=[%s]", strings.Join(names, " "))
			}
			if len(t.Methods) > 0 {
				names := make([]string, len(t.Methods))
				for k, m := range t.Methods {
					target := "abstract"
					if t.Kind != TypeClass {
						target = "view"
					} else if m.FuncIndex != 0 && int(m.FuncIndex) < len(p.Functions) {
						target = p.Functions[m.FuncIndex].Name
					}
					names[k] = fmt.Sprintf("%s:%d %s", m.Name, m.Slot, target)
				}
				fmt.Fprintf(&sb, "  methods=[%s]", strings.Join(names, " "))
			}
			fmt.Fprintf(&sb, "  vtable=%d\n", t.VTableSize)
		}
	}

	p.disassembleClasses(&sb)

	if len(p.Natives) > 0 {
		sb.WriteString("\nnatives:\n")
		for i, n := range p.Natives {
			async := ""
			if n.IsAsync {
				async = " async"
			}
			fmt.Fprintf(&sb, "  $%-3d %s/%d%s\n", i, n.Name, n.ArgCount, async)
		}
	}

	for _, f := range p.Functions {
		fmt.Fprintf(&sb, "\nfunction %s/%d  locals=%d maxStack=%d",
			f.Name, f.ParamCount, f.LocalCount, f.MaxStack)
		if len(f.Upvalues) > 0 {
			fmt.Fprintf(&sb, " upvalues=%d", len(f.Upvalues))
		}
		if f.Async {
			sb.WriteString(" async")
		}
		if file, _ := f.PosAt(len(f.Code)); file != 0 && int(file) < len(p.Files) {
			fmt.Fprintf(&sb, " file=%s", p.Files[file])
		}
		sb.WriteString("\n")
		p.disassembleCode(&sb, f)

		if len(f.LocalTypes) == int(f.LocalCount) && len(f.LocalTypes) > 0 || f.Result != 0 {
			var ps []string
			for i := 0; i < int(f.ParamCount) && i < len(f.LocalTypes); i++ {
				ps = append(ps, p.vtString(f.LocalTypes[i]))
			}
			fmt.Fprintf(&sb, "  declares: (%s) => %s\n", strings.Join(ps, ", "), p.vtString(f.Result))
		}
		for _, lv := range f.Locals {
			fmt.Fprintf(&sb, "  local %s: %s  slot=%d  [%04d,%04d)\n", lv.Name, lv.Type, lv.Slot, lv.Start, lv.End)
		}

		for _, h := range f.Handlers {
			caught := "any"
			if h.TypeIndex != 0 && int(h.TypeIndex) < len(p.Types) {
				caught = p.Types[h.TypeIndex].Name
			}
			if h.Finally {
				caught += " finally"
			}
			fmt.Fprintf(&sb, "  handler [%04d,%04d) -> %04d  catch %s\n",
				h.StartPC, h.EndPC, h.HandlerPC, caught)
		}
	}
	return sb.String()
}

// posText is "line" or, in a debug image, "line:col".
func posText(f *Function, pc int) string {
	_, line, col := f.PosColAt(pc)
	if col == 0 {
		return strconv.Itoa(line)
	}
	return fmt.Sprintf("%d:%d", line, col)
}

func (p *Program) disassembleCode(sb *strings.Builder, f *Function) {
	for pc := 0; pc < len(f.Code); {
		ins, err := decode(f.Code, pc)
		if err != nil {
			fmt.Fprintf(sb, "  %04d  line %-4s <%v>\n", pc, posText(f, pc), err)
			return
		}

		operand, comment := p.operandText(f, ins)
		line := fmt.Sprintf("  %04d  line %-4s %-16s %-10s", pc, posText(f, pc), ins.Op.Name(), operand)
		line = strings.TrimRight(line, " ")
		if comment != "" {
			pad := 46 - len(line)
			if pad < 1 {
				pad = 1
			}
			line += strings.Repeat(" ", pad) + "; " + comment
		}
		sb.WriteString(line + "\n")

		// A switch table is too wide for the instruction line, so it goes
		// underneath, one case per line.
		for _, e := range ins.Table {
			fmt.Fprintf(sb, "          case %-10s -> %04d\n", p.caseKey(ins.Op, e.Key), e.Target)
		}
		if len(ins.Table) > 0 {
			fmt.Fprintf(sb, "          default        -> %04d\n", ins.Defalt)
		}

		pc += ins.Size
	}
}

// operandText renders the immediate and an explanatory comment, if any. The
// comment is what makes a disassembly readable: a bare index tells nobody
// anything.
func (p *Program) operandText(f *Function, ins instruction) (operand, comment string) {
	switch ins.Op {
	case OpPushConst:
		idx := int(ins.u32(0))
		if idx < len(p.Constants) {
			return "#" + strconv.Itoa(idx), describeConstant(p.Constants[idx])
		}
		return "#" + strconv.Itoa(idx), "<out of range>"

	case OpLoadLocal, OpStoreLocal:
		slot := int(ins.u16(0))
		kind := "local"
		if slot < int(f.ParamCount) {
			kind = "param"
		}
		if slot < len(f.LocalNames) {
			kind += " " + f.LocalNames[slot]
		}
		return strconv.Itoa(slot), kind

	case OpLoadUpvalue, OpStoreUpvalue:
		idx := int(ins.u16(0))
		if idx < len(f.Upvalues) {
			return strconv.Itoa(idx), describeUpvalue(f.Upvalues[idx])
		}
		return strconv.Itoa(idx), "<out of range>"

	case OpNewCell:
		slot := int(ins.u16(0))
		if slot < len(f.LocalNames) {
			return strconv.Itoa(slot), "cell for " + f.LocalNames[slot]
		}
		return strconv.Itoa(slot), "cell"

	case OpLoadGlobal, OpStoreGlobal:
		idx := int(ins.u32(0))
		if idx < len(p.Globals) {
			return strconv.Itoa(idx), "global " + p.Globals[idx]
		}
		return strconv.Itoa(idx), "<out of range>"

	case OpCall:
		idx := int(ins.u32(0))
		argc := ins.u8(4)
		if idx < len(p.Functions) {
			return fmt.Sprintf("%d, %d", idx, argc), p.Functions[idx].Name
		}
		return fmt.Sprintf("%d, %d", idx, argc), "<out of range>"

	case OpCallNative:
		idx := int(ins.u32(0))
		argc := ins.u8(4)
		if idx < len(p.Natives) {
			return fmt.Sprintf("$%d, %d", idx, argc), p.Natives[idx].Name
		}
		return fmt.Sprintf("$%d, %d", idx, argc), "<out of range>"

	case OpCallClosure, OpSpawn:
		return strconv.Itoa(int(ins.u8(0))), "args"

	case OpMakeClosure:
		idx := int(ins.u32(0))
		if idx >= len(p.Functions) {
			return strconv.Itoa(idx), "<out of range>"
		}
		target := p.Functions[idx]
		comment := target.Name
		for i, u := range target.Upvalues {
			sep := "; "
			if i > 0 {
				sep = ", "
			}
			comment += sep + describeUpvalue(u)
		}
		return strconv.Itoa(idx), comment

	case OpInvokeVirtual, OpInvokeInterface:
		idx, slot := int(ins.u32(0)), int(ins.u16(4))
		return fmt.Sprintf("@%d, %d, %d", idx, slot, ins.u8(6)), p.memberName(idx, slot, true)

	case OpGetField, OpSetField, OpGetProp, OpSetProp:
		idx, slot := int(ins.u32(0)), int(ins.u16(4))
		return fmt.Sprintf("@%d, %d", idx, slot), p.memberName(idx, slot, false)

	case OpNew, OpIsType, OpCast:
		idx := int(ins.u32(0))
		if idx < len(p.Types) {
			return "@" + strconv.Itoa(idx), p.Types[idx].Name
		}
		return "@" + strconv.Itoa(idx), "<out of range>"

	case OpJump, OpJumpIfFalse, OpJumpIfTrue, OpJumpIfNull, OpJumpIfNotNull:
		return fmt.Sprintf("%04d", ins.u32(0)), ""

	case OpNewArray:
		return reprName(Repr(ins.u8(0))), "element repr"

	case OpArrayLit:
		return fmt.Sprintf("%s, %d", reprName(Repr(ins.u8(0))), ins.u32(1)), "elements"

	case OpSwitchI32, OpSwitchStr:
		return strconv.Itoa(len(ins.Table)) + " cases", ""

	case OpTypeofIs:
		return strconv.Itoa(int(ins.u8(0))), typeofName(TypeofKind(ins.u8(0)))

	case OpAwait:
		if ins.u8(0) == AwaitSettle {
			return "1", "wait for the outcome, never throw"
		}
		return "0", "value, or throw the rejection"

	case OpGenResume:
		return strconv.Itoa(int(ins.u8(0))), [...]string{"next", "return", "throw"}[min(ins.u8(0), GenThrow)]

	default:
		return "", ""
	}
}

// caseKey renders a jump table key: the integer, or the string constant.
func (p *Program) caseKey(op Opcode, key uint32) string {
	if op == OpSwitchI32 {
		return strconv.Itoa(int(int32(key)))
	}
	if int(key) < len(p.Constants) {
		return strconv.Quote(p.Constants[key].Str)
	}
	return "#" + strconv.Itoa(int(key))
}

// typeofNames is the typeof result of each TypeofKind, in TYPEOF_IS order.
var typeofNames = [...]string{"string", "number", "bigint", "boolean", "object", "function"}

func typeofName(k TypeofKind) string {
	if int(k) < len(typeofNames) {
		return "typeof " + strconv.Quote(typeofNames[k])
	}
	return "<unknown kind>"
}

// memberName names a field or method slot of a type: `Point.x`.
func (p *Program) memberName(idx, slot int, method bool) string {
	if idx >= len(p.Types) {
		return "<out of range>"
	}
	t := p.Types[idx]
	if method {
		for _, m := range t.Methods {
			if int(m.Slot) == slot {
				return t.Name + "." + m.Name
			}
		}
	} else {
		for _, f := range t.Fields {
			if int(f.Slot) == slot {
				return t.Name + "." + f.Name
			}
		}
	}
	return t.Name + " <no such slot>"
}

// describeUpvalue renders an upvalue descriptor: `captures local 2 (cell)`.
func describeUpvalue(u Upvalue) string {
	src := "upvalue"
	if u.FromLocal {
		src = "local"
	}
	s := fmt.Sprintf("captures %s %d", src, u.Index)
	if u.Cell {
		s += " (cell)"
	}
	return s
}

func reprName(r Repr) string {
	switch r {
	case ReprPtr:
		return "ptr"
	case ReprNumber:
		return "num"
	}
	return "value"
}

var siteNames = [...]string{"class", "method", "field", "param"}

// String prints a type descriptor the way the language writes the type.
func (t TypeRefInfo) String() string {
	s := t.Name
	if t.Kind == RefUnion {
		parts := make([]string, len(t.Args))
		for i, a := range t.Args {
			parts[i] = a.String()
		}
		s = strings.Join(parts, " | ")
	} else if len(t.Args) > 0 {
		parts := make([]string, len(t.Args))
		for i, a := range t.Args {
			parts[i] = a.String()
		}
		s += "<" + strings.Join(parts, ", ") + ">"
	}
	if t.Nullable && t.Kind != RefNull {
		s += " | null"
	}
	return s
}

// disassembleClasses lists each class's constructor parameter types and
// decorator sites (the metadata table of version 6 and 7).
func (p *Program) disassembleClasses(sb *strings.Builder) {
	if len(p.Classes) == 0 {
		return
	}
	sb.WriteString("\nmetadata:\n")
	for _, c := range p.Classes {
		fmt.Fprintf(sb, "  @%-3d %s\n", c.Type, p.Types[c.Type].Name)
		if len(c.Ctor) > 0 {
			parts := make([]string, len(c.Ctor))
			for i, prm := range c.Ctor {
				parts[i] = fmt.Sprintf("%s: %s", prm.Name, prm.Type)
			}
			fmt.Fprintf(sb, "        constructor(%s)\n", strings.Join(parts, ", "))
		}
		for _, f := range c.Fields {
			ro := ""
			if f.Readonly {
				ro = "readonly "
			}
			fmt.Fprintf(sb, "        field %s%s: %s\n", ro, f.Name, f.Type)
		}
		for _, s := range c.Sites {
			fmt.Fprintf(sb, "        @%s on %s", s.Name, siteNames[s.Target])
			if s.Target != SiteClass {
				static := ""
				if s.Static {
					static = "static "
				}
				fmt.Fprintf(sb, " %s%s", static, s.Member)
				if s.Target == SiteParam {
					fmt.Fprintf(sb, "[%d]", s.Param)
				}
			}
			fmt.Fprintf(sb, "  (%s:%d:%d)\n", p.fileName(s.File), s.Line, s.Col)
		}
		if c.Provider != nil {
			p.disassembleProvider(sb, c.Provider)
		}
	}
}

var (
	lifecycleNames = [...]string{"transient", "singleton", "scoped"}
	depNames       = [...]string{"class", "interface", "name", "all"}
)

// disassembleProvider prints a providers-table entry (version 7).
func (p *Program) disassembleProvider(sb *strings.Builder, pi *ProviderInfo) {
	fmt.Fprintf(sb, "        provider %s", lifecycleNames[pi.Lifecycle])
	if pi.Scope != "" {
		fmt.Fprintf(sb, "(%s)", pi.Scope)
	}
	if pi.Name != "" {
		fmt.Fprintf(sb, " name=%q", pi.Name)
	}
	if len(pi.Tags) > 0 {
		fmt.Fprintf(sb, " tags=%s", strings.Join(pi.Tags, ","))
	}
	if pi.Eager {
		sb.WriteString(" eager")
	}
	sb.WriteString("\n")
	if len(pi.Provides) > 0 {
		names := make([]string, len(pi.Provides))
		for i, t := range pi.Provides {
			names[i] = p.Types[t].Name
		}
		fmt.Fprintf(sb, "          provides %s\n", strings.Join(names, ", "))
	}
	for i, d := range pi.Deps {
		what := d.Name
		if d.Type != 0 {
			what = p.Types[d.Type].Name
		}
		opt := ""
		if d.Optional {
			opt = " optional"
		}
		fmt.Fprintf(sb, "          dep[%d] %s %s%s\n", i, depNames[d.Kind], what, opt)
	}
}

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
			kind := "class"
			if t.Kind == TypeInterface {
				kind = "interface"
			}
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
			fmt.Fprintf(&sb, "  vtable=%d\n", t.VTableSize)
		}
	}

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
		sb.WriteString("\n")
		p.disassembleCode(&sb, f)

		for _, h := range f.Handlers {
			caught := "any"
			if h.TypeIndex != 0 && int(h.TypeIndex) < len(p.Types) {
				caught = p.Types[h.TypeIndex].Name
			}
			fmt.Fprintf(&sb, "  handler [%04d,%04d) -> %04d  catch %s\n",
				h.StartPC, h.EndPC, h.HandlerPC, caught)
		}
	}
	return sb.String()
}

func (p *Program) disassembleCode(sb *strings.Builder, f *Function) {
	for pc := 0; pc < len(f.Code); {
		ins, err := decode(f.Code, pc)
		if err != nil {
			fmt.Fprintf(sb, "  %04d  line %-4d <%v>\n", pc, f.LineAt(pc), err)
			return
		}

		operand, comment := p.operandText(f, ins)
		line := fmt.Sprintf("  %04d  line %-4d %-16s %-10s", pc, f.LineAt(pc), ins.Op.Name(), operand)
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
			fmt.Fprintf(sb, "          case %-10d -> %04d\n", int32(e.Key), e.Target)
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
		if slot < int(f.ParamCount) {
			return strconv.Itoa(slot), "param"
		}
		return strconv.Itoa(slot), "local"

	case OpLoadUpvalue, OpStoreUpvalue:
		idx := int(ins.u16(0))
		if idx < len(f.Upvalues) {
			u := f.Upvalues[idx]
			src := "upvalue"
			if u.FromLocal {
				src = "local"
			}
			return strconv.Itoa(idx), fmt.Sprintf("captures %s %d", src, u.Index)
		}
		return strconv.Itoa(idx), "<out of range>"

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
		if idx < len(p.Functions) {
			return strconv.Itoa(idx), p.Functions[idx].Name
		}
		return strconv.Itoa(idx), "<out of range>"

	case OpInvokeVirtual:
		return fmt.Sprintf("%d, %d", ins.u16(0), ins.u8(2)), "vtable slot"

	case OpInvokeInterface:
		idx := int(ins.u32(0))
		name := "<out of range>"
		if idx < len(p.Types) {
			name = p.Types[idx].Name
		}
		return fmt.Sprintf("@%d, %d, %d", idx, ins.u16(4), ins.u8(6)), name

	case OpNew, OpIsType, OpCast:
		idx := int(ins.u32(0))
		if idx < len(p.Types) {
			return "@" + strconv.Itoa(idx), p.Types[idx].Name
		}
		return "@" + strconv.Itoa(idx), "<out of range>"

	case OpGetField, OpSetField:
		return strconv.Itoa(int(ins.u16(0))), "field slot"

	case OpJump, OpJumpIfFalse, OpJumpIfTrue, OpJumpIfNull, OpJumpIfNotNull:
		return fmt.Sprintf("%04d", ins.u32(0)), ""

	case OpNewArray:
		return reprName(Repr(ins.u8(0))), "element repr"

	case OpArrayLit:
		return fmt.Sprintf("%s, %d", reprName(Repr(ins.u8(0))), ins.u32(1)), "elements"

	case OpSwitchI32, OpSwitchStr:
		return strconv.Itoa(len(ins.Table)) + " cases", ""

	default:
		return "", ""
	}
}

func reprName(r Repr) string {
	if r == ReprPtr {
		return "ptr"
	}
	return "value"
}

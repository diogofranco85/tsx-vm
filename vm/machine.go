package vm

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"strings"
)

// Value is a runtime value. The bytecode is typed, so the interpreter never
// inspects a dynamic type to decide what an instruction means; the assertions
// below only unbox a value the opcode already guarantees.
//
// ponytail: an interface box costs an allocation for float64 and the integer
// types. The upgrade is a struct of {8-byte word, pointer} or NaN-boxing,
// which also gives the stage-11 garbage collector a flat heap to scan. Do it
// then, not before a benchmark asks.
type Value any

// Trap is a runtime error carrying a stack trace built from the line tables.
// Once fibers land (stage 12) a trap becomes a rejection of the current
// fiber's promise; until then it terminates the program.
type Trap struct {
	Detail string
	Frames []TraceEntry
}

// TraceEntry is one line of a stack trace.
type TraceEntry struct {
	Function string
	Line     int
}

func (t *Trap) Error() string {
	var sb strings.Builder
	sb.WriteString("runtime error: ")
	sb.WriteString(t.Detail)
	for _, f := range t.Frames {
		fmt.Fprintf(&sb, "\n\tat %s (line %d)", f.Function, f.Line)
	}
	return sb.String()
}

// frame is one activation record. Frames live in a slice on the VM's heap, not
// on the host stack, which is what lets the interpreter loop stay flat and
// what will let a fiber keep its own stack in stage 12.
type frame struct {
	fn     *Function
	locals []Value
	pc     int
	// base is where this frame's operands start in the shared operand stack.
	base int
}

// uninitialized marks a global whose declaration has not run yet. It is
// distinct from null, which is an ordinary value a global can hold.
type uninitialized struct{}

// NativeFunc is a host function callable through CALL_NATIVE. Arguments arrive
// in declaration order. Returning a nil Value means void.
type NativeFunc func(m *Machine, args []Value) (Value, error)

// Machine executes a Program.
type Machine struct {
	prog    *Program
	out     *bufio.Writer
	errOut  io.Writer
	stack   []Value
	sp      int
	calls   []frame
	natives []NativeFunc
	globals []Value
}

// New creates a Machine. Program output goes to out; console.error goes to
// errOut.
func New(p *Program, out, errOut io.Writer) (*Machine, error) {
	m := &Machine{prog: p, out: bufio.NewWriter(out), errOut: errOut,
		globals: make([]Value, len(p.Globals))}
	// Every global starts in its temporal dead zone, like a JavaScript `let`:
	// a function can run before the declaration that initializes it.
	for i := range m.globals {
		m.globals[i] = uninitialized{}
	}
	if err := m.bindNatives(); err != nil {
		return nil, err
	}
	return m, nil
}

// bindNatives resolves the module's native table to host functions at load
// time, so an unknown native fails before anything runs rather than in the
// middle of execution.
func (m *Machine) bindNatives() error {
	m.natives = make([]NativeFunc, len(m.prog.Natives))
	for i, ref := range m.prog.Natives {
		fn, ok := builtinNatives[ref.Name]
		if !ok {
			return fmt.Errorf("this VM does not provide the native %q required by the program", ref.Name)
		}
		m.natives[i] = fn
	}
	return nil
}

// Run loads and executes a program, flushing output even when it traps.
func Run(p *Program, out, errOut io.Writer) error {
	m, err := New(p, out, errOut)
	if err != nil {
		return err
	}
	runErr := m.Run()
	// Output produced before a trap is real, so flush regardless.
	if ferr := m.out.Flush(); ferr != nil && runErr == nil {
		runErr = ferr
	}
	return runErr
}

// Run executes the entry point until HALT or until it returns.
func (m *Machine) Run() error {
	entry := m.prog.Functions[m.prog.Entry]
	if entry.ParamCount != 0 {
		return m.trap("entry function %q must take no parameters", entry.Name)
	}
	m.calls = append(m.calls, frame{
		fn:     entry,
		locals: make([]Value, entry.LocalCount),
		base:   m.sp,
	})
	return m.loop()
}

// Print writes to the program's stdout. Natives use it so that buffering and
// flushing stay in one place.
func (m *Machine) Print(s string) { m.out.WriteString(s) }

// PrintErr writes to the program's stderr, flushing stdout first so the two
// streams stay in order.
func (m *Machine) PrintErr(s string) {
	m.out.Flush()
	fmt.Fprint(m.errOut, s)
}

// trap builds a Trap with the current stack trace.
func (m *Machine) trap(format string, args ...any) error {
	t := &Trap{Detail: fmt.Sprintf(format, args...)}
	for i := len(m.calls) - 1; i >= 0; i-- {
		f := m.calls[i]
		// pc already points past the current instruction, so step back into it
		// for the line lookup.
		t.Frames = append(t.Frames, TraceEntry{
			Function: f.fn.Name,
			Line:     f.fn.LineAt(max(0, f.pc-1)),
		})
	}
	return t
}

func (m *Machine) push(v Value) {
	if m.sp == len(m.stack) {
		m.stack = append(m.stack, v)
	} else {
		m.stack[m.sp] = v
	}
	m.sp++
}

func (m *Machine) pop() Value {
	m.sp--
	return m.stack[m.sp]
}

func (m *Machine) popNum() float64 { return m.pop().(float64) }
func (m *Machine) popI32() int32   { return m.pop().(int32) }
func (m *Machine) popI64() int64   { return m.pop().(int64) }
func (m *Machine) popBool() bool   { return m.pop().(bool) }
func (m *Machine) popStr() string  { return m.pop().(string) }

// loop is the interpreter. It is deliberately **not recursive**: a call pushes
// a frame and continues the same loop, so recursion depth is bounded by
// MaxFrames rather than by the host stack. The loader validated opcodes,
// immediate widths, jump targets and every index, so the body decodes without
// bounds checks.
func (m *Machine) loop() error {
	for {
		f := &m.calls[len(m.calls)-1]
		code := f.fn.Code

		if f.pc >= len(code) {
			return m.trap("execution ran past the end of function %q", f.fn.Name)
		}

		op := Opcode(code[f.pc])
		f.pc++

		switch op {
		case OpHalt:
			return nil

		case OpPop:
			m.sp--
		case OpDup:
			m.push(m.stack[m.sp-1])
		case OpSwap:
			m.stack[m.sp-1], m.stack[m.sp-2] = m.stack[m.sp-2], m.stack[m.sp-1]

		case OpPushConst:
			idx := u32At(code, f.pc)
			f.pc += 4
			c := m.prog.Constants[idx]
			switch c.Kind {
			case ConstNumber:
				m.push(c.Num)
			case ConstI32:
				m.push(c.I32)
			case ConstI64:
				m.push(c.I64)
			default:
				m.push(c.Str)
			}

		case OpPushTrue:
			m.push(true)
		case OpPushFalse:
			m.push(false)
		case OpPushNull:
			m.push(nil)
		case OpPushI32_0:
			m.push(int32(0))
		case OpPushI32_1:
			m.push(int32(1))

		case OpLoadLocal:
			slot := u16At(code, f.pc)
			f.pc += 2
			m.push(f.locals[slot])
		case OpStoreLocal:
			slot := u16At(code, f.pc)
			f.pc += 2
			f.locals[slot] = m.pop()

		// --- number: IEEE-754, so no operation here can trap ---
		case OpAddNum:
			b, a := m.popNum(), m.popNum()
			m.push(a + b)
		case OpSubNum:
			b, a := m.popNum(), m.popNum()
			m.push(a - b)
		case OpMulNum:
			b, a := m.popNum(), m.popNum()
			m.push(a * b)
		case OpDivNum:
			// Division by zero yields +Inf, -Inf or NaN, matching JavaScript.
			b, a := m.popNum(), m.popNum()
			m.push(a / b)
		case OpRemNum:
			// math.Mod is truncated with the sign of the dividend, which is
			// exactly JavaScript's %.
			b, a := m.popNum(), m.popNum()
			m.push(math.Mod(a, b))
		case OpPowNum:
			b, a := m.popNum(), m.popNum()
			m.push(math.Pow(a, b))
		case OpNegNum:
			m.push(-m.popNum())

		// --- i32: wraps on overflow, traps on division by zero ---
		case OpAddI32:
			b, a := m.popI32(), m.popI32()
			m.push(a + b)
		case OpSubI32:
			b, a := m.popI32(), m.popI32()
			m.push(a - b)
		case OpMulI32:
			b, a := m.popI32(), m.popI32()
			m.push(a * b)
		case OpDivI32:
			b, a := m.popI32(), m.popI32()
			if b == 0 {
				return m.trap("integer division by zero")
			}
			if a == math.MinInt32 && b == -1 {
				m.push(a) // wraps, rather than faulting like the hardware
			} else {
				m.push(a / b)
			}
		case OpRemI32:
			b, a := m.popI32(), m.popI32()
			if b == 0 {
				return m.trap("integer remainder by zero")
			}
			if a == math.MinInt32 && b == -1 {
				m.push(int32(0))
			} else {
				m.push(a % b)
			}
		case OpNegI32:
			m.push(-m.popI32())

		// --- i64 ---
		case OpAddI64:
			b, a := m.popI64(), m.popI64()
			m.push(a + b)
		case OpSubI64:
			b, a := m.popI64(), m.popI64()
			m.push(a - b)
		case OpMulI64:
			b, a := m.popI64(), m.popI64()
			m.push(a * b)
		case OpDivI64:
			b, a := m.popI64(), m.popI64()
			if b == 0 {
				return m.trap("integer division by zero")
			}
			if a == math.MinInt64 && b == -1 {
				m.push(a)
			} else {
				m.push(a / b)
			}
		case OpRemI64:
			b, a := m.popI64(), m.popI64()
			if b == 0 {
				return m.trap("integer remainder by zero")
			}
			if a == math.MinInt64 && b == -1 {
				m.push(int64(0))
			} else {
				m.push(a % b)
			}
		case OpNegI64:
			m.push(-m.popI64())

		case OpConcatStr:
			b, a := m.popStr(), m.popStr()
			m.push(a + b)

		// --- comparison ---
		case OpEqNum:
			b, a := m.popNum(), m.popNum()
			m.push(a == b)
		case OpNeNum:
			b, a := m.popNum(), m.popNum()
			m.push(a != b)
		case OpLtNum:
			b, a := m.popNum(), m.popNum()
			m.push(a < b)
		case OpLeNum:
			b, a := m.popNum(), m.popNum()
			m.push(a <= b)
		case OpGtNum:
			b, a := m.popNum(), m.popNum()
			m.push(a > b)
		case OpGeNum:
			b, a := m.popNum(), m.popNum()
			m.push(a >= b)

		case OpEqI32:
			b, a := m.popI32(), m.popI32()
			m.push(a == b)
		case OpNeI32:
			b, a := m.popI32(), m.popI32()
			m.push(a != b)
		case OpLtI32:
			b, a := m.popI32(), m.popI32()
			m.push(a < b)
		case OpLeI32:
			b, a := m.popI32(), m.popI32()
			m.push(a <= b)
		case OpGtI32:
			b, a := m.popI32(), m.popI32()
			m.push(a > b)
		case OpGeI32:
			b, a := m.popI32(), m.popI32()
			m.push(a >= b)

		case OpEqI64:
			b, a := m.popI64(), m.popI64()
			m.push(a == b)
		case OpNeI64:
			b, a := m.popI64(), m.popI64()
			m.push(a != b)
		case OpLtI64:
			b, a := m.popI64(), m.popI64()
			m.push(a < b)
		case OpLeI64:
			b, a := m.popI64(), m.popI64()
			m.push(a <= b)
		case OpGtI64:
			b, a := m.popI64(), m.popI64()
			m.push(a > b)
		case OpGeI64:
			b, a := m.popI64(), m.popI64()
			m.push(a >= b)

		case OpEqBool:
			b, a := m.popBool(), m.popBool()
			m.push(a == b)
		case OpNeBool:
			b, a := m.popBool(), m.popBool()
			m.push(a != b)
		case OpEqStr:
			b, a := m.popStr(), m.popStr()
			m.push(a == b)
		case OpNeStr:
			b, a := m.popStr(), m.popStr()
			m.push(a != b)
		case OpEqNull:
			m.push(m.pop() == nil)
		case OpNeNull:
			m.push(m.pop() != nil)

		case OpNot:
			m.push(!m.popBool())

		// --- bitwise, on the integer types only ---
		case OpBitAnd:
			m.binaryInt(func(a, b int32) int32 { return a & b }, func(a, b int64) int64 { return a & b })
		case OpBitOr:
			m.binaryInt(func(a, b int32) int32 { return a | b }, func(a, b int64) int64 { return a | b })
		case OpBitXor:
			m.binaryInt(func(a, b int32) int32 { return a ^ b }, func(a, b int64) int64 { return a ^ b })
		case OpBitNot:
			switch v := m.pop().(type) {
			case int32:
				m.push(^v)
			default:
				m.push(^v.(int64))
			}
		case OpShl:
			m.binaryInt(
				func(a, b int32) int32 { return a << (uint32(b) & 31) },
				func(a, b int64) int64 { return a << (uint64(b) & 63) })
		case OpShr:
			m.binaryInt(
				func(a, b int32) int32 { return a >> (uint32(b) & 31) },
				func(a, b int64) int64 { return a >> (uint64(b) & 63) })
		case OpUshr:
			m.binaryInt(
				func(a, b int32) int32 { return int32(uint32(a) >> (uint32(b) & 31)) },
				func(a, b int64) int64 { return int64(uint64(a) >> (uint64(b) & 63)) })

		// --- conversions; the lossy ones trap, by design ---
		case OpNumToI32:
			v := m.popNum()
			if v != math.Trunc(v) || math.IsNaN(v) || v < math.MinInt32 || v > math.MaxInt32 {
				return m.trap("cannot convert %s to i32: it is not an integer in range", FormatNumber(v))
			}
			m.push(int32(v))
		case OpNumToI64:
			v := m.popNum()
			if v != math.Trunc(v) || math.IsNaN(v) || v < math.MinInt64 || v > math.MaxInt64 {
				return m.trap("cannot convert %s to i64: it is not an integer in range", FormatNumber(v))
			}
			m.push(int64(v))
		case OpI32ToNum:
			m.push(float64(m.popI32()))
		case OpI64ToNum:
			m.push(float64(m.popI64()))
		case OpI32ToI64:
			m.push(int64(m.popI32()))
		case OpI64ToI32:
			v := m.popI64()
			if v < math.MinInt32 || v > math.MaxInt32 {
				return m.trap("cannot convert %d to i32: out of range", v)
			}
			m.push(int32(v))
		case OpToStr:
			m.push(Format(m.pop()))

		// --- control flow ---
		case OpJump:
			f.pc = int(u32At(code, f.pc))
		case OpJumpIfFalse:
			target := int(u32At(code, f.pc))
			f.pc += 4
			if !m.popBool() {
				f.pc = target
			}
		case OpJumpIfTrue:
			target := int(u32At(code, f.pc))
			f.pc += 4
			if m.popBool() {
				f.pc = target
			}
		case OpLoadGlobal:
			idx := u32At(code, f.pc)
			f.pc += 4
			v := m.globals[idx]
			if _, dead := v.(uninitialized); dead {
				return m.trap("cannot access %q before its declaration runs", m.prog.Globals[idx])
			}
			m.push(v)
		case OpStoreGlobal:
			m.globals[u32At(code, f.pc)] = m.pop()
			f.pc += 4

		case OpJumpIfNull:
			target := int(u32At(code, f.pc))
			f.pc += 4
			if m.pop() == nil {
				f.pc = target
			}
		case OpJumpIfNotNull:
			target := int(u32At(code, f.pc))
			f.pc += 4
			if m.pop() != nil {
				f.pc = target
			}

		case OpCall:
			idx := u32At(code, f.pc)
			argc := int(code[f.pc+4])
			f.pc += 5
			if err := m.call(m.prog.Functions[idx], argc); err != nil {
				return err
			}

		case OpCallNative:
			idx := u32At(code, f.pc)
			argc := int(code[f.pc+4])
			f.pc += 5
			if err := m.callNative(int(idx), argc); err != nil {
				return err
			}

		case OpRet:
			if done := m.ret(nil, false); done {
				return nil
			}
		case OpRetVal:
			v := m.pop()
			if done := m.ret(v, true); done {
				return nil
			}

		default:
			// The loader rejects unknown and not-yet-implemented opcodes, so
			// reaching here means the loader and this switch disagree.
			return m.trap("opcode %s is not implemented by this VM", op.Name())
		}
	}
}

// binaryInt applies whichever of the two integer widths is on the stack. The
// checker guarantees both operands share a type, so peeking at one is enough.
func (m *Machine) binaryInt(f32 func(a, b int32) int32, f64 func(a, b int64) int64) {
	switch b := m.pop().(type) {
	case int32:
		a := m.popI32()
		m.push(f32(a, b))
	default:
		a := m.popI64()
		m.push(f64(a, b.(int64)))
	}
}

func u16At(code []byte, at int) uint16 {
	return uint16(code[at]) | uint16(code[at+1])<<8
}

func u32At(code []byte, at int) uint32 {
	return uint32(code[at]) | uint32(code[at+1])<<8 |
		uint32(code[at+2])<<16 | uint32(code[at+3])<<24
}

func (m *Machine) call(fn *Function, argc int) error {
	if len(m.calls) >= MaxFrames {
		return m.trap("call stack overflow (more than %d frames); check for runaway recursion", MaxFrames)
	}
	// Arguments were pushed left to right, so they already sit in slot order.
	locals := make([]Value, fn.LocalCount)
	copy(locals, m.stack[m.sp-argc:m.sp])
	m.sp -= argc

	m.calls = append(m.calls, frame{fn: fn, locals: locals, base: m.sp})
	return nil
}

func (m *Machine) callNative(idx, argc int) error {
	args := make([]Value, argc)
	copy(args, m.stack[m.sp-argc:m.sp])
	m.sp -= argc

	result, err := m.natives[idx](m, args)
	if err != nil {
		return m.trap("%s: %v", m.prog.Natives[idx].Name, err)
	}
	if result != nil {
		m.push(result)
	}
	return nil
}

// ret pops the frame and reports whether the entry function just returned.
func (m *Machine) ret(v Value, hasValue bool) bool {
	f := m.calls[len(m.calls)-1]
	m.sp = f.base // discard anything the callee left behind
	m.calls = m.calls[:len(m.calls)-1]
	if len(m.calls) == 0 {
		return true
	}
	if hasValue {
		m.push(v)
	}
	return false
}

// Format renders a value the way console.log does, following JavaScript's
// rules so that output from ported TypeScript matches.
func Format(v Value) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case float64:
		return FormatNumber(x)
	case int32:
		return fmt.Sprintf("%d", x)
	case int64:
		return fmt.Sprintf("%d", x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case string:
		return x
	default:
		return fmt.Sprintf("<unprintable %T>", v)
	}
}

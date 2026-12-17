package vm

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"strings"
	"sync/atomic"
)

// Trap is a runtime error carrying a stack trace built from the line tables.
// Kind is the Error class it becomes when a handler may catch it
// (spec/bytecode.md, "Runtime errors"); uncaught, it terminates the program
// with this message. Once fibers land (stage 12) an uncaught trap becomes a
// rejection of the current fiber's promise.
type Trap struct {
	Kind   string
	Detail string
	// Code is the `code` field of an FsError or NetError ("ENOENT").
	Code string
	// DbKind and DbState fill a TdbcError's kind and sqlState.
	DbKind, DbState string
	Frames          []TraceEntry
}

// TraceEntry is one line of a stack trace. Async marks a function that is
// suspended in an `await` further up the chain of promises: the frames that
// are waiting for the one that threw.
type TraceEntry struct {
	Function string
	File     string
	Line     int
	Async    bool
}

func (t *Trap) Error() string {
	var sb strings.Builder
	sb.WriteString("runtime error: ")
	sb.WriteString(t.Detail)
	for _, f := range t.Frames {
		// A compiler-generated helper has no source line of its own.
		fmt.Fprintf(&sb, "\n\tat %s", f)
	}
	return sb.String()
}

// frame is one activation record. Frames live in a slice on the VM's heap, not
// on the host stack, which is what lets the interpreter loop stay flat. A
// frame's locals and operands are one window of its fiber's stack.
type frame struct {
	fn *Function
	// up holds the closure's upvalues: copied values, or *Cell.
	up []Value
	pc int
	// lbase is the fiber stack slot of local 0: the locals are a window of
	// the operand stack, directly below the frame's operands.
	lbase int
	// base is where this frame's operands start: lbase + fn.LocalCount.
	base int
	// ret is where sp goes back when the frame leaves: lbase, or lbase-1
	// after CALL_CLOSURE, whose closure value sits under the arguments.
	ret int
	// promise is the Promise this frame settles when it returns or throws:
	// set on the frame of an async function, and on the root frame of a
	// fiber made by SPAWN.
	promise *Promise
	// gen is the generator this frame runs: set by GEN_RESUME while the
	// body is spliced onto the resumer's call stack (generator.go).
	gen *Gen
}

// NativeFunc is a host function callable through CALL_NATIVE. Arguments arrive
// in declaration order, the receiver first for methods. A void native's
// result is ignored; any other returns Null for null. `args` aliases the
// operand stack: it is valid only during the call, and a native must neither
// retain it nor append to it.
type NativeFunc func(m *Machine, args []Value) (Value, error)

// Machine executes a Program.
type Machine struct {
	argonBytes int // memory reserved by Argon2 jobs in flight, counted against --max-memory
	prog       *Program
	out        *bufio.Writer
	errOut     io.Writer
	rawOut     io.Writer // what out writes to, for inherited child streams
	child      childState
	cluster    clusterState
	reusePort  bool // this primary forked (a worker always shares): listeners set SO_REUSEPORT
	stack      []Value
	sp         int
	calls      []frame
	natives    []native
	globals    []Value
	// consts holds every pool constant as a Value built once at load, by
	// pool index.
	consts []Value
	// plain caches the closure of each function without upvalues, so a
	// top-level function used twice as a value is the same value (===).
	plain map[*Function]*Closure
	// shapes is the type table resolved at load, by type index.
	shapes []*Shape
	// errorClasses indexes the Error classes a trap may become, by name.
	errorClasses map[string]int
	// origins maps an Error made from a trap to that trap, so that if it
	// is never caught for good the program stops with the trap's own text.
	// The collector drops the entries of Errors it frees.
	origins map[*Object]*Trap
	heap    *Heap

	// The scheduler (fiber.go, promise.go). stack, sp and calls above are
	// the running fiber's; cur is that fiber.
	cur       *Fiber
	fibers    []*Fiber
	nextFiber int
	// micro is the FIFO microtask queue; unhandled the rejections nobody
	// handled yet.
	micro     []job
	unhandled []*Promise
	timers    timerHeap
	timerIDs  map[int]*timer
	nextTimer int
	clock     Clock
	// completions carries the results of host operations back to the
	// scheduler; pendingIO counts those outstanding (promise.go).
	completions chan func(*Machine)
	pendingIO   int
	// pendingLocal counts the pending reads whose peer is a socket of this
	// same program (net.go); quit is closed when the program ends, so a
	// network goroutine never blocks on a queue nobody drains.
	pendingLocal int
	quit         chan struct{}
	net          *netState
	db           *dbState
	ioPromises   map[*Promise]struct{}
	// steps counts instructions since the fiber was entered or last yielded;
	// budget is how many a loop may run before YIELD checks for due work.
	steps, budget int
	// host is the machine the program runs on: clock, environment and the
	// permission gate (host.go). hashIDs numbers the objects Hash.code sees.
	host    *Host
	hashIDs uint32
	// schemas caches the parsed schema of each JSON.parse<T> call site.
	schemas map[string]*jsonSchema
	// handlers are the process.on registrations, by signal; pendingSignals
	// are handlers a delivered signal has queued to run (signal.go).
	handlers       map[string][]*Closure
	pendingSignals []*Closure
	// exitHandlers and beforeExit are the process.on("exit") and
	// process.on("beforeExit") registrations; exiting is set once the exit
	// handlers started, so process.exit inside one cannot run them again
	// (exit.go).
	exitHandlers, beforeExit []*Closure
	exiting                  bool
	sigs                     chan os.Signal
	sigDone                  chan struct{}
	// interrupt and onFault are the Options of the same names.
	interrupt *atomic.Bool
	onFault   func(error, int) bool
	// dbg is the debugger driving this machine, nil in a normal run: the
	// fast loop never looks at it (see debug.go).
	dbg *Debugger
	// dev is set by `tsv dev` (hotreload.go); only the event loop reads it.
	dev bool
	// views are the interface and object shapes, in view index order.
	views []*Shape
}

// New creates a Machine. Program output goes to out; console.error goes to
// errOut.
func New(p *Program, out, errOut io.Writer) (m *Machine, err error) {
	defer recoverLoad(&err, &m)
	m = &Machine{prog: p, out: bufio.NewWriter(out), rawOut: out, errOut: errOut,
		globals: make([]Value, len(p.Globals)), plain: map[*Function]*Closure{}, heap: newHeap(),
		timerIDs: map[int]*timer{}, completions: make(chan func(*Machine), 64),
		ioPromises: map[*Promise]struct{}{}, budget: StepBudget, clock: NewRealClock(),
		host: &Host{}, schemas: map[string]*jsonSchema{}, handlers: map[string][]*Closure{}, sigDone: make(chan struct{}),
		quit: make(chan struct{}), net: newNetState(), db: newDBState()}
	// Every global starts in its temporal dead zone, like a JavaScript `let`:
	// a function can run before the declaration that initializes it.
	for i := range m.globals {
		m.globals[i] = tdz
	}
	if err := m.bindNatives(); err != nil {
		return nil, err
	}
	if err := m.loadConsts(); err != nil {
		return nil, err
	}
	m.buildShapes()
	m.findErrorClasses()
	return m, nil
}

// loadConsts builds every constant's Value once, parsing each bigint.
// Unmarshal already rejects a malformed bigint; this also covers a Program
// built in memory by the compiler.
func (m *Machine) loadConsts() error {
	m.consts = make([]Value, len(m.prog.Constants))
	return m.fillConsts(0)
}

// fillConsts builds the Values of the constants from index from on.
func (m *Machine) fillConsts(from int) error {
	for i := from; i < len(m.prog.Constants); i++ {
		c := m.prog.Constants[i]
		switch c.Kind {
		case ConstNumber:
			m.consts[i] = Num(c.Num)
		case ConstI32:
			m.consts[i] = I32(c.I32)
		case ConstI64:
			m.consts[i] = I64(c.I64)
		case ConstBigint:
			b, err := parseBigConst(c.Str)
			if err != nil {
				return fmt.Errorf("constant %d: %w", i, err)
			}
			m.consts[i] = bigConst(b)
		default:
			m.consts[i] = Str(c.Str)
		}
	}
	return nil
}

// bindNatives resolves the module's native table to host functions at load
// time, so an unknown native fails before anything runs rather than in the
// middle of execution.
func (m *Machine) bindNatives() error {
	m.natives = make([]native, len(m.prog.Natives))
	for i, ref := range m.prog.Natives {
		fn, ok := builtinNatives[ref.Name]
		if !ok {
			return fmt.Errorf("this VM does not provide the native %q required by the program", ref.Name)
		}
		if err := m.prog.checkNativeRef(ref); err != nil {
			return err
		}
		m.natives[i] = fn
	}
	return nil
}

// primitiveKinds maps the letters of nativeSig.params and result to the
// descriptor kind an image must declare for them.
var primitiveKinds = map[byte]VTKind{'n': VTNumber, 's': VTString, 'b': VTBool, 'g': VTBigint}

// checkNativeRef compares what an image declares for a native with the
// host's own description of it (nativeSigs): the argument count, whether it
// returns a value (the interpreter pushes one exactly when the host native
// does, so the verifier must believe the same) and, for the parameters and
// result the declaration types as a primitive, their kind. A program with no
// type table (built in memory without declarations) has only the argument
// count to compare.
func (p *Program) checkNativeRef(ref NativeRef) error {
	sig, ok := nativeSigs[ref.Name]
	if !ok {
		return fmt.Errorf("native %q has no host signature", ref.Name)
	}
	argc := int(ref.ArgCount)
	if argc < sig.min || (sig.max >= 0 && argc > sig.max) {
		return fmt.Errorf("native %q is declared with %d argument(s) but the host takes %s", ref.Name, argc, sig.arity())
	}
	if len(p.VTypes) == 0 {
		return nil
	}
	if (ref.Result != 0) != sig.returns {
		return fmt.Errorf("native %q is declared %s but the host native %s", ref.Name,
			map[bool]string{true: "to return a value", false: "to return nothing"}[ref.Result != 0],
			map[bool]string{true: "returns one", false: "returns nothing"}[sig.returns])
	}
	// A union or `any` may hold the primitive (a narrowed `string | null`
	// is a legal argument); any other kind cannot.
	mayBe := func(t uint32, k VTKind) bool {
		if t == 0 || int(t) >= len(p.VTypes) {
			return true // reported with the declarations
		}
		n := p.VTypes[t]
		switch n.Kind {
		case k, VTTop:
			return true
		case VTUnion:
			for _, c := range n.List {
				if int(c) < len(p.VTypes) && p.VTypes[c].Kind == k {
					return true
				}
			}
		}
		return false
	}
	for k, t := range ref.Params {
		if want, prim := primitiveKinds[sig.params[min(k, len(sig.params)-1)]]; prim && !mayBe(t, want) {
			return fmt.Errorf("native %q parameter %d is declared %s but the host takes %s", ref.Name, k+1, p.vtString(t), vtKindNames[want])
		}
	}
	if want, prim := primitiveKinds[sig.result]; prim && !mayBe(ref.Result, want) {
		return fmt.Errorf("native %q result is declared %s but the host returns %s", ref.Name, p.vtString(ref.Result), vtKindNames[want])
	}
	return nil
}

// Run loads and executes a program, flushing output even when it traps.
func Run(p *Program, out, errOut io.Writer) error {
	return RunWith(p, out, errOut, Options{})
}

// Options tunes a run. MemoryLimit is in bytes of accounted heap, 0 for none.
// Stats receives the collector's counters when the run ends, if non-nil.
type Options struct {
	MemoryLimit int
	Stats       func(GCStats)
	// Clock is the scheduler's time source: nil is the real clock. Tests
	// pass a VirtualClock. StepBudget is the YIELD budget; 0 is StepBudget.
	Clock      Clock
	StepBudget int
	// Host is what the program may touch; nil denies every permission.
	Host *Host
	// Start, when set, runs on the built machine before the program does.
	// Tests use it to inject signals (Machine.Signal) and to lower the GC
	// threshold.
	Start func(*Machine)
	// Interrupt, once set, stops the program at its next YIELD or event-loop
	// turn: Run returns ErrInterrupted. `tsv test` uses it as the wall-clock
	// backstop of a test that never yields to the scheduler.
	Interrupt *atomic.Bool
	// OnFault is offered every fault that would end the program: an uncaught
	// error in a timer callback and a rejection nobody handled, with the tag
	// of the test that started it (see "Test.tag"; 0 for none). Returning true
	// keeps the program running (the test runner attributes it to a test).
	OnFault func(error, int) bool
}

// RunWith is Run with options.
func RunWith(p *Program, out, errOut io.Writer, o Options) error {
	m, err := New(p, out, errOut)
	if err != nil {
		return err
	}
	m.configure(o)
	runErr := m.Run()
	return m.shutdown(runErr, o)
}

// configure applies the options a run starts with.
func (m *Machine) configure(o Options) {
	m.SetMemoryLimit(o.MemoryLimit)
	if o.Clock != nil {
		m.SetClock(o.Clock)
	}
	if o.StepBudget > 0 {
		m.SetStepBudget(o.StepBudget)
	}
	if o.Host != nil {
		m.host = o.Host
	}
	m.interrupt, m.onFault = o.Interrupt, o.OnFault
	if o.Start != nil {
		o.Start(m)
	}
}

// shutdown shuts a run down: signals and sockets stop, the stats are reported
// and the output is flushed even when the program trapped.
func (m *Machine) shutdown(runErr error, o Options) error {
	m.stopSignals()
	m.stopNet()
	m.stopDB()
	m.stopCluster()
	if o.Stats != nil {
		o.Stats(m.Stats())
	}
	// Output produced before a trap is real, so flush regardless.
	if ferr := m.out.Flush(); ferr != nil && runErr == nil {
		runErr = ferr
	}
	return runErr
}

// SetClock replaces the scheduler's clock; tests use a VirtualClock.
func (m *Machine) SetClock(c Clock) { m.clock = c }

// SetStepBudget sets how many instructions a fiber runs before a YIELD gives
// the others a turn. It never changes what a program prints.
func (m *Machine) SetStepBudget(n int) { m.budget = n }

// Run executes the entry function in the entry fiber, then runs the event
// loop until no fiber, timer or host operation is left.
func (m *Machine) Run() error { return m.runExit(m.runMain()) }

// runMain is Run without the exit events: the entry function, then the event
// loop, with "beforeExit" each time the loop empties (exit.go).
func (m *Machine) runMain() error {
	entry := m.prog.Functions[m.prog.Entry]
	if entry.ParamCount != 0 {
		return m.trap("entry function %q must take no parameters", entry.Name)
	}
	f := m.newFiber()
	f.entry = true
	f.stack = make([]Value, entry.LocalCount, int(entry.LocalCount)+int(entry.MaxStack))
	f.sp = int(entry.LocalCount)
	f.calls = []frame{{fn: entry, base: f.sp}}
	if err := m.run(f); err != nil {
		return err
	}
	return m.loopBeforeExit()
}

// Flush writes buffered program output; a test that drives Run itself calls it.
func (m *Machine) Flush() error { return m.out.Flush() }

// Print writes to the program's stdout. Natives use it so that buffering and
// flushing stay in one place.
func (m *Machine) Print(s string) { m.out.WriteString(s) }

// PrintErr writes to the program's stderr, flushing stdout first so the two
// streams stay in order.
func (m *Machine) PrintErr(s string) {
	m.out.Flush()
	fmt.Fprint(m.errOut, s)
}

// trap builds a Trap of kind Error with the current stack trace.
func (m *Machine) trap(format string, args ...any) error {
	return m.trapKind(KindError, format, args...)
}

// trapKind builds a Trap that becomes an instance of the Error class kind.
func (m *Machine) trapKind(kind, format string, args ...any) error {
	return &Trap{Kind: kind, Detail: fmt.Sprintf(format, args...), Frames: m.trace()}
}

// trapErr builds a Trap from a helper's error, of the kind the error names.
func (m *Machine) trapErr(err error) error {
	return m.trapKind(errorKind(err), "%v", err)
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

func (m *Machine) popNum() float64  { return asNum(m.pop()) }
func (m *Machine) popI32() int32    { return asI32(m.pop()) }
func (m *Machine) popI64() int64    { return asI64(m.pop()) }
func (m *Machine) popBool() bool    { return asBool(m.pop()) }
func (m *Machine) popStr() string   { return asStr(m.pop()) }
func (m *Machine) popBig() *big.Int { return asBig(m.pop()) }
func (m *Machine) popArr() *Array   { return asArr(m.pop()) }

// exec is the interpreter. It is deliberately **not recursive**: a call pushes
// a frame and continues the same loop, so recursion depth is bounded by
// MaxFrames rather than by the host stack. The loader validated opcodes,
// immediate widths, jump targets and every index, so the body decodes without
// bounds checks.
func (m *Machine) exec() error {
	f := &m.calls[len(m.calls)-1]
	code := f.fn.Code
	for {

		if f.pc >= len(code) {
			return m.trap("execution ran past the end of function %q", f.fn.Name)
		}

		op := Opcode(code[f.pc])
		f.pc++
		m.steps++

	dispatch:
		switch op {
		case OpHalt:
			return nil

		// BREAK exists only in the debugger's private copy of the code. The
		// case costs the normal path nothing: it is one more entry of the
		// switch's jump table, and no instruction tests a flag. The debugger
		// decides whether to stop, then hands back the instruction it
		// replaced, which runs next (spec/debug.md).
		case OpBreak:
			orig, err := m.dbg.hit(m, f)
			if err != nil {
				return err
			}
			op = orig
			goto dispatch

		case OpPop:
			m.sp--
		case OpDup:
			m.push(m.stack[m.sp-1])
		case OpSwap:
			m.stack[m.sp-1], m.stack[m.sp-2] = m.stack[m.sp-2], m.stack[m.sp-1]

		case OpPushConst:
			m.push(m.consts[u32At(code, f.pc)])
			f.pc += 4

		case OpPushTrue:
			m.push(Bool(true))
		case OpPushFalse:
			m.push(Bool(false))
		case OpPushNull:
			m.push(Null)
		case OpPushI32_0:
			m.push(I32(0))
		case OpPushI32_1:
			m.push(I32(1))

		case OpLoadLocal:
			slot := u16At(code, f.pc)
			f.pc += 2
			m.push(m.stack[f.lbase+int(slot)])
		case OpStoreLocal:
			slot := u16At(code, f.pc)
			f.pc += 2
			m.stack[f.lbase+int(slot)] = m.pop()

		// --- number: IEEE-754, so no operation here can trap ---
		case OpAddNum:
			b, a := m.popNum(), m.popNum()
			m.push(Num(a + b))
		case OpSubNum:
			b, a := m.popNum(), m.popNum()
			m.push(Num(a - b))
		case OpMulNum:
			b, a := m.popNum(), m.popNum()
			m.push(Num(a * b))
		case OpDivNum:
			// Division by zero yields +Inf, -Inf or NaN, matching JavaScript.
			b, a := m.popNum(), m.popNum()
			m.push(Num(a / b))
		case OpRemNum:
			// math.Mod is truncated with the sign of the dividend, which is
			// exactly JavaScript's %.
			b, a := m.popNum(), m.popNum()
			m.push(Num(math.Mod(a, b)))
		case OpPowNum:
			b, a := m.popNum(), m.popNum()
			m.push(Num(math.Pow(a, b)))
		case OpNegNum:
			m.push(Num(-m.popNum()))

		// --- i32: wraps on overflow, traps on division by zero ---
		case OpAddI32:
			b, a := m.popI32(), m.popI32()
			m.push(I32(a + b))
		case OpSubI32:
			b, a := m.popI32(), m.popI32()
			m.push(I32(a - b))
		case OpMulI32:
			b, a := m.popI32(), m.popI32()
			m.push(I32(a * b))
		case OpDivI32:
			b, a := m.popI32(), m.popI32()
			if b == 0 {
				return m.trapKind(KindRangeError, "integer division by zero")
			}
			if a == math.MinInt32 && b == -1 {
				m.push(I32(a)) // wraps, rather than faulting like the hardware
			} else {
				m.push(I32(a / b))
			}
		case OpRemI32:
			b, a := m.popI32(), m.popI32()
			if b == 0 {
				return m.trapKind(KindRangeError, "integer remainder by zero")
			}
			if a == math.MinInt32 && b == -1 {
				m.push(I32(0))
			} else {
				m.push(I32(a % b))
			}
		case OpNegI32:
			m.push(I32(-m.popI32()))

		// --- i64 ---
		case OpAddI64:
			b, a := m.popI64(), m.popI64()
			m.push(I64(a + b))
		case OpSubI64:
			b, a := m.popI64(), m.popI64()
			m.push(I64(a - b))
		case OpMulI64:
			b, a := m.popI64(), m.popI64()
			m.push(I64(a * b))
		case OpDivI64:
			b, a := m.popI64(), m.popI64()
			if b == 0 {
				return m.trapKind(KindRangeError, "integer division by zero")
			}
			if a == math.MinInt64 && b == -1 {
				m.push(I64(a))
			} else {
				m.push(I64(a / b))
			}
		case OpRemI64:
			b, a := m.popI64(), m.popI64()
			if b == 0 {
				return m.trapKind(KindRangeError, "integer remainder by zero")
			}
			if a == math.MinInt64 && b == -1 {
				m.push(I64(0))
			} else {
				m.push(I64(a % b))
			}
		case OpNegI64:
			m.push(I64(-m.popI64()))

		// --- bigint: exact; every result is a fresh *big.Int ---
		case OpAddBig:
			b, a := m.popBig(), m.popBig()
			if err := m.pushAlloc(Big(new(big.Int).Add(a, b))); err != nil {
				return err
			}
		case OpSubBig:
			b, a := m.popBig(), m.popBig()
			if err := m.pushAlloc(Big(new(big.Int).Sub(a, b))); err != nil {
				return err
			}
		case OpMulBig:
			b, a := m.popBig(), m.popBig()
			// The product has at most the bits of both factors.
			if err := m.bigFits(uint64(a.BitLen()) + uint64(b.BitLen())); err != nil {
				return err
			}
			if err := m.pushAlloc(Big(new(big.Int).Mul(a, b))); err != nil {
				return err
			}
		case OpDivBig, OpRemBig:
			// Quo and Rem truncate toward zero, which is JavaScript's rule.
			b, a := m.popBig(), m.popBig()
			if b.Sign() == 0 {
				return m.trapKind(KindRangeError, "bigint division by zero")
			}
			if op == OpDivBig {
				if err := m.pushAlloc(Big(new(big.Int).Quo(a, b))); err != nil {
					return err
				}
			} else {
				if err := m.pushAlloc(Big(new(big.Int).Rem(a, b))); err != nil {
					return err
				}
			}
		case OpPowBig:
			b, a := m.popBig(), m.popBig()
			if b.Sign() < 0 {
				return m.trapKind(KindRangeError, "bigint exponent must be non-negative")
			}
			if bits := uint64(a.BitLen()); bits > 1 { // 0, 1 and -1 stay small
				// bits*exp (rounded down) is below the result's size; refuse
				// before Exp, which can neither be interrupted nor stopped by
				// the memory limit once it runs.
				if !b.IsUint64() || b.Uint64() > maxBigBits/(bits-1) {
					return m.trapKind(KindRangeError, "Maximum BigInt size exceeded")
				}
				if err := m.bigFits((bits-1)*b.Uint64() + 1); err != nil {
					return err
				}
			}
			if err := m.pushAlloc(Big(new(big.Int).Exp(a, b, nil))); err != nil {
				return err
			}
		case OpNegBig:
			if err := m.pushAlloc(Big(new(big.Int).Neg(m.popBig()))); err != nil {
				return err
			}

		case OpConcatStr:
			b, a := m.popStr(), m.popStr()
			if len(a)+len(b) > maxStringUnits {
				return m.trapKind(KindRangeError, "invalid string length")
			}
			if err := m.fits(len(a) + len(b)); err != nil {
				return err
			}
			m.heap.track(len(a) + len(b))
			m.push(Str(a + b))
			if err := m.check(); err != nil {
				return err
			}

		// --- comparison ---
		case OpEqNum:
			b, a := m.popNum(), m.popNum()
			m.push(Bool(a == b))
		case OpNeNum:
			b, a := m.popNum(), m.popNum()
			m.push(Bool(a != b))
		case OpLtNum:
			b, a := m.popNum(), m.popNum()
			m.push(Bool(a < b))
		case OpLeNum:
			b, a := m.popNum(), m.popNum()
			m.push(Bool(a <= b))
		case OpGtNum:
			b, a := m.popNum(), m.popNum()
			m.push(Bool(a > b))
		case OpGeNum:
			b, a := m.popNum(), m.popNum()
			m.push(Bool(a >= b))

		case OpEqI32:
			b, a := m.popI32(), m.popI32()
			m.push(Bool(a == b))
		case OpNeI32:
			b, a := m.popI32(), m.popI32()
			m.push(Bool(a != b))
		case OpLtI32:
			b, a := m.popI32(), m.popI32()
			m.push(Bool(a < b))
		case OpLeI32:
			b, a := m.popI32(), m.popI32()
			m.push(Bool(a <= b))
		case OpGtI32:
			b, a := m.popI32(), m.popI32()
			m.push(Bool(a > b))
		case OpGeI32:
			b, a := m.popI32(), m.popI32()
			m.push(Bool(a >= b))

		case OpEqI64:
			b, a := m.popI64(), m.popI64()
			m.push(Bool(a == b))
		case OpNeI64:
			b, a := m.popI64(), m.popI64()
			m.push(Bool(a != b))
		case OpLtI64:
			b, a := m.popI64(), m.popI64()
			m.push(Bool(a < b))
		case OpLeI64:
			b, a := m.popI64(), m.popI64()
			m.push(Bool(a <= b))
		case OpGtI64:
			b, a := m.popI64(), m.popI64()
			m.push(Bool(a > b))
		case OpGeI64:
			b, a := m.popI64(), m.popI64()
			m.push(Bool(a >= b))

		case OpEqBig:
			b, a := m.popBig(), m.popBig()
			m.push(Bool(a.Cmp(b) == 0))
		case OpNeBig:
			b, a := m.popBig(), m.popBig()
			m.push(Bool(a.Cmp(b) != 0))
		case OpLtBig:
			b, a := m.popBig(), m.popBig()
			m.push(Bool(a.Cmp(b) < 0))
		case OpLeBig:
			b, a := m.popBig(), m.popBig()
			m.push(Bool(a.Cmp(b) <= 0))

		case OpEqBool:
			b, a := m.popBool(), m.popBool()
			m.push(Bool(a == b))
		case OpNeBool:
			b, a := m.popBool(), m.popBool()
			m.push(Bool(a != b))
		case OpEqStr:
			b, a := m.popStr(), m.popStr()
			m.push(Bool(a == b))
		case OpNeStr:
			b, a := m.popStr(), m.popStr()
			m.push(Bool(a != b))
		case OpLtStr:
			b, a := m.popStr(), m.popStr()
			m.push(Bool(LessUTF16(a, b)))
		case OpEqRef:
			b, a := m.pop(), m.pop()
			m.push(Bool(sameRef(a, b)))
		case OpNeRef:
			b, a := m.pop(), m.pop()
			m.push(Bool(!sameRef(a, b)))
		case OpEqNull:
			m.push(Bool(isNull(m.pop())))
		case OpNeNull:
			m.push(Bool(!isNull(m.pop())))

		case OpNot:
			m.push(Bool(!m.popBool()))

		// --- bitwise, on the integer types only ---
		case OpBitAnd:
			m.binaryInt(func(a, b int32) int32 { return a & b }, func(a, b int64) int64 { return a & b })
		case OpBitOr:
			m.binaryInt(func(a, b int32) int32 { return a | b }, func(a, b int64) int64 { return a | b })
		case OpBitXor:
			m.binaryInt(func(a, b int32) int32 { return a ^ b }, func(a, b int64) int64 { return a ^ b })
		case OpBitNot:
			switch v := m.pop(); kindOf(v) {
			case KindI32:
				m.push(I32(^asI32(v)))
			default:
				m.push(I64(^asI64(v)))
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
				return m.trapKind(KindRangeError, "cannot convert %s to i32: it is not an integer in range", FormatNumber(v))
			}
			m.push(I32(int32(v)))
		case OpNumToI64:
			v := m.popNum()
			if v != math.Trunc(v) || math.IsNaN(v) || v < math.MinInt64 || v >= 9223372036854775808.0 {
				return m.trapKind(KindRangeError, "cannot convert %s to i64: it is not an integer in range", FormatNumber(v))
			}
			m.push(I64(int64(v)))
		case OpI32ToNum:
			m.push(Num(float64(m.popI32())))
		case OpI64ToNum:
			m.push(Num(float64(m.popI64())))
		case OpI32ToI64:
			m.push(I64(int64(m.popI32())))
		case OpI64ToI32:
			v := m.popI64()
			if v < math.MinInt32 || v > math.MaxInt32 {
				return m.trapKind(KindRangeError, "cannot convert %d to i32: out of range", v)
			}
			m.push(I32(int32(v)))
		case OpToBig:
			b, err := toBig(m.pop())
			if err != nil {
				return m.trapErr(err)
			}
			if err := m.pushAlloc(Big(b)); err != nil {
				return err
			}
		case OpBigToI64:
			b := m.popBig()
			if !b.IsInt64() {
				return m.trapKind(KindRangeError, "cannot convert %sn to i64: out of range", b)
			}
			m.push(I64(b.Int64()))
		case OpToStr:
			m.push(Str(Format(m.pop())))

		// --- arrays ---
		case OpNewArray:
			f.pc++ // the repr byte: the collector scans every slot by dynamic type
			n := m.popNum()
			if n < 0 || n != math.Trunc(n) || n > math.MaxInt32 {
				return m.trapKind(KindRangeError, "invalid array length %s", FormatNumber(n))
			}
			if err := m.fits(arrayBase + slotSize*int(n)); err != nil {
				return err
			}
			if err := m.pushAlloc(Ref(&Array{Elems: make([]Value, int(n))})); err != nil {
				return err
			}
		case OpArrayLit:
			r := Repr(code[f.pc])
			n := int(u32At(code, f.pc+1))
			f.pc += 5
			var a *Array
			if r == ReprNumber {
				a = newNumArray(n)
				for i := range a.nums {
					x, ok := tryNum(m.stack[m.sp-n+i])
					if !ok {
						return m.notNum(m.stack[m.sp-n+i])
					}
					a.nums[i] = x
				}
			} else {
				a = &Array{Elems: make([]Value, n)}
				copy(a.Elems, m.stack[m.sp-n:m.sp])
			}
			m.sp -= n
			if err := m.pushAlloc(Ref(a)); err != nil {
				return err
			}
		case OpArrayGet:
			idx := m.popNum()
			a := m.popArr()
			if a.nums != nil {
				i, err := checkIndex(idx, len(a.nums), "an array")
				if err != nil {
					return m.trapErr(err)
				}
				m.push(Num(a.nums[i]))
			} else {
				i, err := checkIndex(idx, len(a.Elems), "an array")
				if err != nil {
					return m.trapErr(err)
				}
				m.push(a.Elems[i])
			}
		case OpArraySet:
			v := m.pop()
			idx := m.popNum()
			a := m.popArr()
			if a.nums != nil {
				i, err := checkIndex(idx, len(a.nums), "an array")
				if err != nil {
					return m.trapErr(err)
				}
				x, ok := tryNum(v)
				if !ok {
					return m.notNum(v)
				}
				a.nums[i] = x
			} else {
				i, err := checkIndex(idx, len(a.Elems), "an array")
				if err != nil {
					return m.trapErr(err)
				}
				a.Elems[i] = v
			}
		case OpArrayLen:
			a := m.popArr()
			if a.nums != nil {
				m.push(Num(float64(len(a.nums))))
			} else {
				m.push(Num(float64(len(a.Elems))))
			}
		case OpArrayPush:
			v := m.pop()
			a := m.popArr()
			if a.nums != nil {
				x, ok := tryNum(v)
				if !ok {
					return m.notNum(v)
				}
				a.nums = append(a.nums, x)
				m.heap.track(8)
				m.push(Num(float64(len(a.nums))))
			} else {
				a.Elems = append(a.Elems, v)
				m.heap.track(slotSize)
				m.push(Num(float64(len(a.Elems))))
			}
			if err := m.check(); err != nil {
				return err
			}

		// --- control flow ---
		case OpJump:
			target := int(u32At(code, f.pc))
			// A loop closes with a backward jump. The compiler puts a YIELD
			// in every loop, but an image may not: once the step budget is
			// spent, honour the interrupt on every backward edge (a jump, a
			// switch, a null test, a handler) too. One compare in a loop that
			// does yield, since YIELD resets the count.
			if target < f.pc && m.steps >= m.budget && m.spinning() {
				return ErrInterrupted
			}
			f.pc = target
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
				if target < f.pc && m.steps >= m.budget && m.spinning() {
					return ErrInterrupted
				}
				f.pc = target
			}
		case OpLoadUpvalue:
			m.push(f.up[u16At(code, f.pc)])
			f.pc += 2
		case OpStoreUpvalue:
			f.up[u16At(code, f.pc)] = m.pop()
			f.pc += 2
		case OpNewCell:
			slot := u16At(code, f.pc)
			f.pc += 2
			name := ""
			if int(slot) < len(f.fn.LocalNames) {
				name = f.fn.LocalNames[slot]
			}
			c := &Cell{V: tdz, name: name}
			m.heap.register(Ref(c))
			m.stack[f.lbase+int(slot)] = Ref(c)
			if err := m.check(); err != nil {
				return err
			}
		case OpLoadCell:
			c := asCell(m.pop())
			if isTDZ(c.V) {
				return m.trapKind(KindReferenceError, "cannot access %q before its declaration runs", c.name)
			}
			m.push(c.V)
		case OpStoreCell:
			c := asCell(m.pop())
			c.V = m.pop()

		case OpLoadGlobal:
			idx := u32At(code, f.pc)
			f.pc += 4
			v := m.globals[idx]
			if isTDZ(v) {
				return m.trapKind(KindReferenceError, "cannot access %q before its declaration runs", m.prog.Globals[idx])
			}
			m.push(v)
		case OpStoreGlobal:
			m.globals[u32At(code, f.pc)] = m.pop()
			f.pc += 4

		case OpJumpIfNull:
			target := int(u32At(code, f.pc))
			f.pc += 4
			if isNull(m.pop()) {
				f.pc = target
			}
		case OpJumpIfNotNull:
			target := int(u32At(code, f.pc))
			f.pc += 4
			if !isNull(m.pop()) {
				f.pc = target
			}

		case OpCall:
			idx := u32At(code, f.pc)
			argc := int(code[f.pc+4])
			f.pc += 5
			if err := m.call(m.prog.Functions[idx], argc); err != nil {
				return err
			}
			// f and code are reloaded only after the opcodes that change
			// m.calls: CALL, CALL_CLOSURE, INVOKE_VIRTUAL, INVOKE_INTERFACE
			// (call appends, which may also move the slice), RET, RET_VAL
			// (ret shrinks) and AWAIT (suspend's split shrinks). unwind,
			// enter and leave also change it, but run outside exec.
			f = &m.calls[len(m.calls)-1]
			code = f.fn.Code

		case OpMakeClosure:
			target := m.prog.Functions[u32At(code, f.pc)]
			f.pc += 4
			if err := m.pushAlloc(Ref(m.closure(f, target))); err != nil {
				return err
			}

		case OpCallClosure:
			argc := int(code[f.pc])
			f.pc++
			if err := m.callClosure(argc, f.pc-2); err != nil {
				return err
			}
			f = &m.calls[len(m.calls)-1]
			code = f.fn.Code

		// --- objects ---
		case OpNew:
			s := m.shapes[u32At(code, f.pc)]
			f.pc += 4
			if err := m.pushAlloc(Ref(&Object{Shape: s, Fields: make([]Value, len(s.Info.Fields))})); err != nil {
				return err
			}
		case OpGetField:
			typ, slot := u32At(code, f.pc), u16At(code, f.pc+4)
			f.pc += 6
			o, err := m.objectAt(m.pop(), typ, slot, false)
			if err != nil {
				return err
			}
			m.push(o.Fields[slot])
		case OpSetField:
			typ, slot := u32At(code, f.pc), u16At(code, f.pc+4)
			f.pc += 6
			v := m.pop()
			o, err := m.objectAt(m.pop(), typ, slot, false)
			if err != nil {
				return err
			}
			o.Fields[slot] = v
		case OpGetProp:
			typ, slot := u32At(code, f.pc), u16At(code, f.pc+4)
			f.pc += 6
			o, err := m.objectAt(m.pop(), typ, slot, false)
			if err != nil {
				return err
			}
			it, err := m.itab(o, typ)
			if err != nil {
				return err
			}
			m.push(o.Fields[it.props[slot]])
		case OpSetProp:
			typ, slot := u32At(code, f.pc), u16At(code, f.pc+4)
			f.pc += 6
			v := m.pop()
			o, err := m.objectAt(m.pop(), typ, slot, false)
			if err != nil {
				return err
			}
			it, err := m.itab(o, typ)
			if err != nil {
				return err
			}
			o.Fields[it.props[slot]] = v
		case OpInvokeVirtual:
			typ, slot, argc := u32At(code, f.pc), u16At(code, f.pc+4), int(code[f.pc+6])
			f.pc += 7
			o, err := m.objectAt(m.stack[m.sp-argc-1], typ, slot, true)
			if err != nil {
				return err
			}
			if int(slot) >= len(o.Shape.VTable) || o.Shape.VTable[slot] == nil {
				return m.trapKind(KindTypeError, "%s has no implementation of method %q", o.Shape.Info.Name, m.prog.Types[typ].methodName(slot))
			}
			if err := m.expectResult(f, f.pc-8, o.Shape.VTable[slot]); err != nil {
				return err
			}
			if err := m.invoke(o.Shape.VTable[slot], argc); err != nil {
				return err
			}
			f = &m.calls[len(m.calls)-1]
			code = f.fn.Code
		case OpInvokeInterface:
			typ, slot, argc := u32At(code, f.pc), u16At(code, f.pc+4), int(code[f.pc+6])
			f.pc += 7
			o, err := m.objectAt(m.stack[m.sp-argc-1], typ, slot, true)
			if err != nil {
				return err
			}
			it, err := m.itab(o, typ)
			if err != nil {
				return err
			}
			if int(slot) >= len(it.methods) {
				return m.trapKind(KindTypeError, "%s has no method at slot %d", m.prog.Types[typ].Name, slot)
			}
			if me := it.methods[slot]; me.fn != nil {
				if err = m.expectResult(f, f.pc-8, me.fn); err == nil {
					err = m.invoke(me.fn, argc)
				}
			} else {
				// A function property: the closure replaces the receiver
				// under the arguments.
				m.stack[m.sp-argc-1] = o.Fields[me.field]
				err = m.callClosure(argc, f.pc-8)
			}
			if err != nil {
				return err
			}
			f = &m.calls[len(m.calls)-1]
			code = f.fn.Code
		case OpTypeofIs:
			k := TypeofKind(code[f.pc])
			f.pc++
			m.push(Bool(typeofKind(m.pop()) == k))
		case OpSwitchI32:
			v := m.popI32()
			target := switchTarget(code, f.pc, func(key uint32) int { return cmpInt(v, int32(key)) })
			f.pc = target
		case OpSwitchStr:
			v := m.popStr()
			target := switchTarget(code, f.pc, func(key uint32) int { return cmpStr(v, m.prog.Constants[key].Str) })
			f.pc = target
		case OpIsType:
			typ := u32At(code, f.pc)
			f.pc += 4
			o, ok := tryObj(m.pop())
			m.push(Bool(ok && o.Shape.isA(int(typ))))
		case OpCast:
			typ := u32At(code, f.pc)
			f.pc += 4
			if o, ok := tryObj(m.stack[m.sp-1]); ok && !o.Shape.isA(int(typ)) {
				return m.trapKind(KindTypeError, "cannot convert an instance of %s to %s", o.Shape.Info.Name, m.prog.Types[typ].Name)
			}

		case OpCallNative:
			idx := u32At(code, f.pc)
			argc := int(code[f.pc+4])
			f.pc += 5
			if err := m.callNative(int(idx), argc); err != nil {
				return err
			}

		case OpThrow:
			v := m.pop()
			m.fillStack(v)
			return &thrown{value: v}
		case OpRethrow:
			return &thrown{value: m.pop()}
		case OpEndTry:
			// Marks the normal end of a protected region; it keeps the
			// range non-empty and the disassembly readable.

		case OpRet:
			if m.sp < f.base {
				return m.badReturn(f)
			}
			if done := m.ret(Null, false); done {
				return nil
			}
			f = &m.calls[len(m.calls)-1]
			code = f.fn.Code
		case OpRetVal:
			if m.sp <= f.base {
				return m.badReturn(f)
			}
			v := m.pop()
			if done := m.ret(v, true); done {
				return nil
			}
			f = &m.calls[len(m.calls)-1]
			code = f.fn.Code

		// --- concurrency ---
		case OpAwait:
			mode := code[f.pc]
			f.pc++
			p := asPromise(m.pop())
			p.handled = true
			// Even a settled promise gives the others a turn, as in
			// JavaScript: the code after the call that made the promise
			// runs before the code after its await.
			if err := m.suspend(p, mode); err != nil {
				return err
			}
			f = &m.calls[len(m.calls)-1]
			code = f.fn.Code
		case OpSpawn:
			argc := int(code[f.pc])
			f.pc++
			args := make([]Value, argc)
			copy(args, m.stack[m.sp-argc:m.sp])
			m.sp -= argc
			c := asClosure(m.pop())
			if int(c.Fn.ParamCount) != argc {
				return m.trapKind(KindTypeError, "%q takes %d argument(s), spawned with %d", c.Fn.Name, c.Fn.ParamCount, argc)
			}
			p := m.newPromise()
			fb := m.startFiber(c, args, p)
			m.enqueue(job{kind: jobStart, fiber: fb})
			if err := m.pushAlloc(Ref(p)); err != nil {
				return err
			}
		case OpPromiseNew:
			if err := m.pushAlloc(Ref(m.newPromise())); err != nil {
				return err
			}
		case OpPromiseResolve:
			v := m.pop()
			m.resolve(asPromise(m.pop()), v)
		case OpPromiseReject:
			e := m.pop()
			m.reject(asPromise(m.pop()), e)
		case OpYield:
			if err := m.yield(); err != nil {
				return err
			}
		case OpGenResume:
			mode := code[f.pc]
			f.pc++
			v := m.pop()
			g := asGen(m.pop())
			if err := m.genResume(g, mode, v); err != nil {
				return err
			}
			f = &m.calls[len(m.calls)-1]
			code = f.fn.Code
		case OpGenYield:
			if err := m.genYield(); err != nil {
				return err
			}
			f = &m.calls[len(m.calls)-1]
			code = f.fn.Code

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
	switch b := m.pop(); kindOf(b) {
	case KindI32:
		a := m.popI32()
		m.push(I32(f32(a, asI32(b))))
	default:
		a := m.popI64()
		m.push(I64(f64(a, asI64(b))))
	}
}

// switchTarget binary searches the jump table at pc (u32 count, count x
// (u32 key, u32 target), u32 default), whose keys the loader proved sorted;
// cmp compares the scrutinee with a key.
func switchTarget(code []byte, pc int, cmp func(key uint32) int) int {
	n := int(u32At(code, pc))
	lo, hi := 0, n
	for lo < hi {
		mid := (lo + hi) / 2
		at := pc + 4 + mid*8
		switch c := cmp(u32At(code, at)); {
		case c == 0:
			return int(u32At(code, at+4))
		case c < 0:
			hi = mid
		default:
			lo = mid + 1
		}
	}
	return int(u32At(code, pc+4+n*8))
}

func cmpInt(a, b int32) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func cmpStr(a, b string) int {
	switch {
	case a == b:
		return 0
	case LessUTF16(a, b):
		return -1
	}
	return 1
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
		return m.trapKind(KindRangeError, "call stack overflow (more than %d frames); check for runaway recursion", MaxFrames)
	}
	// Arguments were pushed left to right, so they already sit in slot order:
	// they become the first locals in place, and the rest start Null.
	lbase := m.sp - argc
	base := lbase + int(fn.LocalCount)
	if need := base + int(fn.MaxStack); need > len(m.stack) {
		m.stack = append(m.stack, make([]Value, need-len(m.stack))...)
	}
	clear(m.stack[m.sp:base])
	m.sp = base

	fr := frame{fn: fn, lbase: lbase, base: base, ret: lbase}
	if fn.Gen {
		// A generator body only runs through GEN_RESUME, which splices its
		// frame in; entered as a plain call it has no generator to yield to.
		return m.trapKind(KindTypeError, "%q is a generator body and cannot be called", fn.Name)
	}
	if fn.Async {
		// Created before the frame exists, so the creation site is the call.
		fr.promise = m.newPromise()
	}
	m.calls = append(m.calls, fr)
	if fn.Async {
		return m.check()
	}
	return nil
}

// notNum traps on a non-number bound for a compact array: only hand-written
// bytecode or a checker hole gets one there, and that must not panic the host.
func (m *Machine) notNum(v Value) error {
	return m.trapKind(KindTypeError, "cannot store %s in a number[]", typeofNames[typeofKind(v)])
}

func (m *Machine) callNative(idx, argc int) error {
	// A view of the stack, not a copy; capped so an append cannot write into
	// it. The arguments stay roots while the native runs.
	args := m.stack[m.sp-argc : m.sp : m.sp]

	// A native may grow its receiver in place (unshift); account the growth.
	before := -1
	if argc > 0 {
		if a, ok := tryArr(args[0]); ok {
			before = a.Len()
		}
	}
	n := m.natives[idx]
	result, err := n.fn(m, args)
	if err != nil {
		var exit *ExitError
		if errors.As(err, &exit) {
			return exit
		}
		t := m.trapKind(errorKind(err), "%v", err).(*Trap)
		if !isPlain(err) {
			t.Detail = m.prog.Natives[idx].Name + ": " + t.Detail
		}
		t.Code = codeOf(err)
		t.DbKind, t.DbState = dbKindOf(err)
		return t
	}
	if before >= 0 {
		a := asArr(args[0])
		if grown := a.Len() - before; grown > 0 {
			m.heap.track(a.slotBytes() * grown)
		}
	}
	m.sp -= argc
	if s, ok := tryStr(result); ok && n.returns {
		if err := m.fits(len(s)); err != nil {
			return err
		}
		m.heap.track(len(s))
	}
	if n.returns {
		return m.pushAlloc(result)
	}
	return nil
}

// spinning reports, on a backward edge, that the step budget is spent and the
// run was interrupted.
func (m *Machine) spinning() bool {
	return m.steps >= m.budget && m.interrupt != nil && m.interrupt.Load()
}

// maxBigBits bounds the size of a bigint a program can build (2 MiB); node's
// own cap is 2^30 bits, but its multiplication is not a pure-Go Karatsuba.
const maxBigBits = 1 << 24

// bigFits traps before a bigint of up to bits bits is computed when it is
// beyond the cap or the memory limit.
func (m *Machine) bigFits(bits uint64) error {
	if bits > maxBigBits {
		return m.trapKind(KindRangeError, "Maximum BigInt size exceeded")
	}
	return m.fits(int(bits/8) + 1)
}

// badReturn traps a RET or RET_VAL that finds fewer operands than its own
// frame holds: returning would shift the stack under the caller's locals.
// The verifier proves it cannot happen; this is the interpreter's own line of
// defence at the frame boundary.
func (m *Machine) badReturn(f *frame) error {
	return m.trapKind(KindError, "the operand stack of %q underflowed its frame (a corrupt or unverified image)", f.fn.Name)
}

// callClosure is CALL_CLOSURE argc: the closure sits under its arguments. at
// is the offset of the calling instruction, for expectResult.
func (m *Machine) callClosure(argc, at int) error {
	c := asClosure(m.stack[m.sp-argc-1])
	if int(c.Fn.ParamCount) != argc {
		return m.trapKind(KindTypeError, "%q takes %d argument(s), called with %d", c.Fn.Name, c.Fn.ParamCount, argc)
	}
	if err := m.expectResult(&m.calls[len(m.calls)-1], at, c.Fn); err != nil {
		return err
	}
	if err := m.call(c.Fn, argc); err != nil {
		return err
	}
	// The function value sits under its arguments; drop it on return too.
	top := &m.calls[len(m.calls)-1]
	top.ret = top.lbase - 1
	top.up = c.Up
	return nil
}

// expectResult is the frame boundary of a call whose callee is only known at
// run time (CALL_CLOSURE, INVOKE_VIRTUAL, INVOKE_INTERFACE). Verify records,
// per such instruction, whether the call site leaves a value, from the
// static type of the callee; the function actually reached may be another
// (a union the verifier checks by membership, a method overridden with
// another signature, a closure stored through `any`). Entering a callee that
// would leave a different number of values than the site counts on would
// shift the operand stack under the caller's locals, so it traps here, before
// the frame exists. A program that was never verified (compiler output run
// in memory) has no record and is trusted.
func (m *Machine) expectResult(f *frame, at int, callee *Function) error {
	e := f.fn.expect
	if e == nil {
		return nil
	}
	w := e[at]
	if w == 0 || (w == expectValue) == callee.leavesValue() {
		return nil
	}
	return m.trapKind(KindTypeError, "%q leaves %s but the call site expects %s: its signature differs from the one the call was checked against",
		callee.Name, map[bool]string{true: "a value", false: "nothing"}[callee.leavesValue()],
		map[bool]string{true: "a value", false: "nothing"}[w == expectValue])
}

// closure is MAKE_CLOSURE: it captures target's upvalues from frame f.
func (m *Machine) closure(f *frame, target *Function) *Closure {
	if len(target.Upvalues) == 0 {
		if c, ok := m.plain[target]; ok {
			return c
		}
		c := &Closure{Fn: target}
		m.plain[target] = c
		return c
	}
	up := make([]Value, len(target.Upvalues))
	for i, u := range target.Upvalues {
		if u.FromLocal {
			up[i] = m.stack[f.lbase+int(u.Index)]
		} else {
			up[i] = f.up[u.Index]
		}
	}
	return &Closure{Fn: target, Up: up}
}

// ret pops the frame and reports whether the fiber's last frame just
// returned. An async frame settles its promise and hands that promise to its
// caller instead of a value; a void return settles it with null.
func (m *Machine) ret(v Value, hasValue bool) bool {
	f := m.calls[len(m.calls)-1]
	if f.gen != nil {
		m.calls = m.calls[:len(m.calls)-1]
		m.genReturned(f, v)
		return false
	}
	// ponytail: the dropped slots are not cleared, so a string (or poisoned
	// handle) left there stays resident in Go until the slot is reused; the
	// ceiling is the fiber stack's high-water mark. Clear stack[sp:oldSp]
	// here if RSS matters.
	m.sp = f.ret // discard the callee's locals and whatever it left behind
	m.calls = m.calls[:len(m.calls)-1]
	if f.promise != nil {
		m.resolve(f.promise, v)
		if len(m.calls) == 0 {
			return true
		}
		m.push(Ref(f.promise))
		return false
	}
	if len(m.calls) == 0 {
		return true
	}
	if hasValue {
		m.push(v)
	}
	return false
}

// toBig is TO_BIG: an integer of any numeric type becomes a bigint, and a
// float must be finite and integral.
func toBig(v Value) (*big.Int, error) {
	switch kindOf(v) {
	case KindI32:
		return big.NewInt(int64(asI32(v))), nil
	case KindI64:
		return big.NewInt(asI64(v)), nil
	default:
		f := asNum(v)
		if math.IsInf(f, 0) || f != math.Trunc(f) {
			return nil, rangeError("cannot convert %s to bigint: it is not an integer", FormatNumber(f))
		}
		b, _ := new(big.Float).SetFloat64(f).Int(nil)
		return b, nil
	}
}

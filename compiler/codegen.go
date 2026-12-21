package compiler

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"sort"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Compile turns a checked file into a bytecode program.
func Compile(f *File, info *Info) (*vm.Program, error) {
	p, _, err := compile(f, info, nil)
	return p, err
}

func compile(f *File, info *Info, prior *vm.Image) (*vm.Program, *gen, error) {
	g := &gen{
		file:       f.Name,
		info:       info,
		pool:       map[poolKey]int{},
		nativePool: map[string]int{},
		prog:       &vm.Program{Entry: info.FuncIndex[ModuleName], Globals: info.Globals, Files: []string{""}},
		fileIdx:    map[int]uint32{},
		// Index 0 of the type table is the reserved "no type", so a zero type
		// index can mean absent.
		types:    []vm.TypeInfo{{Name: "<none>"}},
		typeSigs: [][]string{nil},
		typeIdx:  map[Type]int{},
	}
	g.keys = funcKeys(info)
	if prior != nil {
		g.seed(prior)
	}
	// Classes come first, bases before subclasses, so a disassembly lists
	// them in declaration order; views and shapes follow as they are used.
	for _, k := range info.Classes {
		g.typeIndex(k.typ)
	}
	// The function table follows the checker's order: the module, the
	// top-level declarations, then nested functions, literals and helpers.
	var outs []*vm.Function
	for {
		outs = make([]*vm.Function, len(info.Funcs))
		for i, fn := range info.Funcs {
			out, err := g.function(fn)
			if err != nil {
				return nil, nil, err
			}
			outs[i] = out
		}
		if !g.freshen(outs) {
			break
		}
	}
	g.prog.Functions = g.place(outs)
	g.prog.Entry = g.fnIdx(info.FuncIndex[ModuleName])
	g.metadata()
	g.finishTypes()
	g.prog.Constants = g.constants
	g.prog.Types = g.types
	g.prog.Natives = g.natives
	g.prog.Flags = vm.FlagDebugInfo
	if err := g.keepTypes(); err != nil {
		return nil, nil, err
	}
	if err := g.linkLibs(); err != nil {
		return nil, nil, err
	}
	// TSV_VERIFY=1 (or `tsv run --verify`) proves the output before anything
	// runs; the test suite sets it, so every program a test compiles is
	// verified.
	if os.Getenv("TSV_VERIFY") != "" && prior == nil { // a `tsv dev` rebuild mixes in the running image, which a restart then replaces
		if err := vm.Verify(g.prog); err != nil {
			return nil, nil, err
		}
	}
	return g.prog, g, nil
}

// poolKey deduplicates constants. The kind is part of the key so number 1 and
// i32 1 stay distinct; floats are keyed by their bit pattern so -0.0 and NaN
// behave.
type poolKey struct {
	kind vm.ConstKind
	bits uint64
	str  string
}

type gen struct {
	file       string
	info       *Info
	prog       *vm.Program
	constants  []vm.Constant
	pool       map[poolKey]int
	natives    []vm.NativeRef
	nativePool map[string]int
	types      []vm.TypeInfo
	// typeSigs holds, per type, the text of its field and method types: what
	// `tsv dev` compares to tell a layout change from a body change.
	typeSigs [][]string
	// keys, remap, claimed and prior are `tsv dev`'s seed (image.go).
	keys  []string
	remap []int
	// fresh marks the nested functions moved to a new slot; freshNext is the
	// next free one.
	fresh, vacated map[int]bool
	freshNext      int
	claimed        map[int]bool
	seedTyp        map[string]int
	prior          *vm.Image
	typeIdx        map[Type]int
	fileIdx        map[int]uint32
	// Verifier declarations (codegen_vt.go): the descriptor table and, for
	// the function being generated, its hints and declared locals.
	vtypes   []vm.VTNode
	vtIdx    map[string]uint32
	hints    []vm.Hint
	declared map[int]*symbol

	// per-function emit state
	code     []byte
	lines    []vm.Line
	lastLine int
	lastFile uint32
	stack    int
	maxStack int

	// jump fixups for the loop being generated
	loops []*loopCtx
	// locals is the frame size so far: the checker's slots plus the scratch
	// slots codegen adds for element updates and for-of.
	locals int
	// reloads re-emits an already evaluated element read, so a compound
	// element assignment evaluates its array and index once.
	reloads map[Expr]func() error
	// chains holds, per enclosing `?.` chain, the jumps taken on null.
	chains [][]int
	// synthetic suppresses the line table of a compiler-generated helper,
	// which has no source lines of its own.
	synthetic bool
	// voidFn says the function returns nothing; finallies are the enclosing
	// try statements with a finally; handlers the function's handler table.
	voidFn    bool
	finallies []*finallyCtx
	handlers  []vm.Handler

	// Debug info (the locals table). scopes are the scopes entered and not
	// yet left, started where each variable becomes live, vars the finished
	// rows of the function being generated.
	scopes  [][]*symbol
	started map[*symbol]int
	vars    []vm.LocalVar
}

// loopCtx collects the jumps that break and continue must patch once the loop
// shape is known. A switch has one too, for its breaks; a continue inside
// it belongs to the enclosing loop.
type loopCtx struct {
	breaks    []int
	continues []int
	isSwitch  bool
	// finallies is how many finally blocks enclose the loop.
	finallies int
}

// innerLoop is the nearest enclosing loop, skipping switches.
func (g *gen) innerLoop() *loopCtx {
	for i := len(g.loops) - 1; ; i-- {
		if !g.loops[i].isSwitch {
			return g.loops[i]
		}
	}
}

func (g *gen) errAt(p Pos, format string, args ...any) error {
	file := g.file
	if p.File != 0 {
		file = fileName(p.File)
	}
	return newError(file, p.Line, p.Col, format, args...)
}

// --- constant pool ---

// constNumber interns a `number`. Floats are keyed by their bit pattern so
// -0.0 and NaN do not collide with 0.0 or with each other.
func (g *gen) constNumber(v float64) (int, error) {
	return g.intern(poolKey{kind: vm.ConstNumber, bits: math.Float64bits(v)},
		vm.Constant{Kind: vm.ConstNumber, Num: v})
}

func (g *gen) constI32(v int32) (int, error) {
	return g.intern(poolKey{kind: vm.ConstI32, bits: uint64(uint32(v))},
		vm.Constant{Kind: vm.ConstI32, I32: v})
}

func (g *gen) constI64(v int64) (int, error) {
	return g.intern(poolKey{kind: vm.ConstI64, bits: uint64(v)},
		vm.Constant{Kind: vm.ConstI64, I64: v})
}

func (g *gen) constBigInt(digits string) (int, error) {
	return g.intern(poolKey{kind: vm.ConstBigint, str: digits}, vm.Constant{Kind: vm.ConstBigint, Str: digits})
}

func (g *gen) constString(v string) (int, error) {
	return g.intern(poolKey{kind: vm.ConstString, str: v}, vm.Constant{Kind: vm.ConstString, Str: v})
}

func (g *gen) intern(k poolKey, c vm.Constant) (int, error) {
	if idx, ok := g.pool[k]; ok {
		return idx, nil
	}
	idx := len(g.constants)
	if idx > math.MaxUint32 {
		return 0, fmt.Errorf("%s: constant pool overflow (more than %d constants)", g.file, math.MaxUint32)
	}
	g.constants = append(g.constants, c)
	g.pool[k] = idx
	return idx, nil
}

// --- emit helpers ---

// mark records the source line for the next instruction, skipping duplicates
// so the line table stays small.
func (g *gen) mark(p Pos) {
	file := g.fileIndex(p.File)
	if g.synthetic || p.Line == 0 || (p.Line == g.lastLine && file == g.lastFile) {
		return
	}
	g.lines = append(g.lines, vm.Line{Offset: uint32(len(g.code)), Line: uint32(p.Line), File: file, Col: uint32(p.Col)})
	g.lastLine, g.lastFile = p.Line, file
}

// fileIndex is the program's file-table index of an interned source file,
// added on first use. A prelude chunk has no file (index 0): its frames print
// `line n`, as the library has no source the user could open.
func (g *gen) fileIndex(id int) uint32 {
	if id == 0 || isPrelude(fileName(id)) {
		return 0
	}
	if idx, ok := g.fileIdx[id]; ok {
		return idx
	}
	name := fileName(id)
	idx := uint32(0)
	for i, f := range g.prog.Files {
		if i > 0 && f == name {
			idx = uint32(i)
		}
	}
	if idx == 0 {
		g.prog.Files = append(g.prog.Files, name)
		idx = uint32(len(g.prog.Files) - 1)
	}
	g.fileIdx[id] = idx
	return idx
}

// push and pop track the operand stack so maxStack is exact, which lets the VM
// preallocate each frame.
func (g *gen) push(n int) {
	g.stack += n
	if g.stack > g.maxStack {
		g.maxStack = g.stack
	}
}

func (g *gen) pop(n int) { g.stack -= n }

func (g *gen) emit(op vm.Opcode) { g.code = append(g.code, byte(op)) }

func (g *gen) emitU8(op vm.Opcode, a byte) {
	g.code = append(g.code, byte(op), a)
}

func (g *gen) emitU16(op vm.Opcode, a int) {
	g.code = append(g.code, byte(op))
	g.code = binary.LittleEndian.AppendUint16(g.code, uint16(a))
}

func (g *gen) emitU32(op vm.Opcode, a int) {
	if op == vm.OpMakeClosure {
		a = g.fnIdx(a)
	}
	g.code = append(g.code, byte(op))
	g.code = binary.LittleEndian.AppendUint32(g.code, uint32(a))
}

// emitCall writes a u32 index plus a u8 argument count, the shape every call
// opcode shares.
func (g *gen) emitCall(op vm.Opcode, index, argc int) {
	if op == vm.OpCall {
		index = g.fnIdx(index)
	}
	g.code = append(g.code, byte(op))
	g.code = binary.LittleEndian.AppendUint32(g.code, uint32(index))
	g.code = append(g.code, byte(argc))
}

// emitJump writes a placeholder target and returns the offset to patch.
func (g *gen) emitJump(op vm.Opcode) int {
	g.code = append(g.code, byte(op))
	at := len(g.code)
	g.code = binary.LittleEndian.AppendUint32(g.code, 0)
	return at
}

func (g *gen) patch(at int) { g.patchTo(at, len(g.code)) }

func (g *gen) patchTo(at, target int) {
	binary.LittleEndian.PutUint32(g.code[at:], uint32(target))
}

// --- functions ---

func (g *gen) function(fn *FuncDecl) (*vm.Function, error) {
	g.code = nil
	g.lines = nil
	g.lastLine, g.lastFile = 0, 0
	g.stack = 0
	g.maxStack = 0
	g.loops = nil
	g.chains = nil
	g.locals = g.info.LocalCount[fn]
	g.reloads = map[Expr]func() error{}
	g.synthetic = fn.Synthetic
	g.voidFn = bodyResult(fn, g.info.Sigs[g.info.FuncOf[fn]].Result) == TypeVoid
	g.finallies = nil
	g.handlers = nil
	g.scopes, g.started, g.vars = nil, map[*symbol]int{}, nil
	g.hints, g.declared = nil, map[int]*symbol{}

	g.mark(fn.Pos)
	if err := g.enterScope(fn); err != nil {
		return nil, err
	}
	if fn.ExprBody != nil {
		if err := g.exprBody(fn); err != nil {
			return nil, err
		}
	} else {
		if err := g.block(fn.Body); err != nil {
			return nil, err
		}
		// A void function may fall off the end; the checker proved a
		// non-void one cannot, so the trailing RET is only reachable for void.
		end := Pos{Line: lastLine(fn), File: fn.Pos.File}
		if fn.GenBody && fn.Body.End.Line > 0 {
			end = Pos{Line: fn.Body.End.Line, Col: fn.Body.End.Col, File: fn.Pos.File} // the closing brace, not the last yield's line
		}
		g.mark(end)
		if fn.GenBody && !g.voidFn {
			// Falling off the end of a generator whose R is null returns null.
			g.emit(vm.OpPushNull)
			g.emit(vm.OpRetVal)
		} else if g.voidFn {
			g.emit(vm.OpRet)
		} else {
			// The checker proved every path returns, so this is never
			// reached; HALT, unlike RET, leaves nothing a caller would miss.
			g.emit(vm.OpHalt)
			g.emit(vm.OpRet) // dead; keeps every function ending in a return
		}
	}

	g.closeScopes(0)
	locals := g.locals
	if locals > math.MaxUint16 {
		return nil, g.errAt(fn.NamePos, "function %q needs too many locals (%d)", fn.Name, locals)
	}

	var ups []vm.Upvalue
	for _, c := range g.info.Captures[fn] {
		ups = append(ups, vm.Upvalue{FromLocal: c.FromLocal, Index: uint16(c.Index), Cell: c.Cell(),
			Name: c.sym.Name, Type: c.sym.Type.String(), VT: g.cellOf(g.vtValue(c.sym.Type), c.Cell())})
	}
	sig := g.info.Sigs[g.info.FuncOf[fn]]
	return &vm.Function{
		Name:       fn.Name,
		ParamCount: uint16(len(fn.Params)),
		LocalCount: uint16(locals),
		MaxStack:   uint16(g.maxStack),
		Async:      fn.Async,
		Stub:       fn.Linked,
		Gen:        fn.GenBody,
		Upvalues:   ups,
		Code:       g.code,
		Handlers:   g.handlers,
		Lines:      g.lines,
		LocalNames: g.info.LocalNames[fn],
		Locals:     g.localsTable(),
		LocalTypes: g.localTypes(fn, sig, locals),
		Result:     g.vt(bodyResult(fn, sig.Result)),
		Hints:      g.hints,
	}, nil
}

// exprBody emits an arrow's expression body: its value is the return value,
// or is discarded when the arrow returns void.
func (g *gen) exprBody(fn *FuncDecl) error {
	if bodyResult(fn, g.info.Sigs[g.info.FuncOf[fn]].Result) == TypeVoid {
		if err := g.discard(fn.ExprBody); err != nil {
			return err
		}
		g.emit(vm.OpRet)
		return nil
	}
	if err := g.expr(fn.ExprBody); err != nil {
		return err
	}
	g.emit(vm.OpRetVal)
	g.pop(1)
	return nil
}

// enterScope runs when a function body, a block or a loop scope starts: it
// gives every variable that lives in a cell a fresh one (a parameter's cell
// takes the argument), then creates the scope's hoisted functions, so they
// can call each other and anything declared after them.
func (g *gen) enterScope(n Node) error {
	syms := g.info.ScopeSyms[n]
	g.scopes = append(g.scopes, syms)
	for _, sym := range syms {
		g.started[sym] = len(g.code)
		if !sym.Global {
			g.declared[sym.Slot] = sym
		}
	}
	for _, sym := range syms {
		if !sym.isCell() {
			continue
		}
		if sym.param {
			g.emitU16(vm.OpLoadLocal, sym.Slot)
			g.push(1)
		}
		g.emitU16(vm.OpNewCell, sym.Slot)
		if sym.param {
			g.store(Ref{Slot: sym.Slot, sym: sym})
		}
	}
	for _, sym := range syms {
		if sym.hoisted == nil {
			continue
		}
		g.emitU32(vm.OpMakeClosure, g.info.FuncOf[sym.hoisted])
		g.push(1)
		g.store(Ref{Slot: sym.Slot, sym: sym})
	}
	return nil
}

// closeScopes leaves every scope entered after the first depth, turning its
// variables into locals-table rows that end here. A scope entered inside an
// expression (a block expression, a match arm) is left with the statement
// around it, so its range may run a little past the arm.
//
// ponytail: ranges end at statement granularity; tighten when the debugger
// shows a variable of a finished arm.
func (g *gen) closeScopes(depth int) {
	for len(g.scopes) > depth {
		syms := g.scopes[len(g.scopes)-1]
		g.scopes = g.scopes[:len(g.scopes)-1]
		for _, sym := range syms {
			start, ok := g.started[sym]
			if !ok || sym.Global || start >= len(g.code) || isHidden(sym.Name) {
				continue
			}
			g.vars = append(g.vars, vm.LocalVar{Name: sym.Name, Type: sym.Type.String(),
				Slot: uint16(sym.Slot), Start: uint32(start), End: uint32(len(g.code))})
			delete(g.started, sym)
		}
	}
}

// localsTable is the finished locals table, ordered by where a variable starts.
func (g *gen) localsTable() []vm.LocalVar {
	sort.SliceStable(g.vars, func(i, j int) bool {
		if g.vars[i].Start != g.vars[j].Start {
			return g.vars[i].Start < g.vars[j].Start
		}
		return g.vars[i].Slot < g.vars[j].Slot
	})
	return g.vars
}

// renewCells gives each cell variable of a loop scope a fresh cell holding
// its current value, so a closure made in one iteration keeps that
// iteration's binding, as with JavaScript's `let`.
func (g *gen) renewCells(n Node) {
	for _, sym := range g.info.ScopeSyms[n] {
		if !sym.isCell() {
			continue
		}
		g.declared[sym.Slot] = sym
		ref := Ref{Slot: sym.Slot, sym: sym}
		g.load(ref)
		g.emitU16(vm.OpNewCell, sym.Slot)
		g.store(ref)
	}
}

// lastLine approximates the closing brace line, so a fall-through RET is
// attributed to the end of the function rather than to its last statement.
func lastLine(fn *FuncDecl) int {
	line := fn.Pos.Line
	if n := len(fn.Body.Stmts); n > 0 {
		line = fn.Body.Stmts[n-1].Position().Line + 1
	}
	return line
}

// --- statements ---

func (g *gen) block(b *Block) error {
	for _, s := range b.Stmts {
		if err := g.stmt(s); err != nil {
			return err
		}
	}
	return nil
}

func (g *gen) stmt(s Stmt) error {
	defer g.closeScopes(len(g.scopes))
	switch x := s.(type) {
	case *VarDecl:
		if x.Extern {
			return nil // the compiled library holds it
		}
		g.mark(x.Pos)
		if err := g.expr(x.Value); err != nil {
			return err
		}
		r := g.info.Refs[x]
		g.store(r)
		if r.sym != nil && !r.Global {
			g.started[r.sym] = len(g.code) // live once it holds its value
		}
		return nil

	case *Block:
		if err := g.enterScope(x); err != nil {
			return err
		}
		return g.block(x)

	case *FuncStmt:
		// Created when its block starts; see enterScope.
		return nil

	case *ClassStmt:
		return g.classStmt(x)

	case *InitField:
		g.mark(x.Pos)
		return g.discard(x.Assign)

	case *ExprStmt:
		if x.Lowered != nil {
			return g.stmt(x.Lowered)
		}
		g.mark(x.Pos)
		return g.discard(x.Expr)

	case *If:
		return g.ifStmt(x)
	case *While:
		return g.whileStmt(x)
	case *For:
		return g.forStmt(x)
	case *ForOf:
		if x.Lowered != nil {
			return g.stmt(x.Lowered)
		}
		return g.forOf(x)
	case *Return:
		return g.returnStmt(x)
	case *DoWhile:
		return g.doWhile(x)
	case *Throw:
		return g.throwStmt(x)
	case *Try:
		return g.tryStmt(x)

	case *Break:
		g.mark(x.Pos)
		return g.jumpOut(g.loops[len(g.loops)-1], true)

	case *Switch:
		return g.switchStmt(x)

	case *Continue:
		g.mark(x.Pos)
		return g.jumpOut(g.innerLoop(), false)

	default:
		return g.errAt(s.Position(), "internal error: cannot generate code for %T", s)
	}
}

func (g *gen) ifStmt(x *If) error {
	g.mark(x.Pos)
	if err := g.expr(x.Cond); err != nil {
		return err
	}
	toElse := g.emitJump(vm.OpJumpIfFalse)
	g.pop(1)

	if err := g.stmt(x.Then); err != nil {
		return err
	}
	if x.Else == nil {
		g.patch(toElse)
		return nil
	}

	toEnd := g.emitJump(vm.OpJump)
	g.patch(toElse)
	if err := g.stmt(x.Else); err != nil {
		return err
	}
	g.patch(toEnd)
	return nil
}

// loopTop marks the head of a loop and, in a program with async code, puts a
// YIELD there: a loop with no await would otherwise starve every timer.
//
// ponytail: every loop gets it, not only the ones without a suspension point;
// the check is a step counter, so the cost is one instruction per iteration.
func (g *gen) loopTop() int {
	top := len(g.code)
	// The library's own loops are short and must not be split by a timer.
	if g.info.UsesAsync && !g.synthetic {
		g.emit(vm.OpYield)
	}
	return top
}

func (g *gen) whileStmt(x *While) error {
	top := g.loopTop()
	g.mark(x.Pos)
	if err := g.expr(x.Cond); err != nil {
		return err
	}
	exit := g.emitJump(vm.OpJumpIfFalse)
	g.pop(1)

	loop := g.newLoop(false)
	g.loops = append(g.loops, loop)
	if err := g.stmt(x.Body); err != nil {
		return err
	}
	g.loops = g.loops[:len(g.loops)-1]

	// continue re-tests the condition.
	for _, at := range loop.continues {
		g.patchTo(at, top)
	}
	g.patchTo(g.emitJump(vm.OpJump), top)
	g.patch(exit)
	for _, at := range loop.breaks {
		g.patch(at)
	}
	return nil
}

func (g *gen) forStmt(x *For) error {
	if err := g.enterScope(x); err != nil {
		return err
	}
	if x.Init != nil {
		if err := g.stmt(x.Init); err != nil {
			return err
		}
	}

	top := g.loopTop()
	exit := -1
	if x.Cond != nil {
		g.mark(x.Cond.Position())
		if err := g.expr(x.Cond); err != nil {
			return err
		}
		exit = g.emitJump(vm.OpJumpIfFalse)
		g.pop(1)
	}

	loop := g.newLoop(false)
	g.loops = append(g.loops, loop)
	if err := g.stmt(x.Body); err != nil {
		return err
	}
	g.loops = g.loops[:len(g.loops)-1]

	// continue jumps to the post expression, not to the condition.
	postAt := len(g.code)
	for _, at := range loop.continues {
		g.patchTo(at, postAt)
	}
	g.renewCells(x)
	if x.Post != nil {
		g.mark(x.Post.Position())
		if err := g.discard(x.Post); err != nil {
			return err
		}
	}
	g.patchTo(g.emitJump(vm.OpJump), top)

	if exit >= 0 {
		g.patch(exit)
	}
	for _, at := range loop.breaks {
		g.patch(at)
	}
	return nil
}

// temp allocates a scratch local slot.
//
// ponytail: scratch slots are never reused, so each element update costs
// up to three slots. Reuse them per statement if frames grow too large.
func (g *gen) temp() int {
	g.locals++
	return g.locals - 1
}

// forOf walks the array by index, re-reading the length every iteration, so
// a body that shrinks the array stops the loop instead of trapping.
func (g *gen) forOf(x *ForOf) error {
	g.mark(x.Pos)
	if err := g.expr(x.Iter); err != nil {
		return err
	}
	arr, idx := Ref{Slot: g.temp()}, Ref{Slot: g.temp()}
	g.store(arr)
	if err := g.pushNumber(0); err != nil {
		return err
	}
	g.store(idx)

	top := g.loopTop()
	g.load(idx)
	g.load(arr)
	g.emit(vm.OpArrayLen)
	g.emit(vm.OpLtNum)
	g.pop(1)
	exit := g.emitJump(vm.OpJumpIfFalse)
	g.pop(1)
	g.load(arr)
	g.load(idx)
	g.emit(vm.OpArrayGet)
	g.pop(1)
	if err := g.enterScope(x); err != nil {
		return err
	}
	g.store(g.info.Refs[x])

	loop := g.newLoop(false)
	g.loops = append(g.loops, loop)
	if err := g.stmt(x.Body); err != nil {
		return err
	}
	g.loops = g.loops[:len(g.loops)-1]

	for _, at := range loop.continues {
		g.patch(at)
	}
	g.load(idx)
	if err := g.pushNumber(1); err != nil {
		return err
	}
	g.emit(vm.OpAddNum)
	g.pop(1)
	g.store(idx)
	g.patchTo(g.emitJump(vm.OpJump), top)
	g.patch(exit)
	for _, at := range loop.breaks {
		g.patch(at)
	}
	return nil
}

// classID is the number the runtime knows a class by (its type table index).
// In a library the index is only the library's: it is written as a NaN with
// the payload vm.LibClassID, and Program.Link rewrites it to the linked one.
func (g *gen) classID(t Type) float64 {
	if g.info.Open {
		return vm.LibClassMark(uint32(g.typeIndex(t)))
	}
	return float64(g.typeIndex(t))
}

func (g *gen) pushNumber(v float64) error {
	idx, err := g.constNumber(v)
	if err != nil {
		return err
	}
	g.emitU32(vm.OpPushConst, idx)
	g.push(1)
	return nil
}

func (g *gen) returnStmt(x *Return) error {
	g.mark(x.Pos)
	if x.Value != nil {
		if err := g.expr(x.Value); err != nil {
			return err
		}
	} else if !g.voidFn {
		g.emit(vm.OpPushNull) // a bare `return` in a generator whose R is null
		g.push(1)
	}
	return g.returnOut()
}

// discard evaluates an expression used as a statement, dropping any value it
// leaves on the stack.
func (g *gen) discard(e Expr) error {
	// An assignment or update statement does not need its own value, so skip
	// the reload that makes it usable as an expression. This matters: `i++`
	// is the post expression of most for loops.
	switch x := e.(type) {
	case *Assign:
		return g.assign(x, false)
	case *Update:
		return g.update(x, false)
	}
	if err := g.expr(e); err != nil {
		return err
	}
	if g.info.Types[e] != TypeVoid {
		g.emit(vm.OpPop)
		g.pop(1)
	}
	return nil
}

// --- expressions ---

// expr emits e. A receiver of `?.` is then tested: on null the rest of the
// chain is skipped, leaving that null as the chain's value.
func (g *gen) expr(e Expr) error {
	if err := g.value(e); err != nil {
		return err
	}
	if g.info.OptTests[e] {
		g.emit(vm.OpDup)
		g.push(1)
		top := len(g.chains) - 1
		g.chains[top] = append(g.chains[top], g.emitJump(vm.OpJumpIfNull))
		g.pop(1)
	}
	return nil
}

func (g *gen) value(e Expr) error {
	if reload, ok := g.reloads[e]; ok {
		return reload()
	}
	if d, ok := g.info.Desugar[e]; ok {
		return g.value(d)
	}
	if l, ok := g.info.Lowered[e]; ok {
		return g.lowered(e, l)
	}
	switch x := e.(type) {
	case *NumberLit:
		idx, err := g.constNumber(x.Value)
		if err != nil {
			return err
		}
		g.emitU32(vm.OpPushConst, idx)
		g.push(1)
		return nil

	case *StringLit:
		idx, err := g.constString(x.Value)
		if err != nil {
			return err
		}
		g.emitU32(vm.OpPushConst, idx)
		g.push(1)
		return nil

	case *BoolLit:
		if x.Value {
			g.emit(vm.OpPushTrue)
		} else {
			g.emit(vm.OpPushFalse)
		}
		g.push(1)
		return nil

	case *NullLit:
		g.emit(vm.OpPushNull)
		g.push(1)
		return nil

	case *BigIntLit:
		idx, err := g.constBigInt(x.Value)
		if err != nil {
			return err
		}
		g.emitU32(vm.OpPushConst, idx)
		g.push(1)
		return nil

	case *TemplateLit:
		return g.template(x)

	case *Checked:
		return g.value(x.Inner)

	case *YieldExpr:
		if err := g.expr(x.Value); err != nil {
			return err
		}
		g.mark(x.Pos)
		g.hint(g.vtValue(g.info.Types[x]))
		g.emit(vm.OpGenYield)
		return nil

	case *AwaitExpr:
		if err := g.expr(x.Operand); err != nil {
			return err
		}
		g.mark(x.Pos)
		g.emitU8(vm.OpAwait, vm.AwaitValue)
		if g.info.Types[x] == TypeVoid {
			g.emit(vm.OpPop)
			g.pop(1)
		}
		return nil

	case *ArrayLit:
		return g.arrayLit(x)

	case *TypeIdx:
		return g.pushNumber(g.classID(x.T))

	case *ClassRef:
		idx, err := g.constNumber(g.classID(x.Class.typ))
		if err != nil {
			return err
		}
		g.emitU32(vm.OpPushConst, idx)
		g.push(1)
		g.emitCall(vm.OpCall, x.Handle, 1)
		return nil

	case *Index:
		if err := g.expr(x.Object); err != nil {
			return err
		}
		if err := g.expr(x.Index); err != nil {
			return err
		}
		g.emit(vm.OpArrayGet)
		g.pop(1)
		return nil

	case *Cond:
		return g.conditional(x)

	case *Update:
		return g.update(x, true)

	case *Ident:
		if idx, isFunc := g.info.FuncValues[x]; isFunc {
			g.emitU32(vm.OpMakeClosure, idx)
			g.push(1)
			return nil
		}
		g.load(g.info.Refs[x])
		return nil

	case *FuncLit:
		self := g.info.SelfRefs[x]
		if self.isCell() {
			g.declared[self.Slot] = self
			g.emitU16(vm.OpNewCell, self.Slot)
		}
		g.emitU32(vm.OpMakeClosure, g.info.FuncValues[x])
		g.push(1)
		if self.isCell() {
			g.emit(vm.OpDup)
			g.push(1)
			g.store(Ref{Slot: self.Slot, sym: self})
		}
		return nil

	case *OptChain:
		return g.optChain(x)

	case *Unary:
		return g.unary(x)
	case *Binary:
		return g.binary(x)
	case *Assign:
		return g.assign(x, true)
	case *Call:
		return g.call(x)
	case *Member:
		return g.member(x)
	case *ThisExpr:
		g.load(g.info.Refs[x])
		return nil
	case *SuperExpr:
		g.load(g.info.Refs[x])
		return nil
	case *NewExpr:
		return g.newExpr(x)
	case *ObjectLit:
		return g.objectLit(x)
	case *BlockExpr:
		return g.blockExpr(x)
	case *Match:
		return g.match(x)
	case *AsExpr:
		if err := g.expr(x.Expr); err != nil {
			return err
		}
		if t, ok := g.info.Casts[x]; ok {
			g.emitU32(vm.OpCast, g.typeIndex(t))
		}
		return nil

	default:
		return g.errAt(e.Position(), "internal error: cannot generate code for %T", e)
	}
}

// template concatenates the chunks left to right, skipping empty text, so
// `${x}` alone compiles to x followed by TO_STR.
func (g *gen) template(x *TemplateLit) error {
	pieces := 0
	appendPiece := func() {
		if pieces > 0 {
			g.emit(vm.OpConcatStr)
			g.pop(1)
		}
		pieces++
	}
	pushText := func(s string) error {
		idx, err := g.constString(s)
		if err != nil {
			return err
		}
		g.emitU32(vm.OpPushConst, idx)
		g.push(1)
		appendPiece()
		return nil
	}
	for i, q := range x.Quasis {
		if q != "" {
			if err := pushText(q); err != nil {
				return err
			}
		}
		if i == len(x.Exprs) {
			break
		}
		e := x.Exprs[i]
		if call, ok := g.info.ToStrings[e]; ok {
			if err := g.expr(call); err != nil {
				return err
			}
		} else {
			if err := g.expr(e); err != nil {
				return err
			}
			if g.info.Types[e] != TypeString {
				g.emit(vm.OpToStr)
			}
		}
		appendPiece()
	}
	if pieces == 0 {
		return pushText("")
	}
	return nil
}

// optChain emits a `?.` chain. Every null test in it jumps to the end with
// the null on the stack, which is the chain's value; a void chain drops it.
func (g *gen) optChain(x *OptChain) error {
	g.chains = append(g.chains, nil)
	if err := g.expr(x.Inner); err != nil {
		return err
	}
	exits := g.chains[len(g.chains)-1]
	g.chains = g.chains[:len(g.chains)-1]
	if g.info.Types[x.Inner] != TypeVoid {
		for _, at := range exits {
			g.patch(at)
		}
		return nil
	}
	end := g.emitJump(vm.OpJump)
	for _, at := range exits {
		g.patch(at)
	}
	g.emit(vm.OpPop)
	g.patch(end)
	return nil
}

// lowered emits a library call, property or constant the checker resolved.
func (g *gen) lowered(e Expr, l *Lowering) error {
	if l.IsConst {
		return g.pushNumber(l.Const)
	}
	if l.Lit != TypeInvalid {
		return g.pushLiteral(l.Lit)
	}
	for _, op := range l.Operands {
		if err := g.expr(op); err != nil {
			return err
		}
	}
	n := len(l.Operands)
	if l.Schema != TypeInvalid {
		desc, err := g.schemaText(l.Schema, l.Rows, l.Write)
		if err != nil {
			return err
		}
		idx, err := g.constString(desc)
		if err != nil {
			return err
		}
		g.emitU32(vm.OpPushConst, idx)
		g.push(1)
		n++
	}
	switch {
	case l.IsCall:
		g.emitCall(vm.OpCall, l.Func, n)
	case l.Native != "":
		params := make([]uint32, 0, n)
		for _, op := range l.Operands {
			params = append(params, g.vtValue(g.info.Types[op]))
		}
		if l.Schema != TypeInvalid {
			params = append(params, g.vtValue(TypeString))
		}
		result := g.vt(g.info.Types[e])
		if len(l.Ops) > 0 {
			result = g.vtTop() // the ops that follow convert what the native returns
		}
		g.emitCall(vm.OpCallNative, g.nativeIndex(l.Native, n, l.Async, params, result), n)
	case l.Await:
		g.emitU8(vm.OpAwait, vm.AwaitSettle)
	case l.Resume:
		g.emitU8(vm.OpGenResume, l.ResumeMode)
	}
	if l.CastTo != TypeInvalid && l.CastTo != 0 {
		g.emitU32(vm.OpCast, g.typeIndex(l.CastTo))
	}
	for _, op := range l.Ops {
		if op == vm.OpPromiseNew {
			g.hint(g.vtValue(g.info.Types[e]))
		}
		g.emit(op)
	}
	g.pop(n)
	if g.info.Types[e] != TypeVoid {
		g.push(1)
	}
	return nil
}

// repr tells the future GC whether array slots hold pointers. A union
// mixing values and pointers is a pointer slot.
//
// ponytail: a `number | string` slot holds a float64 in a pointer slot;
// the stage-11 collector must check the dynamic type of such a slot, or the
// union gets a boxed representation then.
func repr(elem Type) byte {
	if elem.every(func(p Type) bool {
		switch widen(p) {
		case TypeNumber, TypeI32, TypeI64, TypeBool:
			return true
		}
		return false
	}) && !elem.IsNullable() {
		return byte(vm.ReprValue)
	}
	return byte(vm.ReprPtr)
}

// arrayRepr is repr for array literals, plus ReprNumber for number-only
// elements, which the VM stores unboxed. Class fields never use it. `never`
// has no parts, so every would hold vacuously; a never[] (an inference
// placeholder, e.g. a generic instantiated at never) stays boxed.
func arrayRepr(elem Type) byte {
	if !elem.IsNullable() && len(elem.parts()) > 0 && elem.every(func(p Type) bool { return widen(p) == TypeNumber }) {
		return byte(vm.ReprNumber)
	}
	return repr(elem)
}

func (g *gen) arrayLit(x *ArrayLit) error {
	for _, el := range x.Elems {
		if err := g.expr(el); err != nil {
			return err
		}
	}
	elem := g.info.Types[x]
	if elem.IsTuple() {
		elem = UnionOf(elem.TupleElems())
	} else {
		elem = elem.Elem()
	}
	g.hint(g.vtValue(g.info.Types[x]))
	g.code = append(g.code, byte(vm.OpArrayLit), arrayRepr(elem))
	g.code = binary.LittleEndian.AppendUint32(g.code, uint32(len(x.Elems)))
	g.pop(len(x.Elems))
	g.push(1)
	return nil
}

func (g *gen) conditional(x *Cond) error {
	if err := g.expr(x.Cond); err != nil {
		return err
	}
	toElse := g.emitJump(vm.OpJumpIfFalse)
	g.pop(1)
	if err := g.expr(x.Then); err != nil {
		return err
	}
	toEnd := g.emitJump(vm.OpJump)
	g.pop(1) // only one branch's value is ever on the stack
	g.patch(toElse)
	if err := g.expr(x.Else); err != nil {
		return err
	}
	g.patch(toEnd)
	return nil
}

func (g *gen) unary(x *Unary) error {
	if err := g.expr(x.Operand); err != nil {
		return err
	}
	t := g.info.Types[x.Operand]
	switch x.Op {
	case PuncBang:
		g.emit(vm.OpNot)
	case PuncTilde:
		g.emit(vm.OpBitNot)
	case PuncPlus:
		// Unary plus is the identity on every numeric type.
	case PuncMinus:
		op, ok := negateOp(t)
		if !ok {
			return g.errAt(x.Pos, "internal error: no negate opcode for %s", t)
		}
		g.emit(op)
	default:
		return g.errAt(x.Pos, "internal error: unknown unary operator %s", x.Op)
	}
	return nil
}

func negateOp(t Type) (vm.Opcode, bool) {
	switch t {
	case TypeNumber:
		return vm.OpNegNum, true
	case TypeI32:
		return vm.OpNegI32, true
	case TypeI64:
		return vm.OpNegI64, true
	case TypeBigInt:
		return vm.OpNegBig, true
	}
	return 0, false
}

func (g *gen) binary(x *Binary) error {
	// && and || short-circuit, so they cannot evaluate both sides first.
	if x.Op == PuncAnd || x.Op == PuncOr {
		return g.logical(x)
	}
	if x.Op == PuncNullish {
		return g.nullish(x)
	}
	if tt, ok := g.info.TypeOfs[x]; ok {
		if err := g.expr(tt.Operand); err != nil {
			return err
		}
		g.emitU8(vm.OpTypeofIs, byte(tt.Kind))
		if x.Op == PuncStrictNe {
			g.emit(vm.OpNot)
		}
		return nil
	}
	if x.Op == KwInstanceof {
		if err := g.expr(x.Left); err != nil {
			return err
		}
		g.emitU32(vm.OpIsType, g.typeIndex(g.info.InstanceOf[x]))
		return nil
	}

	// Comparing against `null` is one instruction taking one operand, because
	// it is the most frequent test in a language with no `undefined`. The
	// literal side is not evaluated: EQ_NULL inspects the other one.
	if op, side, ok := nullComparison(x, g.info); ok {
		if err := g.expr(side); err != nil {
			return err
		}
		g.emit(op)
		return nil
	}

	if err := g.expr(x.Left); err != nil {
		return err
	}
	if err := g.expr(x.Right); err != nil {
		return err
	}

	return g.operator(x.Pos, x.Op, g.info.Types[x.Left])
}

// operator emits a binary operator on two operands of type t.
func (g *gen) operator(p Pos, op TokenKind, t Type) error {
	ops, ok := typedOps(op, t)
	if !ok {
		return g.errAt(p, "internal error: no opcode for '%s' on %s", op, t)
	}
	for _, o := range ops {
		g.emit(o)
	}
	g.pop(1) // two operands in, one result out
	return nil
}

// nullComparison recognizes `x === null` and `null === x` in either order,
// returning the opcode and the operand that still has to be evaluated.
func nullComparison(x *Binary, info *Info) (vm.Opcode, Expr, bool) {
	if x.Op != PuncStrictEq && x.Op != PuncStrictNe {
		return 0, nil, false
	}
	op := vm.OpEqNull
	if x.Op == PuncStrictNe {
		op = vm.OpNeNull
	}

	_, leftIsNull := x.Left.(*NullLit)
	_, rightIsNull := x.Right.(*NullLit)
	switch {
	case rightIsNull:
		return op, x.Left, true
	case leftIsNull:
		return op, x.Right, true
	}
	return 0, nil, false
}

// logical emits short-circuit evaluation. The result is whichever side was
// evaluated last, which is correct because both sides are bool.
func (g *gen) logical(x *Binary) error {
	if err := g.expr(x.Left); err != nil {
		return err
	}

	// Duplicating the value would need a DUP opcode; instead the jump consumes
	// the condition and the short-circuit path pushes the known answer.
	var skip int
	if x.Op == PuncAnd {
		skip = g.emitJump(vm.OpJumpIfFalse)
	} else {
		skip = g.emitJump(vm.OpJumpIfTrue)
	}
	g.pop(1)

	if err := g.expr(x.Right); err != nil {
		return err
	}
	toEnd := g.emitJump(vm.OpJump)

	g.patch(skip)
	if x.Op == PuncAnd {
		g.emit(vm.OpPushFalse)
	} else {
		g.emit(vm.OpPushTrue)
	}
	g.patch(toEnd)
	return nil
}

// nullish emits `a ?? b`: keep a unless it is null, in which case drop it and
// evaluate b. JUMP_IF_NOT_NULL consumes its operand, hence the DUP.
func (g *gen) nullish(x *Binary) error {
	if err := g.expr(x.Left); err != nil {
		return err
	}
	g.emit(vm.OpDup)
	g.push(1)
	keep := g.emitJump(vm.OpJumpIfNotNull)
	g.pop(1)
	g.emit(vm.OpPop)
	g.pop(1)
	if err := g.expr(x.Right); err != nil {
		return err
	}
	g.patch(keep)
	return nil
}

// assign emits an assignment, leaving its value on the stack when keep is
// set. A compound element assignment evaluates the array and the index once:
// they stay on the stack under the new value, and the read of the old
// element is a reload of them (see once).
func (g *gen) assign(x *Assign, keep bool) error {
	value := x.Value
	if x.Combined != nil {
		value = x.Combined
	}
	if m, isProp := x.Target.(*Member); isProp {
		return g.assignMember(x, m, keep)
	}
	ix, isElem := x.Target.(*Index)
	if !isElem {
		if err := g.expr(value); err != nil {
			return err
		}
		ref := g.info.Refs[x.Target]
		g.store(ref)
		if keep {
			g.load(ref)
		}
		return nil
	}
	if x.Combined == nil {
		if err := g.expr(ix.Object); err != nil {
			return err
		}
		if err := g.expr(ix.Index); err != nil {
			return err
		}
	} else {
		reload, err := g.element(ix)
		if err != nil {
			return err
		}
		g.reloads[ix] = func() error {
			reload()
			g.getElement(ix)
			return nil
		}
		defer delete(g.reloads, ix)
	}
	if err := g.expr(value); err != nil {
		return err
	}
	return g.setElement(ix, keep)
}

// getElement emits the read of `obj idx` on the stack: ARRAY_GET, or the
// native for a Uint8Array.
func (g *gen) getElement(ix *Index) {
	if isBytes(g.info.Types[ix.Object]) {
		g.emitCall(vm.OpCallNative, g.nativeIndex("Bytes.get", 2, false, []uint32{g.vtValue(g.info.Types[ix.Object]), g.vtValue(TypeNumber)}, g.vtValue(TypeNumber)), 2)
	} else {
		g.emit(vm.OpArrayGet)
	}
	g.pop(1)
}

// setElement emits the store of `obj idx v` on the stack (ARRAY_SET, or the
// native for a Uint8Array), keeping a copy of v in a scratch slot when the
// expression's value is needed.
func (g *gen) setElement(ix *Index, keep bool) error {
	var saved Ref
	if keep {
		saved = Ref{Slot: g.temp()}
		g.emit(vm.OpDup)
		g.push(1)
		g.store(saved)
	}
	if isBytes(g.info.Types[ix.Object]) {
		g.emitCall(vm.OpCallNative, g.nativeIndex("Bytes.set", 3, false, []uint32{g.vtValue(g.info.Types[ix.Object]), g.vtValue(TypeNumber), g.vtValue(TypeNumber)}, 0), 3)
	} else {
		g.emit(vm.OpArraySet)
	}
	g.pop(3)
	if keep {
		g.load(saved)
	}
	return nil
}

// element evaluates an element target's array and index once and returns a
// function that pushes both again. Callers reload right away, before
// evaluating anything else, so a variable or literal is simply re-read when
// the index cannot run code that reassigns it; anything else is kept in a
// scratch slot.
func (g *gen) element(ix *Index) (func(), error) {
	reloadArr, err := g.once(ix.Object, isPure(g.info, ix.Index))
	if err != nil {
		return nil, err
	}
	reloadIdx, err := g.once(ix.Index, true)
	if err != nil {
		return nil, err
	}
	return func() { reloadArr(); reloadIdx() }, nil
}

func (g *gen) once(e Expr, rereadable bool) (func(), error) {
	if err := g.expr(e); err != nil {
		return nil, err
	}
	if rereadable && isPure(g.info, e) {
		switch x := e.(type) {
		case *Ident:
			ref := g.info.Refs[x]
			return func() { g.load(ref) }, nil
		case *NumberLit:
			return func() { _ = g.pushNumber(x.Value) }, nil
		}
	}
	tmp := Ref{Slot: g.temp()}
	g.emit(vm.OpDup)
	g.push(1)
	g.store(tmp)
	return func() { g.load(tmp) }, nil
}

// isPure reports a variable read or a number literal: evaluating it runs no
// code and re-reading it gives the same value.
func isPure(info *Info, e Expr) bool {
	switch x := e.(type) {
	case *NumberLit:
		return true
	case *Ident:
		_, isLibConst := info.Lowered[x]
		return !isLibConst
	}
	return false
}

// update emits `++x`, `x--` and the element forms: read, add or subtract
// one of the operand's own type, write back. keep leaves the old (postfix)
// or new (prefix) value on the stack.
func (g *gen) update(x *Update, keep bool) error {
	t := g.info.Types[x]
	op := PuncPlus
	if x.Op == PuncMinusMinus {
		op = PuncMinus
	}
	step := func() error {
		switch t {
		case TypeI32:
			g.emit(vm.OpPushI32_1)
			g.push(1)
		case TypeI64:
			idx, err := g.constI64(1)
			if err != nil {
				return err
			}
			g.emitU32(vm.OpPushConst, idx)
			g.push(1)
		default:
			if err := g.pushNumber(1); err != nil {
				return err
			}
		}
		return g.operator(x.Pos, op, t)
	}

	if id, isVar := x.Target.(*Ident); isVar {
		ref := g.info.Refs[id]
		g.load(ref)
		if keep && !x.Prefix {
			g.emit(vm.OpDup)
			g.push(1)
		}
		if err := step(); err != nil {
			return err
		}
		if keep && x.Prefix {
			g.emit(vm.OpDup)
			g.push(1)
		}
		g.store(ref)
		return nil
	}

	if m, isProp := x.Target.(*Member); isProp {
		return g.updateMember(x, m, keep, step)
	}
	target := x.Target.(*Index)
	reload, err := g.element(target)
	if err != nil {
		return err
	}
	reload()
	g.getElement(target)
	if !keep || x.Prefix {
		if err := step(); err != nil {
			return err
		}
		return g.setElement(target, keep)
	}
	// Postfix: the expression's value is the old element.
	old := Ref{Slot: g.temp()}
	g.emit(vm.OpDup)
	g.push(1)
	g.store(old)
	if err := step(); err != nil {
		return err
	}
	if err := g.setElement(target, false); err != nil {
		return err
	}
	g.load(old)
	return nil
}

// load and store address a variable wherever the checker placed it: a
// global, a local or an upvalue, the last two possibly through a cell.
func (g *gen) load(r Ref) {
	g.slot(r, false)
	if r.Cell() {
		g.emit(vm.OpLoadCell)
	}
}

// store pops the value on top of the stack into r.
func (g *gen) store(r Ref) {
	if r.Cell() {
		g.slot(r, false)
		g.emit(vm.OpStoreCell)
		g.pop(2)
		return
	}
	g.slot(r, true)
}

// slot emits the load or store of r's slot itself (the cell, for a cell).
func (g *gen) slot(r Ref, store bool) {
	switch {
	case r.Global && store:
		g.emitU32(vm.OpStoreGlobal, r.Slot)
	case r.Global:
		g.emitU32(vm.OpLoadGlobal, r.Slot)
	case r.Upvalue && store:
		g.emitU16(vm.OpStoreUpvalue, r.Slot)
	case r.Upvalue:
		g.emitU16(vm.OpLoadUpvalue, r.Slot)
	case store:
		g.emitU16(vm.OpStoreLocal, r.Slot)
	default:
		g.emitU16(vm.OpLoadLocal, r.Slot)
	}
	if store {
		g.pop(1)
	} else {
		g.push(1)
	}
}

// call emits a call of a top-level function by name (CALL) or of a function
// value (CALL_CLOSURE); library calls are lowered (see lowered).
func (g *gen) call(x *Call) error {
	if done, err := g.methodCall(x); done || err != nil {
		return err
	}
	callee, isName := x.Callee.(*Ident)
	if _, isVar := g.info.Refs[x.Callee]; !isName || isVar {
		return g.closureCall(x)
	}
	if err := g.args(x.Args); err != nil {
		return err
	}
	idx, ok := g.info.Called[x]
	if !ok {
		return g.errAt(callee.Pos, "internal error: unresolved function %q", callee.Name)
	}
	g.emitCall(vm.OpCall, idx, len(x.Args))
	g.pop(len(x.Args))
	if g.info.Sigs[idx].Result != TypeVoid {
		g.push(1)
	}
	return nil
}

func (g *gen) closureCall(x *Call) error {
	if err := g.expr(x.Callee); err != nil {
		return err
	}
	if err := g.args(x.Args); err != nil {
		return err
	}
	g.emitU8(vm.OpCallClosure, byte(len(x.Args)))
	g.pop(len(x.Args) + 1)
	if g.info.Types[x] != TypeVoid {
		g.push(1)
	}
	return nil
}

// nativeIndex interns a native reference, keyed by name and arity because a
// variadic builtin like console.log is a distinct entry per call shape.
func (g *gen) nativeIndex(name string, argc int, async bool, params []uint32, result uint32) int {
	key := nativeKey(name, argc, params, result)
	if idx, ok := g.nativePool[key]; ok {
		return idx
	}
	idx := len(g.natives)
	g.natives = append(g.natives, vm.NativeRef{Name: name, ArgCount: uint8(argc), IsAsync: async, Params: params, Result: result})
	g.nativePool[key] = idx
	return idx
}

// typedOps picks the typed opcodes for an operator and operand type. Because
// the bytecode is typed, this is the one place where a static type decides
// which instruction runs; the VM then never inspects a type. Orderings the
// bytecode lacks are synthesized: `a > b` is `b < a` by SWAP, and `a >= b`
// on strings is `!(a < b)`, exact because strings have no NaN.
func typedOps(op TokenKind, t Type) ([]vm.Opcode, bool) {
	if t.NonNull().isRef() {
		t = typeArray
	}
	ops, ok := opTable[opKey{op, widen(t)}]
	return ops, ok
}

type opKey struct {
	op TokenKind
	t  Type
}

func one(op vm.Opcode) []vm.Opcode { return []vm.Opcode{op} }

var opTable = map[opKey][]vm.Opcode{
	{PuncPlus, TypeNumber}: one(vm.OpAddNum), {PuncMinus, TypeNumber}: one(vm.OpSubNum),
	{PuncStar, TypeNumber}: one(vm.OpMulNum), {PuncSlash, TypeNumber}: one(vm.OpDivNum),
	{PuncPercent, TypeNumber}: one(vm.OpRemNum), {PuncStarStar, TypeNumber}: one(vm.OpPowNum),
	{PuncStrictEq, TypeNumber}: one(vm.OpEqNum), {PuncStrictNe, TypeNumber}: one(vm.OpNeNum),
	{PuncLt, TypeNumber}: one(vm.OpLtNum), {PuncLe, TypeNumber}: one(vm.OpLeNum),
	{PuncGt, TypeNumber}: one(vm.OpGtNum), {PuncGe, TypeNumber}: one(vm.OpGeNum),

	{PuncPlus, TypeI32}: one(vm.OpAddI32), {PuncMinus, TypeI32}: one(vm.OpSubI32),
	{PuncStar, TypeI32}: one(vm.OpMulI32), {PuncSlash, TypeI32}: one(vm.OpDivI32),
	{PuncPercent, TypeI32}:  one(vm.OpRemI32),
	{PuncStrictEq, TypeI32}: one(vm.OpEqI32), {PuncStrictNe, TypeI32}: one(vm.OpNeI32),
	{PuncLt, TypeI32}: one(vm.OpLtI32), {PuncLe, TypeI32}: one(vm.OpLeI32),
	{PuncGt, TypeI32}: one(vm.OpGtI32), {PuncGe, TypeI32}: one(vm.OpGeI32),

	{PuncPlus, TypeI64}: one(vm.OpAddI64), {PuncMinus, TypeI64}: one(vm.OpSubI64),
	{PuncStar, TypeI64}: one(vm.OpMulI64), {PuncSlash, TypeI64}: one(vm.OpDivI64),
	{PuncPercent, TypeI64}:  one(vm.OpRemI64),
	{PuncStrictEq, TypeI64}: one(vm.OpEqI64), {PuncStrictNe, TypeI64}: one(vm.OpNeI64),
	{PuncLt, TypeI64}: one(vm.OpLtI64), {PuncLe, TypeI64}: one(vm.OpLeI64),
	{PuncGt, TypeI64}: one(vm.OpGtI64), {PuncGe, TypeI64}: one(vm.OpGeI64),

	{PuncPlus, TypeBigInt}: one(vm.OpAddBig), {PuncMinus, TypeBigInt}: one(vm.OpSubBig),
	{PuncStar, TypeBigInt}: one(vm.OpMulBig), {PuncSlash, TypeBigInt}: one(vm.OpDivBig),
	{PuncPercent, TypeBigInt}: one(vm.OpRemBig), {PuncStarStar, TypeBigInt}: one(vm.OpPowBig),
	{PuncStrictEq, TypeBigInt}: one(vm.OpEqBig), {PuncStrictNe, TypeBigInt}: one(vm.OpNeBig),
	{PuncLt, TypeBigInt}: one(vm.OpLtBig), {PuncLe, TypeBigInt}: one(vm.OpLeBig),
	{PuncGt, TypeBigInt}: {vm.OpSwap, vm.OpLtBig}, {PuncGe, TypeBigInt}: {vm.OpSwap, vm.OpLeBig},

	{PuncStrictEq, TypeBool}: one(vm.OpEqBool), {PuncStrictNe, TypeBool}: one(vm.OpNeBool),

	{PuncPlus, TypeString}:     one(vm.OpConcatStr),
	{PuncStrictEq, TypeString}: one(vm.OpEqStr), {PuncStrictNe, TypeString}: one(vm.OpNeStr),
	{PuncLt, TypeString}: one(vm.OpLtStr), {PuncGt, TypeString}: {vm.OpSwap, vm.OpLtStr},
	{PuncLe, TypeString}: {vm.OpSwap, vm.OpLtStr, vm.OpNot}, {PuncGe, TypeString}: {vm.OpLtStr, vm.OpNot},

	{PuncStrictEq, TypeNull}: one(vm.OpEqNull), {PuncStrictNe, TypeNull}: one(vm.OpNeNull),

	{PuncStrictEq, typeArray}: one(vm.OpEqRef), {PuncStrictNe, typeArray}: one(vm.OpNeRef),
}

// bitOps adds the bitwise operators to opTable. One opcode serves every
// numeric type (the VM reads the operand kind, the verifier proves it);
// bigint has no unsigned right shift.
func init() {
	bit := map[TokenKind]vm.Opcode{PuncAmp: vm.OpBitAnd, PuncPipe: vm.OpBitOr, PuncCaret: vm.OpBitXor,
		PuncShl: vm.OpShl, PuncShr: vm.OpShr, PuncUshr: vm.OpUshr}
	for op, code := range bit {
		for _, t := range []Type{TypeNumber, TypeI32, TypeI64, TypeBigInt} {
			if op != PuncUshr || t != TypeBigInt {
				opTable[opKey{op, t}] = one(code)
			}
		}
	}
}

// Build is the whole front end: parse, check, generate.
func Build(source, file string) (*vm.Program, error) {
	f, err := Parse(source, file)
	if err != nil {
		return nil, err
	}
	info, err := Check(f)
	if err != nil {
		return nil, err
	}
	return Compile(f, info)
}

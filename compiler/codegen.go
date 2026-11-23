package compiler

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Compile turns a checked file into a bytecode program.
func Compile(f *File, info *Info) (*vm.Program, error) {
	g := &gen{
		file:       f.Name,
		info:       info,
		pool:       map[poolKey]int{},
		nativePool: map[string]int{},
		prog:       &vm.Program{Entry: info.FuncIndex[ModuleName], Globals: info.Globals},
		funcs:      info.FuncIndex,
		// Index 0 of the type table is the reserved "no type", so a zero type
		// index can mean absent.
		types: []vm.TypeInfo{{Name: "<none>"}},
	}
	// The function table follows FuncIndex: the module first, then the
	// declarations in source order.
	for _, fn := range append([]*FuncDecl{info.Module}, f.Funcs...) {
		out, err := g.function(fn)
		if err != nil {
			return nil, err
		}
		g.prog.Functions = append(g.prog.Functions, out)
	}
	g.prog.Constants = g.constants
	g.prog.Types = g.types
	g.prog.Natives = g.natives
	g.prog.Flags = vm.FlagDebugInfo
	return g.prog, nil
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
	funcs      map[string]int

	// per-function emit state
	code     []byte
	lines    []vm.Line
	lastLine int
	stack    int
	maxStack int

	// jump fixups for the loop being generated
	loops []*loopCtx
}

// loopCtx collects the jumps that break and continue must patch once the loop
// shape is known.
type loopCtx struct {
	breaks    []int
	continues []int
}

func (g *gen) errAt(p Pos, format string, args ...any) error {
	return newError(g.file, p.Line, p.Col, format, args...)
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
	if p.Line == 0 || p.Line == g.lastLine {
		return
	}
	g.lines = append(g.lines, vm.Line{Offset: uint32(len(g.code)), Line: uint32(p.Line)})
	g.lastLine = p.Line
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
	g.code = append(g.code, byte(op))
	g.code = binary.LittleEndian.AppendUint32(g.code, uint32(a))
}

// emitCall writes a u32 index plus a u8 argument count, the shape every call
// opcode shares.
func (g *gen) emitCall(op vm.Opcode, index, argc int) {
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
	g.lastLine = 0
	g.stack = 0
	g.maxStack = 0
	g.loops = nil

	if err := g.block(fn.Body); err != nil {
		return nil, err
	}

	// A void function may fall off the end; the checker proved a non-void one
	// cannot, so the trailing RET is only reachable for void.
	g.mark(Pos{Line: lastLine(fn)})
	g.emit(vm.OpRet)

	locals := g.info.LocalCount[fn]
	if locals > math.MaxUint16 {
		return nil, g.errAt(fn.NamePos, "function %q needs too many locals (%d)", fn.Name, locals)
	}

	return &vm.Function{
		Name:       fn.Name,
		ParamCount: uint16(len(fn.Params)),
		LocalCount: uint16(locals),
		MaxStack:   uint16(g.maxStack),
		Code:       g.code,
		Lines:      g.lines,
	}, nil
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
	switch x := s.(type) {
	case *VarDecl:
		g.mark(x.Pos)
		if err := g.expr(x.Value); err != nil {
			return err
		}
		g.store(g.info.Refs[x])
		return nil

	case *Block:
		return g.block(x)

	case *ExprStmt:
		g.mark(x.Pos)
		return g.discard(x.Expr)

	case *If:
		return g.ifStmt(x)
	case *While:
		return g.whileStmt(x)
	case *For:
		return g.forStmt(x)
	case *Return:
		return g.returnStmt(x)

	case *Break:
		g.mark(x.Pos)
		loop := g.loops[len(g.loops)-1]
		loop.breaks = append(loop.breaks, g.emitJump(vm.OpJump))
		return nil

	case *Continue:
		g.mark(x.Pos)
		loop := g.loops[len(g.loops)-1]
		loop.continues = append(loop.continues, g.emitJump(vm.OpJump))
		return nil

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

func (g *gen) whileStmt(x *While) error {
	top := len(g.code)
	g.mark(x.Pos)
	if err := g.expr(x.Cond); err != nil {
		return err
	}
	exit := g.emitJump(vm.OpJumpIfFalse)
	g.pop(1)

	loop := &loopCtx{}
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
	if x.Init != nil {
		if err := g.stmt(x.Init); err != nil {
			return err
		}
	}

	top := len(g.code)
	exit := -1
	if x.Cond != nil {
		g.mark(x.Cond.Position())
		if err := g.expr(x.Cond); err != nil {
			return err
		}
		exit = g.emitJump(vm.OpJumpIfFalse)
		g.pop(1)
	}

	loop := &loopCtx{}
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

func (g *gen) returnStmt(x *Return) error {
	g.mark(x.Pos)
	if x.Value == nil {
		g.emit(vm.OpRet)
		return nil
	}
	if err := g.expr(x.Value); err != nil {
		return err
	}
	g.emit(vm.OpRetVal)
	g.pop(1)
	return nil
}

// discard evaluates an expression used as a statement, dropping any value it
// leaves on the stack.
func (g *gen) discard(e Expr) error {
	// An assignment statement does not need its own value, so skip the reload
	// that makes assignment usable as an expression. This matters: `i = i + 1`
	// is the post expression of every for loop.
	if a, ok := e.(*Assign); ok {
		if err := g.expr(a.Value); err != nil {
			return err
		}
		g.store(g.info.Refs[a.Target])
		return nil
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

func (g *gen) expr(e Expr) error {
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

	case *TemplateLit:
		return g.template(x)

	case *Ident:
		g.load(g.info.Refs[x])
		return nil

	case *Unary:
		return g.unary(x)
	case *Binary:
		return g.binary(x)
	case *Assign:
		return g.assign(x)
	case *Call:
		return g.call(x)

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
		if err := g.expr(e); err != nil {
			return err
		}
		if g.info.Types[e] != TypeString {
			g.emit(vm.OpToStr)
		}
		appendPiece()
	}
	if pieces == 0 {
		return pushText("")
	}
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

	op, ok := typedOp(x.Op, g.info.Types[x.Left])
	if !ok {
		return g.errAt(x.Pos, "internal error: no opcode for '%s' on %s",
			x.Op, g.info.Types[x.Left])
	}
	g.emit(op)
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

func (g *gen) assign(x *Assign) error {
	if err := g.expr(x.Value); err != nil {
		return err
	}
	g.store(g.info.Refs[x.Target])

	// Assignment is an expression, so reload the stored value. An ExprStmt
	// pops it right away; nested uses need it on the stack.
	g.load(g.info.Refs[x.Target])
	return nil
}

// load and store address a variable wherever the checker placed it.
func (g *gen) load(r Ref) {
	if r.Global {
		g.emitU32(vm.OpLoadGlobal, r.Slot)
	} else {
		g.emitU16(vm.OpLoadLocal, r.Slot)
	}
	g.push(1)
}

func (g *gen) store(r Ref) {
	if r.Global {
		g.emitU32(vm.OpStoreGlobal, r.Slot)
	} else {
		g.emitU16(vm.OpStoreLocal, r.Slot)
	}
	g.pop(1)
}

func (g *gen) call(x *Call) error {
	for _, arg := range x.Args {
		if err := g.expr(arg); err != nil {
			return err
		}
	}

	// A builtin compiles to CALL_NATIVE through the module's native table, so
	// the host can grow its registry without renumbering anything.
	if native, isNative := builtins[x.Callee.Name]; isNative {
		if len(x.Args) > math.MaxUint8 {
			return g.errAt(x.Pos, "%q accepts at most %d arguments", x.Callee.Name, math.MaxUint8)
		}
		idx := g.nativeIndex(native, len(x.Args))
		g.emitCall(vm.OpCallNative, idx, len(x.Args))
		g.pop(len(x.Args))
		return nil
	}

	idx, ok := g.funcs[x.Callee.Name]
	if !ok {
		return g.errAt(x.Callee.Pos, "internal error: unresolved function %q", x.Callee.Name)
	}
	g.emitCall(vm.OpCall, idx, len(x.Args))
	g.pop(len(x.Args))
	if g.info.Sigs[idx].Result != TypeVoid {
		g.push(1)
	}
	return nil
}

// nativeIndex interns a native reference, keyed by name and arity because a
// variadic builtin like console.log is a distinct entry per call shape.
func (g *gen) nativeIndex(name string, argc int) int {
	key := fmt.Sprintf("%s/%d", name, argc)
	if idx, ok := g.nativePool[key]; ok {
		return idx
	}
	idx := len(g.natives)
	g.natives = append(g.natives, vm.NativeRef{Name: name, ArgCount: uint8(argc)})
	g.nativePool[key] = idx
	return idx
}

// typedOp picks the typed opcode for an operator and operand type. Because the
// bytecode is typed, this is the one place where a static type decides which
// instruction runs; the VM then never inspects a type.
func typedOp(op TokenKind, t Type) (vm.Opcode, bool) {
	switch t {
	case TypeNumber:
		switch op {
		case PuncPlus:
			return vm.OpAddNum, true
		case PuncMinus:
			return vm.OpSubNum, true
		case PuncStar:
			return vm.OpMulNum, true
		case PuncSlash:
			return vm.OpDivNum, true
		case PuncPercent:
			return vm.OpRemNum, true
		case PuncStarStar:
			return vm.OpPowNum, true
		case PuncStrictEq:
			return vm.OpEqNum, true
		case PuncStrictNe:
			return vm.OpNeNum, true
		case PuncLt:
			return vm.OpLtNum, true
		case PuncLe:
			return vm.OpLeNum, true
		case PuncGt:
			return vm.OpGtNum, true
		case PuncGe:
			return vm.OpGeNum, true
		}
	case TypeI32:
		switch op {
		case PuncPlus:
			return vm.OpAddI32, true
		case PuncMinus:
			return vm.OpSubI32, true
		case PuncStar:
			return vm.OpMulI32, true
		case PuncSlash:
			return vm.OpDivI32, true
		case PuncPercent:
			return vm.OpRemI32, true
		case PuncStrictEq:
			return vm.OpEqI32, true
		case PuncStrictNe:
			return vm.OpNeI32, true
		case PuncLt:
			return vm.OpLtI32, true
		case PuncLe:
			return vm.OpLeI32, true
		case PuncGt:
			return vm.OpGtI32, true
		case PuncGe:
			return vm.OpGeI32, true
		}
	case TypeI64:
		switch op {
		case PuncPlus:
			return vm.OpAddI64, true
		case PuncMinus:
			return vm.OpSubI64, true
		case PuncStar:
			return vm.OpMulI64, true
		case PuncSlash:
			return vm.OpDivI64, true
		case PuncPercent:
			return vm.OpRemI64, true
		case PuncStrictEq:
			return vm.OpEqI64, true
		case PuncStrictNe:
			return vm.OpNeI64, true
		case PuncLt:
			return vm.OpLtI64, true
		case PuncLe:
			return vm.OpLeI64, true
		case PuncGt:
			return vm.OpGtI64, true
		case PuncGe:
			return vm.OpGeI64, true
		}
	case TypeBool:
		switch op {
		case PuncStrictEq:
			return vm.OpEqBool, true
		case PuncStrictNe:
			return vm.OpNeBool, true
		}
	case TypeString:
		switch op {
		case PuncPlus:
			return vm.OpConcatStr, true
		case PuncStrictEq:
			return vm.OpEqStr, true
		case PuncStrictNe:
			return vm.OpNeStr, true
		case PuncLt:
			return vm.OpLtStr, true
		}
	case TypeNull:
		switch op {
		case PuncStrictEq:
			return vm.OpEqNull, true
		case PuncStrictNe:
			return vm.OpNeNull, true
		}
	}
	return 0, false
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

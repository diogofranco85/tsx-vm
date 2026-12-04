package compiler

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func buildOK(t *testing.T, src string) *vm.Program {
	t.Helper()
	p, err := Build(src, "a.tsv")
	if err != nil {
		t.Fatalf("Build failed:\n%s\n%v", src, err)
	}
	return p
}

// mnemonics lists the opcode names of a function, so tests assert on the shape
// of the emitted code without hardcoding byte offsets.
func mnemonics(f *vm.Function) []string {
	var out []string
	for pc := 0; pc < len(f.Code); {
		size, err := vm.InstructionSize(f.Code, pc)
		if err != nil {
			out = append(out, "?")
			break
		}
		out = append(out, vm.Opcode(f.Code[pc]).Name())
		pc += size
	}
	return out
}

func codeOf(t *testing.T, src string) string {
	t.Helper()
	p := buildOK(t, inMain(src))
	return strings.Join(mnemonics(fnNamed(t, p, "main")), " ")
}

func fnNamed(t *testing.T, p *vm.Program, name string) *vm.Function {
	t.Helper()
	for _, f := range p.Functions {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("function %q not in program", name)
	return nil
}

// TestNumberOperatorsEmitNumOpcodes: with `number` as the only inferred
// numeric type, every arithmetic literal expression lands on the _NUM family.
// This is the codegen half of the v1-to-v2 change.
func TestNumberOperatorsEmitNumOpcodes(t *testing.T) {
	cases := []struct{ body, want string }{
		{`const a = 1; const b = 2; console.log(a + b);`, "ADD_NUM"},
		{`const a = 1; const b = 2; console.log(a - b);`, "SUB_NUM"},
		{`const a = 1; const b = 2; console.log(a * b);`, "MUL_NUM"},
		{`const a = 1; const b = 2; console.log(a / b);`, "DIV_NUM"},
		{`const a = 1; const b = 2; console.log(a % b);`, "REM_NUM"},
		{`const a = 1; console.log(-a);`, "NEG_NUM"},
		{`const a = 1; const b = 2; console.log(a === b);`, "EQ_NUM"},
		{`const a = 1; const b = 2; console.log(a !== b);`, "NE_NUM"},
		{`const a = 1; const b = 2; console.log(a < b);`, "LT_NUM"},
		{`const a = 1; const b = 2; console.log(a <= b);`, "LE_NUM"},
		{`const a = 1; const b = 2; console.log(a > b);`, "GT_NUM"},
		{`const a = 1; const b = 2; console.log(a >= b);`, "GE_NUM"},

		// A decimal literal is the same type as an integral one, so it picks
		// the same opcode. In v1 these were ADD_INT and ADD_FLOAT.
		{`const a = 1.5; const b = 2.5; console.log(a + b);`, "ADD_NUM"},
	}
	for _, c := range cases {
		if got := codeOf(t, c.body); !strings.Contains(got, c.want) {
			t.Errorf("%s\n  emitted %s\n  want it to contain %s", c.body, got, c.want)
		}
	}
}

func TestStringAndBoolOpcodes(t *testing.T) {
	cases := []struct{ body, want string }{
		{`const a = "x"; const b = "y"; console.log(a + b);`, "CONCAT_STR"},
		{`const a = "x"; const b = "y"; console.log(a === b);`, "EQ_STR"},
		{`const a = "x"; const b = "y"; console.log(a !== b);`, "NE_STR"},
		{`const a = true; const b = false; console.log(a === b);`, "EQ_BOOL"},
		{`const a = true; console.log(!a);`, "NOT"},
	}
	for _, c := range cases {
		if got := codeOf(t, c.body); !strings.Contains(got, c.want) {
			t.Errorf("%s\n  emitted %s\n  want it to contain %s", c.body, got, c.want)
		}
	}
}

func TestExponentAndTemplateCode(t *testing.T) {
	cases := []struct{ body, want string }{
		{`let a = 2; console.log(a ** a);`, "LOAD_LOCAL LOAD_LOCAL POW_NUM"},
		{`let a = 2; a **= 3;`, "LOAD_LOCAL PUSH_CONST POW_NUM STORE_LOCAL"},
		// Strings skip TO_STR; empty chunks are not pushed.
		{"let s = \"x\"; console.log(`${s}`);", "LOAD_LOCAL CALL_NATIVE"},
		{"let n = 1; console.log(`a${n}`);", "PUSH_CONST LOAD_LOCAL TO_STR CONCAT_STR CALL_NATIVE"},
		{"console.log(``);", "PUSH_CONST CALL_NATIVE"},
	}
	for _, c := range cases {
		if got := codeOf(t, c.body); !strings.Contains(got, c.want) {
			t.Errorf("%s\n  emitted %s\n  want it to contain %s", c.body, got, c.want)
		}
	}
}

// TestNullComparisonIsOneInstruction: EQ_NULL takes one operand, so comparing
// against null must not push the literal. Getting this wrong silently drops an
// argument, which is how it was caught.
func TestNullComparisonIsOneInstruction(t *testing.T) {
	for _, body := range []string{
		`const a = null; console.log(a === null);`,
		`const a = null; console.log(null === a);`,
	} {
		got := codeOf(t, body)
		if !strings.Contains(got, "EQ_NULL") {
			t.Errorf("%s emitted %s, want EQ_NULL", body, got)
		}
		// Two PUSH_NULLs would mean the literal was evaluated as an operand.
		if strings.Count(got, "PUSH_NULL") > 1 {
			t.Errorf("%s pushes null twice: %s", body, got)
		}
	}

	if got := codeOf(t, `const a = null; console.log(a !== null);`); !strings.Contains(got, "NE_NULL") {
		t.Errorf("emitted %s, want NE_NULL", got)
	}
}

func TestConstantPoolDeduplicates(t *testing.T) {
	p := buildOK(t, inMain(`console.log(1, 1, 1, "a", "a", 2.5, 2.5);`))
	if len(p.Constants) != 3 {
		t.Errorf("pool has %d constants, want 3 (1, \"a\", 2.5): %+v", len(p.Constants), p.Constants)
	}
}

// TestIntegralAndDecimalLiteralsShareAPoolSlot: 1 and 1.0 are the same
// `number`, so they must intern to one entry. In v1 they were distinct.
func TestIntegralAndDecimalLiteralsShareAPoolSlot(t *testing.T) {
	p := buildOK(t, inMain(`console.log(1); console.log(1.0);`))
	if len(p.Constants) != 1 {
		t.Errorf("pool = %+v, want a single number 1", p.Constants)
	}
	if p.Constants[0].Kind != vm.ConstNumber {
		t.Errorf("constant kind = %v, want number", p.Constants[0].Kind)
	}
}

func TestLiteralsThatNeedNoPoolEntry(t *testing.T) {
	// Booleans and null have dedicated opcodes, so they never enter the pool.
	p := buildOK(t, inMain(`console.log(true, false, null);`))
	got := strings.Join(mnemonics(fnNamed(t, p, "main")), " ")
	for _, want := range []string{"PUSH_TRUE", "PUSH_FALSE", "PUSH_NULL"} {
		if !strings.Contains(got, want) {
			t.Errorf("emitted %s, want %s", got, want)
		}
	}
	if len(p.Constants) != 0 {
		t.Errorf("these literals should not enter the pool: %+v", p.Constants)
	}
}

func TestNegativeLiteralFoldsIntoTheConstant(t *testing.T) {
	// -5 should be one constant, not a constant plus NEG_NUM.
	got := codeOf(t, `console.log(-5);`)
	if strings.Contains(got, "NEG_NUM") {
		t.Errorf("emitted %s, want the negation folded into the literal", got)
	}
}

func TestShortCircuitEmitsJumps(t *testing.T) {
	and := codeOf(t, `const a = true; const b = false; console.log(a && b);`)
	if !strings.Contains(and, "JUMP_IF_FALSE") {
		t.Errorf("&& emitted %s, want JUMP_IF_FALSE", and)
	}
	or := codeOf(t, `const a = true; const b = false; console.log(a || b);`)
	if !strings.Contains(or, "JUMP_IF_TRUE") {
		t.Errorf("|| emitted %s, want JUMP_IF_TRUE", or)
	}
}

// TestBuiltinsCompileToCallNative: console.log is a native, not an opcode, so
// the standard library can grow in the host without new instructions.
func TestBuiltinsCompileToCallNative(t *testing.T) {
	p := buildOK(t, inMain(`console.log("hi");`))
	if got := strings.Join(mnemonics(fnNamed(t, p, "main")), " "); !strings.Contains(got, "CALL_NATIVE") {
		t.Errorf("emitted %s, want CALL_NATIVE", got)
	}
	if len(p.Natives) != 1 || p.Natives[0].Name != "console.log" {
		t.Errorf("native table = %+v", p.Natives)
	}
	if p.Natives[0].ArgCount != 1 {
		t.Errorf("arg count = %d, want 1", p.Natives[0].ArgCount)
	}
}

func TestVariadicNativeInternsPerArity(t *testing.T) {
	// console.log is variadic, so each call shape is its own table entry; the
	// VM needs the arity to know how many operands to take.
	p := buildOK(t, inMain(`console.log(1); console.log(1, 2); console.log(1, 2, 3);`))
	if len(p.Natives) != 3 {
		t.Fatalf("native table = %+v, want one entry per arity", p.Natives)
	}
	seen := map[uint8]bool{}
	for _, n := range p.Natives {
		if n.Name != "console.log" {
			t.Errorf("unexpected native %q", n.Name)
		}
		seen[n.ArgCount] = true
	}
	for _, argc := range []uint8{1, 2, 3} {
		if !seen[argc] {
			t.Errorf("no entry for %d arguments", argc)
		}
	}

	// Repeating a shape must reuse its entry.
	p = buildOK(t, inMain(`console.log(1); console.log(2);`))
	if len(p.Natives) != 1 {
		t.Errorf("identical call shapes were not shared: %+v", p.Natives)
	}
}

func TestVoidCallLeavesNothingToPop(t *testing.T) {
	p := buildOK(t, `function f(): void { }
function main(): void { f(); }`)
	for _, op := range mnemonics(fnNamed(t, p, "main")) {
		if op == "POP" {
			t.Errorf("a void call should not be popped: %v", mnemonics(fnNamed(t, p, "main")))
		}
	}
}

func TestNonVoidCallAsStatementIsPopped(t *testing.T) {
	p := buildOK(t, `function f(): number { return 1; }
function main(): void { f(); }`)
	got := strings.Join(mnemonics(fnNamed(t, p, "main")), " ")
	if !strings.Contains(got, "CALL POP") {
		t.Errorf("emitted %s, want the discarded result to be popped", got)
	}
}

func TestAssignmentStatementSkipsTheReload(t *testing.T) {
	// As an expression, assignment leaves its value on the stack; as a
	// statement nobody reads it, and `i = i + 1` is in every for loop.
	stmt := codeOf(t, `let i = 0; i = i + 1;`)
	if strings.Contains(stmt, "STORE_LOCAL LOAD_LOCAL POP") {
		t.Errorf("assignment statement still reloads and pops: %s", stmt)
	}

	// Nested in an expression, the value is still produced.
	nested := codeOf(t, `let i = 0; console.log(i = 5);`)
	if !strings.Contains(nested, "STORE_LOCAL LOAD_LOCAL") {
		t.Errorf("nested assignment lost its value: %s", nested)
	}
}

func TestMaxStackIsTracked(t *testing.T) {
	p := buildOK(t, inMain(`console.log(1 + 2 * 3 - 4);`))
	f := fnNamed(t, p, "main")
	if f.MaxStack < 2 {
		t.Errorf("maxStack = %d, too small for a nested expression", f.MaxStack)
	}
	// An exact bound matters: the VM preallocates frames from it.
	if f.MaxStack > 8 {
		t.Errorf("maxStack = %d, suspiciously loose", f.MaxStack)
	}
}

func TestParamsOccupyLeadingSlots(t *testing.T) {
	p := buildOK(t, `function f(a: number, b: number): number { const c = a; return c + b; }
function main(): void { console.log(f(1, 2)); }`)
	f := fnNamed(t, p, "f")
	if f.ParamCount != 2 {
		t.Errorf("paramCount = %d, want 2", f.ParamCount)
	}
	if f.LocalCount != 3 {
		t.Errorf("localCount = %d, want 3", f.LocalCount)
	}
}

func TestLineTableIsOrderedAndUseful(t *testing.T) {
	p := buildOK(t, `function main(): void {
  console.log(1);
  console.log(2);
  console.log(3);
}`)
	f := fnNamed(t, p, "main")
	if len(f.Lines) < 3 {
		t.Fatalf("line table has %d entries, want at least 3: %+v", len(f.Lines), f.Lines)
	}
	for i := 1; i < len(f.Lines); i++ {
		if f.Lines[i].Offset < f.Lines[i-1].Offset {
			t.Errorf("line table is not sorted by offset: %+v", f.Lines)
		}
	}
	// LineAt is what stack traces use, so check it resolves a real offset.
	if got := f.LineAt(0); got != 2 {
		t.Errorf("LineAt(0) = %d, want 2", got)
	}
}

func TestDebugInfoFlagIsSet(t *testing.T) {
	// Line tables are emitted, so the flag has to say so or a reader cannot
	// know whether a trace is possible.
	p := buildOK(t, inMain(`console.log(1);`))
	if p.Flags&vm.FlagDebugInfo == 0 {
		t.Error("FlagDebugInfo is not set despite line tables being present")
	}
}

func TestTypeTableReservesIndexZero(t *testing.T) {
	// A zero type index means "no type", which is how an exception handler
	// says it catches everything.
	p := buildOK(t, inMain(`console.log(1);`))
	if len(p.Types) < 1 {
		t.Fatal("type table is empty; index 0 must be reserved")
	}
	if p.Types[0].Name != "<none>" {
		t.Errorf("type 0 = %q, want the reserved placeholder", p.Types[0].Name)
	}
}

func TestEntryIsTheModuleFunction(t *testing.T) {
	p := buildOK(t, `function a(): void { }
function main(): void { a(); }
main();`)
	if p.Entry != 0 || p.Functions[0].Name != ModuleName {
		t.Errorf("entry is %d (%q), want 0 (%s)", p.Entry, p.Functions[p.Entry].Name, ModuleName)
	}
}

func TestEveryFunctionEndsWithAReturn(t *testing.T) {
	p := buildOK(t, `function f(): number { return 1; }
function g(): void { console.log(1); }
function main(): void { console.log(f()); g(); }`)
	for _, f := range p.Functions {
		ops := mnemonics(f)
		last := ops[len(ops)-1]
		if last != "RET" && last != "RET_VAL" {
			t.Errorf("function %q ends with %s, want a return", f.Name, last)
		}
	}
}

func TestRoundTripThroughBytecode(t *testing.T) {
	// Marshal and Unmarshal must agree, or `tsv build` output is unusable.
	src, err := os.ReadFile("../examples/fib.tsv")
	if err != nil {
		t.Fatal(err)
	}
	original, err := Build(string(src), "fib.tsv")
	if err != nil {
		t.Fatal(err)
	}
	image, err := original.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	reloaded, err := vm.Unmarshal(image)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if reloaded.Checksum == "" || !strings.Contains(reloaded.Disassemble(), reloaded.Checksum) {
		t.Error("loaded program does not expose its checksum")
	}
	reloaded2 := *reloaded
	reloaded2.Checksum = ""
	if original.Disassemble() != reloaded2.Disassemble() {
		t.Error("round trip changed the program")
	}
	again, err := reloaded.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if string(image) != string(again) {
		t.Error("marshal is not stable across a round trip")
	}
}

// TestCompiledExamplesValidate: Unmarshal re-validates opcodes, indices, jump
// targets and stages, so a round trip proves codegen emits bytecode this VM
// can actually run.
func TestCompiledExamplesValidate(t *testing.T) {
	files, err := os.ReadDir("../examples")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range files {
		if !strings.HasSuffix(e.Name(), ".tsv") || e.Name() == "error.tsv" { // error.tsv is a deliberately invalid sample
			continue
		}
		found++
		src, err := os.ReadFile("../examples/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		p, err := Build(string(src), e.Name())
		if err != nil {
			t.Fatalf("%s: build: %v", e.Name(), err)
		}
		image, err := p.Marshal()
		if err != nil {
			t.Fatalf("%s: marshal: %v", e.Name(), err)
		}
		if _, err := vm.Unmarshal(image); err != nil {
			t.Fatalf("%s: emitted invalid bytecode: %v", e.Name(), err)
		}
	}
	if found == 0 {
		t.Fatal("no examples found")
	}
}

// TestNoOpcodeFromAFutureStageIsEmitted: the compiler must not emit an
// instruction the VM cannot run yet, which the loader also enforces.
func TestNoOpcodeFromAFutureStageIsEmitted(t *testing.T) {
	files, err := os.ReadDir("../examples")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range files {
		if !strings.HasSuffix(e.Name(), ".tsv") || e.Name() == "error.tsv" { // error.tsv is a deliberately invalid sample
			continue
		}
		src, err := os.ReadFile("../examples/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		p, err := Build(string(src), e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range p.Functions {
			for _, name := range mnemonics(f) {
				for _, op := range vm.Opcodes() {
					if op.Name() == name && !op.Implemented() {
						t.Errorf("%s: function %q emits %s, which is stage %d",
							e.Name(), f.Name, name, op.Stage())
					}
				}
			}
		}
	}
}

func moduleCode(t *testing.T, src string) string {
	t.Helper()
	return strings.Join(mnemonics(fnNamed(t, buildOK(t, src), ModuleName)), " ")
}

func TestTopLevelDeclarationsUseGlobals(t *testing.T) {
	p := buildOK(t, `let n = 1; function inc(): void { n += 1; } inc(); console.log(n);`)
	if strings.Join(p.Globals, ",") != "n" {
		t.Errorf("globals = %v, want [n]", p.Globals)
	}
	if got := strings.Join(mnemonics(fnNamed(t, p, "inc")), " "); got != "LOAD_GLOBAL PUSH_CONST ADD_NUM STORE_GLOBAL RET" {
		t.Errorf("inc emitted %s", got)
	}
	// A block inside the module is a local scope, not a global one.
	if got := moduleCode(t, `{ const b = 1; console.log(b); }`); !strings.Contains(got, "STORE_LOCAL LOAD_LOCAL") {
		t.Errorf("block-scoped module variable emitted %s", got)
	}
}

// TestNullishKeepsTheLeftValue: `a ?? b` evaluates a once, and b only when a
// is null.
func TestNullishKeepsTheLeftValue(t *testing.T) {
	got := moduleCode(t, `let s: string | null = null; console.log(s ?? "d");`)
	want := "LOAD_GLOBAL DUP JUMP_IF_NOT_NULL POP PUSH_CONST CALL_NATIVE"
	if !strings.Contains(got, want) {
		t.Errorf("emitted %s\n  want it to contain %s", got, want)
	}
}

// --- stage 8 ---

// TestStage8Code pins the exact shape of the new constructs. Each element
// update evaluates the array and the index once: a plain variable is re-read
// (LOAD_LOCAL twice), anything else goes through DUP STORE_LOCAL.
func TestStage8Code(t *testing.T) {
	const pre = "PUSH_CONST ARRAY_LIT STORE_LOCAL PUSH_CONST STORE_LOCAL "
	cases := []struct{ body, want string }{
		{`let a = [1]; let i = 0; a[i] += 1;`,
			pre + "LOAD_LOCAL LOAD_LOCAL LOAD_LOCAL LOAD_LOCAL ARRAY_GET PUSH_CONST ADD_NUM ARRAY_SET RET"},
		{`let a = [1]; let i = 0; console.log(a[i] += 1);`,
			pre + "LOAD_LOCAL LOAD_LOCAL LOAD_LOCAL LOAD_LOCAL ARRAY_GET PUSH_CONST ADD_NUM DUP STORE_LOCAL ARRAY_SET LOAD_LOCAL CALL_NATIVE RET"},
		// a[0] is computed once and kept in a scratch slot.
		{`let a = [[1]]; a[0][0] += 1;`,
			"PUSH_CONST ARRAY_LIT ARRAY_LIT STORE_LOCAL LOAD_LOCAL PUSH_CONST ARRAY_GET DUP STORE_LOCAL PUSH_CONST LOAD_LOCAL PUSH_CONST ARRAY_GET PUSH_CONST ADD_NUM ARRAY_SET RET"},
		{`let a = [1]; let i = 0; a[i]++;`,
			pre + "LOAD_LOCAL LOAD_LOCAL LOAD_LOCAL LOAD_LOCAL ARRAY_GET PUSH_CONST ADD_NUM ARRAY_SET RET"},
		{`let a = [1]; let i = 0; console.log(a[i]++);`,
			pre + "LOAD_LOCAL LOAD_LOCAL LOAD_LOCAL LOAD_LOCAL ARRAY_GET DUP STORE_LOCAL PUSH_CONST ADD_NUM ARRAY_SET LOAD_LOCAL CALL_NATIVE RET"},
		{`let i = 0; console.log(i++, ++i); i--;`,
			"PUSH_CONST STORE_LOCAL LOAD_LOCAL DUP PUSH_CONST ADD_NUM STORE_LOCAL LOAD_LOCAL PUSH_CONST ADD_NUM DUP STORE_LOCAL CALL_NATIVE LOAD_LOCAL PUSH_CONST SUB_NUM STORE_LOCAL RET"},
		{`let k = i32(0); k++;`, "PUSH_CONST NUM_TO_I32 STORE_LOCAL LOAD_LOCAL PUSH_I32_1 ADD_I32 STORE_LOCAL RET"},
		{`const s = "a"; console.log(s > s, s >= s, s <= s, s < s);`,
			"PUSH_CONST STORE_LOCAL LOAD_LOCAL LOAD_LOCAL SWAP LT_STR LOAD_LOCAL LOAD_LOCAL LT_STR NOT LOAD_LOCAL LOAD_LOCAL SWAP LT_STR NOT LOAD_LOCAL LOAD_LOCAL LT_STR CALL_NATIVE RET"},
		{`const b = 1n; console.log(b > b, b >= b, b ** b, -b, b / b);`,
			"PUSH_CONST STORE_LOCAL LOAD_LOCAL LOAD_LOCAL SWAP LT_BIG LOAD_LOCAL LOAD_LOCAL SWAP LE_BIG LOAD_LOCAL LOAD_LOCAL POW_BIG LOAD_LOCAL NEG_BIG LOAD_LOCAL LOAD_LOCAL DIV_BIG CALL_NATIVE RET"},
		{`const xs = [1]; for (const x of xs) { console.log(x); }`,
			"PUSH_CONST ARRAY_LIT STORE_LOCAL LOAD_LOCAL STORE_LOCAL PUSH_CONST STORE_LOCAL LOAD_LOCAL LOAD_LOCAL ARRAY_LEN LT_NUM JUMP_IF_FALSE LOAD_LOCAL LOAD_LOCAL ARRAY_GET STORE_LOCAL LOAD_LOCAL CALL_NATIVE LOAD_LOCAL PUSH_CONST ADD_NUM STORE_LOCAL JUMP RET"},
		{`const c = true; console.log(c ? 1 : 2);`, "PUSH_TRUE STORE_LOCAL LOAD_LOCAL JUMP_IF_FALSE PUSH_CONST JUMP PUSH_CONST CALL_NATIVE RET"},
		{`const s = "ab"; console.log(s.length, s[0], [1].length);`,
			"PUSH_CONST STORE_LOCAL LOAD_LOCAL CALL_NATIVE LOAD_LOCAL PUSH_CONST CALL_NATIVE PUSH_CONST ARRAY_LIT ARRAY_LEN CALL_NATIVE RET"},
		{`console.log(Math.PI, i32(1n), String(1), String("a"), Number(1));`,
			"PUSH_CONST PUSH_CONST BIG_TO_I64 I64_TO_I32 PUSH_CONST TO_STR PUSH_CONST PUSH_CONST CALL_NATIVE RET"},
		{`const xs = [1]; xs.push(2); console.log(xs === xs, xs !== xs);`,
			"PUSH_CONST ARRAY_LIT STORE_LOCAL LOAD_LOCAL PUSH_CONST ARRAY_PUSH POP LOAD_LOCAL LOAD_LOCAL EQ_REF LOAD_LOCAL LOAD_LOCAL NE_REF CALL_NATIVE RET"},
		{`const xs: (string | null)[] = ["a", null];`, "PUSH_CONST PUSH_NULL ARRAY_LIT STORE_LOCAL RET"},
		{"const b = 1n; console.log(`${b}`);", "PUSH_CONST STORE_LOCAL LOAD_LOCAL TO_STR CALL_NATIVE RET"},
	}
	for _, c := range cases {
		if got := codeOf(t, c.body); got != c.want {
			t.Errorf("%s\n  emitted %s\n  want    %s", c.body, got, c.want)
		}
	}
}

// TestCallInIndexForcesAScratchArray: in `a[f()] += 1`, f may reassign a, so
// the array is saved before f runs instead of being re-read after it.
func TestCallInIndexForcesAScratchArray(t *testing.T) {
	p := buildOK(t, `let a = [1]; function f(): number { a = [2]; return 0; } a[f()] += 1;`)
	got := strings.Join(mnemonics(fnNamed(t, p, ModuleName)), " ")
	want := "LOAD_GLOBAL DUP STORE_LOCAL CALL DUP STORE_LOCAL LOAD_LOCAL LOAD_LOCAL ARRAY_GET"
	if !strings.Contains(got, want) {
		t.Errorf("emitted %s\n  want it to contain %s", got, want)
	}
	if strings.Count(got, "CALL ") != 1 {
		t.Errorf("f is called more than once: %s", got)
	}
}

// TestNativesAreReceiverFirst: a method call passes the receiver as the first
// argument, so the arity counts it; optional parameters shorten the call.
func TestNativesAreReceiverFirst(t *testing.T) {
	p := buildOK(t, inMain(`const s = "abc"; console.log(s.slice(1), s.slice(0, 1), [3, 1].sort(), ["b"].sort(), (1.5).toFixed(), Math.max(), "a,b".split(","));`))
	got := map[string]bool{}
	for _, n := range p.Natives {
		got[fmt.Sprintf("%s/%d", n.Name, n.ArgCount)] = true
	}
	for _, want := range []string{"String.slice/2", "String.slice/3", "Array.sortNumbers/1",
		"Array.sortStrings/1", "Number.toFixed/1", "Math.max/0", "String.split/2", "console.log/7"} {
		if !got[want] {
			t.Errorf("native table %v lacks %s", got, want)
		}
	}
}

func TestBigIntConstantAndArrayRepr(t *testing.T) {
	p := buildOK(t, inMain(`console.log(0xFFn, [1], ["a"], [true]); const e: number[] = []; const t: [number, number] = [1, 2]; const n: never[] = []; console.log(e.length, t.length, n.length)`))
	if p.Constants[0].Kind != vm.ConstBigint || p.Constants[0].Str != "255" {
		t.Errorf("constant 0 = %+v, want bigint 255", p.Constants[0])
	}
	code := fnNamed(t, p, "main").Code
	var reprs []byte
	for pc := 0; pc < len(code); {
		op := vm.Opcode(code[pc])
		if op == vm.OpArrayLit {
			reprs = append(reprs, code[pc+1])
		}
		size, err := vm.InstructionSize(code, pc)
		if err != nil {
			t.Fatal(err)
		}
		pc += size
	}
	// [1], ["a"], [true], number[] = [], [number, number], never[] = [] (not 2:
	// never has no parts, and a never[] reaching Promise.all held a string)
	if want := []byte{2, 1, 0, 2, 2, 0}; !bytes.Equal(reprs, want) {
		t.Errorf("ARRAY_LIT reprs = %v, want %v", reprs, want)
	}
}

// TestLocalNamesAndScratchSlots: every slot the checker allocates is named;
// codegen's scratch slots extend LocalCount beyond the names.
func TestLocalNamesAndScratchSlots(t *testing.T) {
	p := buildOK(t, `function f(a: number, b: number[]): void { const c = a; for (const x of b) { console.log(x + c); } }
{ const m = 1; console.log(m); }`)
	f := fnNamed(t, p, "f")
	if got := strings.Join(f.LocalNames, ","); got != "a,b,c,x" {
		t.Errorf("f.LocalNames = %s, want a,b,c,x", got)
	}
	if f.LocalCount != 6 {
		t.Errorf("f.LocalCount = %d, want 6 (four names, two for-of scratch slots)", f.LocalCount)
	}
	if got := strings.Join(fnNamed(t, p, ModuleName).LocalNames, ","); got != "m" {
		t.Errorf("module LocalNames = %s, want m", got)
	}
}

// TestStage8ProgramsValidate: the loader accepts what stage 8 emits.
func TestStage8ProgramsValidate(t *testing.T) {
	p := buildOK(t, `const xs = [1, 2]; let s = 0; for (const x of xs) { s += x; } xs[0]++;
const b = 2n ** 10n; const t = "b" > "a" ? String(b) : "";
console.log(s, t, xs.length, "abc".slice(1), Math.max(1, 2), xs === xs);`)
	image, err := p.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vm.Unmarshal(image); err != nil {
		t.Fatalf("emitted invalid bytecode: %v", err)
	}
}

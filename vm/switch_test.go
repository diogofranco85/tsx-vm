package vm

import (
	"strings"
	"testing"
)

// switchProgram is `print(switch (k) { case keys[0]: "first"; case keys[1]:
// "second"; default: "default" })` by hand, through the loader. Constant 0
// is the scrutinee; 1 to 3 the three answers; 4 and 5 are string keys, 6 a
// number that is not one.
func switchProgram(op Opcode, scrutinee Constant, keys [2]uint32, targets func(base int) [3]int) *Program {
	const tableAt = 5
	base := tableAt + 1 + 4 + 2*8 + 4
	t := targets(base)
	end := base + 25
	code := asm(OpPushConst, u32b(0),
		op, u32b(2), u32b(int(keys[0])), u32b(t[0]), u32b(int(keys[1])), u32b(t[1]), u32b(t[2]),
		OpPushConst, u32b(1), OpJump, u32b(end),
		OpPushConst, u32b(2), OpJump, u32b(end),
		OpPushConst, u32b(3),
		callLog(1), OpRet)
	return &Program{Entry: 0, Natives: logTable(1),
		Constants: []Constant{scrutinee, str("first"), str("second"), str("default"), str("apple"), str("banana"), num(1)},
		Functions: []*Function{{Name: "<module>", MaxStack: 2, Code: code}}}
}

// straight sends each key to its own clause and the default to the last.
func straight(base int) [3]int { return [3]int{base, base + 10, base + 20} }

func roundTrip(t *testing.T, p *Program) (*Program, error) {
	t.Helper()
	image, err := p.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return Unmarshal(image)
}

func TestSwitchOpcodes(t *testing.T) {
	neg := uint32(0xffffffff) // -1 as an i32 key
	cases := []struct {
		name string
		op   Opcode
		k    Constant
		keys [2]uint32
		want string
	}{
		{"i32 first key, negative", OpSwitchI32, i32c(-1), [2]uint32{neg, 3}, "first\n"},
		{"i32 second key", OpSwitchI32, i32c(3), [2]uint32{neg, 3}, "second\n"},
		{"i32 miss below", OpSwitchI32, i32c(-5), [2]uint32{neg, 3}, "default\n"},
		{"i32 miss between", OpSwitchI32, i32c(0), [2]uint32{neg, 3}, "default\n"},
		{"i32 miss above", OpSwitchI32, i32c(9), [2]uint32{neg, 3}, "default\n"},
		{"str first key", OpSwitchStr, str("apple"), [2]uint32{4, 5}, "first\n"},
		{"str second key", OpSwitchStr, str("banana"), [2]uint32{4, 5}, "second\n"},
		{"str miss", OpSwitchStr, str("cherry"), [2]uint32{4, 5}, "default\n"},
		{"str prefix is a miss", OpSwitchStr, str("app"), [2]uint32{4, 5}, "default\n"},
	}
	for _, c := range cases {
		p, err := roundTrip(t, switchProgram(c.op, c.k, c.keys, straight))
		if err != nil {
			t.Fatalf("%s: Unmarshal: %v", c.name, err)
		}
		if got := output(t, p); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSwitchDisassembly(t *testing.T) {
	p, err := roundTrip(t, switchProgram(OpSwitchStr, str("x"), [2]uint32{4, 5}, straight))
	if err != nil {
		t.Fatal(err)
	}
	text := p.Disassemble()
	for _, want := range []string{"SWITCH_STR       2 cases", `case "apple"    -> 0030`, `case "banana"   -> 0040`,
		"default        -> 0050"} {
		if !strings.Contains(text, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, text)
		}
	}
}

func TestLoaderRejectsBadJumpTables(t *testing.T) {
	cases := []struct {
		name    string
		op      Opcode
		keys    [2]uint32
		targets func(int) [3]int
		want    string
	}{
		{"i32 keys unsorted", OpSwitchI32, [2]uint32{3, 0xffffffff}, straight,
			"SWITCH_I32 at offset 5: keys are not sorted and unique at entry 1"},
		{"i32 duplicate keys", OpSwitchI32, [2]uint32{3, 3}, straight,
			"SWITCH_I32 at offset 5: keys are not sorted and unique at entry 1"},
		{"str keys unsorted", OpSwitchStr, [2]uint32{5, 4}, straight,
			"SWITCH_STR at offset 5: keys are not sorted and unique at entry 1"},
		{"str duplicate keys", OpSwitchStr, [2]uint32{4, 4}, straight,
			"SWITCH_STR at offset 5: keys are not sorted and unique at entry 1"},
		{"str key not a string", OpSwitchStr, [2]uint32{4, 6}, straight,
			"SWITCH_STR at offset 5: key 6 is not a string constant"},
		{"str key out of range", OpSwitchStr, [2]uint32{4, 99}, straight,
			"SWITCH_STR at offset 5: key 99 is not a string constant"},
		{"case target off a boundary", OpSwitchI32, [2]uint32{1, 2},
			func(b int) [3]int { return [3]int{b + 1, b + 10, b + 20} },
			"SWITCH_I32 at offset 5 jumps to 31, which is not an instruction boundary"},
		{"default target off a boundary", OpSwitchI32, [2]uint32{1, 2},
			func(b int) [3]int { return [3]int{b, b + 10, b + 22} },
			"SWITCH_I32 at offset 5 jumps to 52, which is not an instruction boundary"},
		{"target past the code", OpSwitchI32, [2]uint32{1, 2},
			func(b int) [3]int { return [3]int{b, 999, b + 20} },
			"SWITCH_I32 at offset 5 jumps to 999, which is not an instruction boundary"},
	}
	for _, c := range cases {
		k := i32c(1)
		if c.op == OpSwitchStr {
			k = str("apple")
		}
		_, err := roundTrip(t, switchProgram(c.op, k, c.keys, c.targets))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want it to mention %q", c.name, err, c.want)
		}
	}
	// A table whose count claims more entries than the code holds.
	p := &Program{Functions: []*Function{{Name: "<module>", Code: asm(OpSwitchI32, u32b(5), u32b(0), OpRet)}}}
	if _, err := roundTrip(t, p); err == nil || !strings.Contains(err.Error(), "claims 5 entries, which do not fit") {
		t.Errorf("truncated table: error %v", err)
	}
}

func TestTypeofIs(t *testing.T) {
	closure := &Function{Name: "f", MaxStack: 1, Code: asm(OpRet)}
	values := []struct {
		name string
		code []byte
		kind TypeofKind
	}{
		{"string", asm(OpPushConst, u32b(0)), TypeofString},
		{"number", asm(OpPushConst, u32b(1)), TypeofNumber},
		{"i32", asm(OpPushI32_1), TypeofNumber},
		{"i64", asm(OpPushConst, u32b(2)), TypeofNumber},
		{"bigint", asm(OpPushConst, u32b(3)), TypeofBigint},
		{"boolean", asm(OpPushTrue), TypeofBoolean},
		{"null", asm(OpPushNull), TypeofObject},
		{"array", asm(OpArrayLit, byte(ReprValue), u32b(0)), TypeofObject},
		{"function", asm(OpMakeClosure, u32b(1)), TypeofFunction},
	}
	consts := []Constant{str("s"), num(1.5), i64c(7), {Kind: ConstBigint, Str: "9"}}
	for _, v := range values {
		var code []byte
		for k := TypeofString; k <= TypeofFunction; k++ {
			code = append(code, v.code...)
			code = append(code, asm(OpTypeofIs, byte(k))...)
		}
		code = append(code, callLog(6)...)
		code = append(code, byte(OpRet))
		p := &Program{Natives: logTable(6), Constants: consts,
			Functions: []*Function{{Name: "<module>", MaxStack: 8, Code: code}, closure}}
		loaded, err := roundTrip(t, p)
		if err != nil {
			t.Fatalf("%s: Unmarshal: %v", v.name, err)
		}
		want := make([]string, 6)
		for k := range want {
			want[k] = "false"
			if TypeofKind(k) == v.kind {
				want[k] = "true"
			}
		}
		if got := output(t, loaded); got != strings.Join(want, " ")+"\n" {
			t.Errorf("%s: got %q, want %q", v.name, got, strings.Join(want, " "))
		}
	}
	bad := &Program{Functions: []*Function{{Name: "<module>", MaxStack: 1, Code: asm(OpPushNull, OpTypeofIs, byte(6), OpRet)}}}
	if _, err := roundTrip(t, bad); err == nil || !strings.Contains(err.Error(), "TYPEOF_IS at offset 1 has unknown kind 6") {
		t.Errorf("unknown kind: error %v", err)
	}
	text := (&Program{Functions: bad.Functions}).Disassemble()
	if !strings.Contains(text, "TYPEOF_IS        6") {
		t.Errorf("disassembly of an unknown kind:\n%s", text)
	}
}

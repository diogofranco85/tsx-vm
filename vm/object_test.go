package vm

import (
	"strings"
	"testing"
)

// objTypes is a small type table:
//
//	@1 class Animal { name }       speak() -> Animal.speak (fn 1), legs() abstract
//	@2 class Dog extends Animal    speak() -> Dog.speak (fn 2), legs() -> Dog.legs (fn 3)
//	@3 interface Named { name; speak() }
//	@4 object shape { tag, name, speak }   (an object literal; speak is a closure field)
func objTypes() []TypeInfo {
	return []TypeInfo{
		{Name: "<none>"},
		{Kind: TypeClass, Name: "Animal", VTableSize: 2,
			Fields:  []Field{{Name: "name", Slot: 0, Repr: ReprPtr}},
			Methods: []Method{{Name: "speak", Slot: 0, FuncIndex: 1}, {Name: "legs", Slot: 1}}},
		{Kind: TypeClass, Name: "Dog", SuperIndex: 1, Interfaces: []uint32{3}, VTableSize: 2,
			Fields:  []Field{{Name: "name", Slot: 0, Repr: ReprPtr}},
			Methods: []Method{{Name: "speak", Slot: 0, FuncIndex: 2}, {Name: "legs", Slot: 1, FuncIndex: 3}}},
		{Kind: TypeInterface, Name: "Named", VTableSize: 1,
			Fields:  []Field{{Name: "name", Slot: 0, Repr: ReprPtr}},
			Methods: []Method{{Name: "speak", Slot: 0}}},
		{Kind: TypeObject, Name: "{ tag; name; speak }",
			Fields: []Field{{Name: "tag", Slot: 0, Repr: ReprPtr}, {Name: "name", Slot: 1, Repr: ReprPtr},
				{Name: "speak", Slot: 2, Repr: ReprPtr}}},
	}
}

// method returns a function that pushes constant k and returns it.
func method(name string, k int) *Function {
	return &Function{Name: name, ParamCount: 1, LocalCount: 1, MaxStack: 1, Code: asm(OpPushConst, u32b(k), OpRetVal)}
}

// loadTyped is load with a type table.
func loadTyped(t *testing.T, consts []Constant, types []TypeInfo, natives []NativeRef, fns ...*Function) *Program {
	t.Helper()
	p := &Program{Constants: consts, Types: types, Natives: natives, Functions: fns}
	image, err := p.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	loaded, err := Unmarshal(image)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	return loaded
}

func objConsts() []Constant {
	return []Constant{str("rex"), str("..."), str("woof"), num(4), str("lit"), str("hi")}
}

func objProgram(t *testing.T, body ...any) *Program {
	t.Helper()
	parts := append([]any{}, body...)
	parts = append(parts, OpRet)
	module := &Function{Name: "<module>", LocalCount: 2, MaxStack: 8, Code: asm(parts...)}
	return loadTyped(t, objConsts(), objTypes(), []NativeRef{
		{Name: "console.log", ArgCount: 1}, {Name: "console.log", ArgCount: 2}, {Name: "console.log", ArgCount: 3},
	}, module, method("Animal.speak", 1), method("Dog.speak", 2), method("Dog.legs", 3),
		&Function{Name: "<lit speak>", MaxStack: 1, Code: asm(OpPushConst, u32b(5), OpRetVal)})
}

// newDog leaves a Dog named "rex" on the stack.
var newDog = asm(OpNew, u32b(2), OpDup, OpPushConst, u32b(0), OpSetField, u32b(2), u16b(0))

// newLit leaves the object shape { tag: 'lit', name: 'rex', speak: closure } on the stack.
var newLit = asm(OpNew, u32b(4),
	OpDup, OpPushConst, u32b(4), OpSetField, u32b(4), u16b(0),
	OpDup, OpPushConst, u32b(0), OpSetField, u32b(4), u16b(1),
	OpDup, OpMakeClosure, u32b(4), OpSetField, u32b(4), u16b(2))

func log(argc int) []byte { return asm(OpCallNative, u32b(argc-1), byte(argc)) }

func TestNewGetAndSetField(t *testing.T) {
	p := objProgram(t, newDog, OpDup, OpGetField, u32b(2), u16b(0), OpSwap, log(2))
	if got := output(t, p); got != "rex Dog { name: 'rex' }\n" {
		t.Errorf("got %q", got)
	}
	// A fresh object's fields are null; an empty shape prints as {}.
	p = loadTyped(t, nil, []TypeInfo{{Name: "<none>"}, {Kind: TypeClass, Name: "P",
		Fields: []Field{{Name: "a", Slot: 0}}}, {Kind: TypeObject, Name: "{}"}},
		logTable(2), &Function{Name: "<module>", MaxStack: 3, Code: asm(OpNew, u32b(1), OpNew, u32b(2), callLog(2), OpRet)})
	if got := output(t, p); got != "P { a: null } {}\n" {
		t.Errorf("got %q", got)
	}
}

func TestInvokeVirtualDispatchesOnTheReceiver(t *testing.T) {
	// The static type is Animal; the receiver is a Dog, so Dog's methods run.
	p := objProgram(t, newDog, OpStoreLocal, u16b(0),
		OpLoadLocal, u16b(0), OpInvokeVirtual, u32b(1), u16b(0), byte(0),
		OpLoadLocal, u16b(0), OpInvokeVirtual, u32b(1), u16b(1), byte(0), log(2))
	if got := output(t, p); got != "woof 4\n" {
		t.Errorf("got %q", got)
	}
}

func TestInvokeVirtualOfAnAbstractSlotTraps(t *testing.T) {
	p := objProgram(t, OpNew, u32b(1), OpInvokeVirtual, u32b(1), u16b(1), byte(0), log(1))
	if got := runErr(t, p); !strings.Contains(got, `Animal has no implementation of method "legs"`) {
		t.Errorf("got %q", got)
	}
}

func TestViewsReadWriteAndInvokeAnyShape(t *testing.T) {
	// The same view code works on a class instance and on a literal whose
	// fields are in a different order; a literal's method is its closure.
	view := func(obj []byte) *Program {
		return objProgram(t, obj, OpStoreLocal, u16b(0),
			OpLoadLocal, u16b(0), OpGetProp, u32b(3), u16b(0),
			OpLoadLocal, u16b(0), OpInvokeInterface, u32b(3), u16b(0), byte(0),
			OpLoadLocal, u16b(0), OpPushConst, u32b(1), OpSetProp, u32b(3), u16b(0),
			OpLoadLocal, u16b(0), log(3))
	}
	if got := output(t, view(newDog)); got != "rex woof Dog { name: '...' }\n" {
		t.Errorf("class through a view: %q", got)
	}
	if got := output(t, view(newLit)); got != "rex hi { tag: 'lit', name: '...', speak: [Function (anonymous)] }\n" {
		t.Errorf("literal through a view: %q", got)
	}
}

func TestViewOfAShapeWithoutTheMembersTraps(t *testing.T) {
	// A shape with only `name` lacks Named's speak.
	types := append(objTypes(), TypeInfo{Kind: TypeObject, Name: "{ name }", Fields: []Field{{Name: "name", Slot: 0, Repr: ReprPtr}}})
	module := &Function{Name: "<module>", MaxStack: 2, Code: asm(OpNew, u32b(5), OpGetProp, u32b(3), u16b(0), callLog(1), OpRet)}
	p := loadTyped(t, objConsts(), types, logTable(1), module, method("Animal.speak", 0), method("Dog.speak", 0), method("Dog.legs", 0))
	if got := runErr(t, p); !strings.Contains(got, "an object of type { name } does not have the members of Named") {
		t.Errorf("got %q", got)
	}
}

func TestIsTypeAndCast(t *testing.T) {
	p := objProgram(t,
		newDog, OpIsType, u32b(1), // a Dog is an Animal
		OpNew, u32b(1), OpIsType, u32b(2), // an Animal is not a Dog
		OpPushNull, OpIsType, u32b(1), log(3))
	if got := output(t, p); got != "true false false\n" {
		t.Errorf("got %q", got)
	}
	p = objProgram(t, newDog, OpCast, u32b(1), OpPushNull, OpCast, u32b(2), log(2))
	if got := output(t, p); got != "Dog { name: 'rex' } null\n" {
		t.Errorf("got %q", got)
	}
	p = objProgram(t, OpNew, u32b(1), OpCast, u32b(2), log(1))
	if got := runErr(t, p); !strings.Contains(got, "cannot convert an instance of Animal to Dog") {
		t.Errorf("got %q", got)
	}
}

func TestObjectIdentity(t *testing.T) {
	p := objProgram(t, newDog, OpDup, OpEqRef, newDog, newDog, OpEqRef, log(2))
	if got := output(t, p); got != "true false\n" {
		t.Errorf("got %q", got)
	}
}

func TestMemberAccessOnNullTraps(t *testing.T) {
	cases := []struct {
		code []any
		want string
	}{
		{[]any{OpPushNull, OpGetField, u32b(2), u16b(0), log(1)}, "cannot read 'name' of null"},
		{[]any{OpPushNull, OpPushNull, OpSetField, u32b(2), u16b(0)}, "cannot read 'name' of null"},
		{[]any{OpPushNull, OpGetProp, u32b(3), u16b(0), log(1)}, "cannot read 'name' of null"},
		{[]any{OpPushNull, OpInvokeVirtual, u32b(1), u16b(0), byte(0), log(1)}, "cannot call 'speak' of null"},
		{[]any{OpPushNull, OpInvokeInterface, u32b(3), u16b(0), byte(0), log(1)}, "cannot call 'speak' of null"},
		// A non-object where an object is expected never panics.
		{[]any{OpPushConst, u32b(3), OpGetField, u32b(2), u16b(0), log(1)}, "a member access needs an object, found 4"},
	}
	for _, c := range cases {
		if got := runErr(t, objProgram(t, c.code...)); !strings.Contains(got, c.want) {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestCyclicObjectsPrint(t *testing.T) {
	types := []TypeInfo{{Name: "<none>"}, {Kind: TypeClass, Name: "N", Fields: []Field{{Name: "next", Slot: 0, Repr: ReprPtr}}}}
	module := &Function{Name: "<module>", LocalCount: 1, MaxStack: 3, Code: asm(
		OpNew, u32b(1), OpStoreLocal, u16b(0),
		OpLoadLocal, u16b(0), OpLoadLocal, u16b(0), OpSetField, u32b(1), u16b(0),
		OpLoadLocal, u16b(0), callLog(1), OpRet)}
	if got := output(t, loadTyped(t, nil, types, logTable(1), module)); got != "N { next: [Circular] }\n" {
		t.Errorf("got %q", got)
	}
}

func TestLoaderRejectsBadObjectCode(t *testing.T) {
	with := func(types []TypeInfo, code ...any) *Program {
		parts := append(append([]any{}, code...), OpRet)
		return &Program{Constants: objConsts(), Types: types, Functions: []*Function{
			{Name: "<module>", MaxStack: 4, Code: asm(parts...)}, method("Animal.speak", 0), method("Dog.speak", 0),
			method("Dog.legs", 0), {Name: "lit", Code: asm(OpRet)}}}
	}
	ok := objTypes()
	broken := func(edit func(ts []TypeInfo)) []TypeInfo {
		ts := objTypes()
		edit(ts)
		return ts
	}
	cases := []struct {
		name string
		p    *Program
		want string
	}{
		{"type index 0", with(ok, OpNew, u32b(0), OpPop), "NEW at offset 0: type index 0 out of range"},
		{"type index past the table", with(ok, OpIsType, u32b(9), OpPop), "IS_TYPE at offset 0: type index 9 out of range"},
		{"NEW of an interface", with(ok, OpNew, u32b(3), OpPop), `NEW at offset 0 cannot use "Named", which is a interface`},
		{"GET_FIELD on a view", with(ok, OpPushNull, OpGetField, u32b(3), u16b(0), OpPop),
			`GET_FIELD at offset 1 cannot use "Named", which is a interface`},
		{"GET_PROP on a class", with(ok, OpPushNull, OpGetProp, u32b(1), u16b(0), OpPop),
			`GET_PROP at offset 1 cannot use "Animal", which is a class`},
		{"field slot", with(ok, OpPushNull, OpGetField, u32b(2), u16b(1), OpPop),
			`GET_FIELD at offset 1: field slot 1 out of range for "Dog", which has 1 fields`},
		{"view field slot", with(ok, OpPushNull, OpPushNull, OpSetProp, u32b(3), u16b(4)),
			`SET_PROP at offset 2: field slot 4 out of range for "Named", which has 1 fields`},
		{"vtable slot", with(ok, OpPushNull, OpInvokeVirtual, u32b(1), u16b(2), byte(0)),
			`INVOKE_VIRTUAL at offset 1: vtable slot 2 out of range for "Animal", which has 2`},
		{"view method slot", with(ok, OpPushNull, OpInvokeInterface, u32b(3), u16b(1), byte(0)),
			`INVOKE_INTERFACE at offset 1: method slot 1 out of range for "Named", which has 1 methods`},
		{"vtable entry past the function table", with(broken(func(ts []TypeInfo) { ts[1].Methods[0].FuncIndex = 99 })),
			`method "speak" points at function 99, out of range`},
		{"vtable entry without a receiver", with(broken(func(ts []TypeInfo) { ts[1].Methods[0].FuncIndex = 4 })),
			`method "speak" points at "lit", which does not take a receiver`},
		{"method slot past the vtable", with(broken(func(ts []TypeInfo) { ts[2].Methods[1].Slot = 2 })),
			`method "legs" has slot 2 but the vtable holds 2`},
		{"duplicate field slot", with(broken(func(ts []TypeInfo) { ts[4].Fields[1].Slot = 0 })),
			`field "name" has slot 0, but the 3 fields need slots 0 to 2, each once`},
		{"bad field repr", with(broken(func(ts []TypeInfo) { ts[1].Fields[0].Repr = 7 })), `field "name" has unknown repr 7`},
		{"unknown kind", with(broken(func(ts []TypeInfo) { ts[4].Kind = 9 })), "unknown kind 9"},
		{"inheritance cycle", with(broken(func(ts []TypeInfo) { ts[1].SuperIndex = 2 })), "inherits from itself"},
		{"interface extends", with(broken(func(ts []TypeInfo) { ts[3].SuperIndex = 1 })), "only a class can extend"},
		{"implements a class", with(broken(func(ts []TypeInfo) { ts[2].Interfaces = []uint32{1} })),
			"interface index 1 does not name an interface"},
		{"view method with a body", with(broken(func(ts []TypeInfo) { ts[3].Methods[0].FuncIndex = 1 })),
			`method "speak" of a view cannot have a body`},
	}
	for _, c := range cases {
		image, err := c.p.Marshal()
		if err != nil {
			t.Fatalf("%s: Marshal: %v", c.name, err)
		}
		if _, err := Unmarshal(image); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want it to mention %q", c.name, err, c.want)
		}
	}
}

func TestDisassemblerNamesTypesAndMembers(t *testing.T) {
	text := objProgram(t, newDog, OpInvokeVirtual, u32b(1), u16b(0), byte(0), OpPop,
		newLit, OpGetProp, u32b(3), u16b(0), OpPop).Disassemble()
	for _, want := range []string{
		"@1   class Animal  fields=[name:0 ptr]  methods=[speak:0 Animal.speak legs:1 abstract]  vtable=2",
		"@2   class Dog extends Animal  fields=[name:0 ptr]  methods=[speak:0 Dog.speak legs:1 Dog.legs]  vtable=2",
		"@3   interface Named  fields=[name:0 ptr]  methods=[speak:0 view]  vtable=1",
		"@4   object shape { tag; name; speak }",
		"NEW              @2         ; Dog",
		"SET_FIELD        @2, 0      ; Dog.name",
		"INVOKE_VIRTUAL   @1, 0, 0   ; Animal.speak",
		"GET_PROP         @3, 0      ; Named.name",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("disassembly is missing %q:\n%s", want, text)
		}
	}
}

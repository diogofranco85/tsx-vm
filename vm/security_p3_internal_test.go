package vm

import (
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Security P3 (integers and resource limits), internal regression tests.

// A panic that is not a runtime.Error (a stdlib helper panics with a string or
// an error value) must end the program with an InternalError, not the host.
func TestP3NonRuntimePanicIsInternalError(t *testing.T) {
	register(map[string]NativeFunc{
		"P3.panic": func(m *Machine, a []Value) (Value, error) { panic("boom from a stdlib helper") },
	}, false)
	nativeSigs["P3.panic"] = nativeSig{}
	defer delete(nativeSigs, "P3.panic")
	defer delete(builtinNatives, "P3.panic")
	p := load(t, nil, []NativeRef{{Name: "P3.panic"}},
		&Function{Name: "main", MaxStack: 1, Code: asm(OpCallNative, u32b(0), byte(0), OpRet)})
	err := RunWith(p, io.Discard, io.Discard, Options{})
	var ie *InternalError
	if !errors.As(err, &ie) {
		t.Fatalf("want an InternalError, got %v", err)
	}
}

// New must not build shapes x views itables up front (6000 x 6000 pointers
// would be 288 MB before the program ran a line).
func TestP3ItablesAreLazy(t *testing.T) {
	const n = 6000
	types := []TypeInfo{{Name: "<none>"}}
	for i := 0; i < n; i++ {
		types = append(types, TypeInfo{Name: "C", Kind: TypeClass}, TypeInfo{Name: "I", Kind: TypeInterface})
	}
	p := &Program{Types: types, Functions: []*Function{{Name: "main", Code: asm(OpRet)}}}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	m, err := New(p, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	if grew := int64(after.HeapAlloc) - int64(before.HeapAlloc); grew > 64<<20 {
		t.Fatalf("New allocated %d MB", grew>>20)
	}
	runtime.KeepAlive(m)
}

// A .tsvl whose program declares globals without types, or a type in a file
// the table lacks, is refused when read, and Link never panics.
func TestP3CraftedLibraryIsRefused(t *testing.T) {
	for name, mut := range map[string]func(p *Program){
		"globals without types": func(p *Program) { p.Globals = []string{"g"} },
		"type file out of range": func(p *Program) {
			p.Flags |= FlagDebugInfo
			p.Types = []TypeInfo{{Name: "<none>"}, {Name: "C", Kind: TypeClass, File: 9}}
		},
	} {
		lib := tinyLibrary()
		mut(lib.Prog)
		data, err := lib.Marshal()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := UnmarshalLibrary(data); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Link itself turns a panic into an error.
	lib := tinyLibrary()
	lib.Prog.Globals = []string{"g"}
	if err := (&Program{}).Link(lib, "x"); err == nil {
		t.Error("Link accepted a library with globals and no global types")
	}
}

// A 60000-class inheritance chain is checked in linear time.
func TestP3LongSuperChainIsLinear(t *testing.T) {
	const n = 60000
	types := []TypeInfo{{Name: "<none>"}}
	for i := 1; i <= n; i++ {
		types = append(types, TypeInfo{Name: "C", Kind: TypeClass, SuperIndex: uint32(i - 1)})
	}
	p := &Program{Types: types, Functions: []*Function{{Name: "main", Code: asm(OpRet)}}}
	start := time.Now()
	if err := p.validate(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
	p.Types[1].SuperIndex = n
	if err := p.validate(); err == nil || !strings.Contains(err.Error(), "inherits from itself") {
		t.Fatalf("cycle: %v", err)
	}
}

// describeVT renders a bounded text of a descriptor whose naive expansion is
// 255^6 nodes (1.8 GB).
func TestP3DescribeVTIsBounded(t *testing.T) {
	p := &Program{VTypes: []VTNode{{}, {Kind: VTNumber}}}
	prev := uint32(1)
	for i := 0; i < 7; i++ {
		list := make([]uint32, 255)
		for k := range list {
			list[k] = prev
		}
		p.VTypes = append(p.VTypes, VTNode{Kind: VTClosure, List: list})
		prev = uint32(len(p.VTypes) - 1)
	}
	if got := p.describeVT(prev); len(got) > 100_000 {
		t.Fatalf("%d bytes of description", len(got))
	}
}

// The verifier charges the locals it copies: 65535 locals and 20000 jump
// targets would be 1.3 billion state slots, over 5 GB, before this budget.
func TestP3VerifierWorkIsBounded(t *testing.T) {
	const jumps = 20000
	var code []byte
	for i := 0; i < jumps; i++ {
		code = append(code, asm(OpJump, u32b(5*(i+1)))...)
	}
	code = append(code, byte(OpRet))
	types := make([]uint32, 65535)
	for i := range types {
		types[i] = tAny
	}
	p := craftBase()
	p.Functions = []*Function{{Name: "<module>", LocalCount: 65535, LocalTypes: types, MaxStack: 1, Code: code}}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err := Verify(p)
	runtime.ReadMemStats(&after)
	if err == nil || !strings.Contains(err.Error(), "too costly") {
		t.Fatalf("got %v", err)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<30 {
		t.Fatalf("allocated %d MB", grew>>20)
	}
}

// 3000 nested handlers over a long jump chain with 2000 locals.
func TestP3VerifierHandlerWorkIsBounded(t *testing.T) {
	const n = 3000
	var code []byte
	for i := 0; i < n; i++ {
		code = append(code, asm(OpJump, u32b(5*(i+1)))...)
	}
	code = append(code, byte(OpRet), byte(OpRet))
	var hs []Handler
	for i := n - 1; i >= 0; i-- { // the inner range first
		hs = append(hs, Handler{StartPC: uint32(5 * i), EndPC: uint32(5 * n), HandlerPC: uint32(5*n + 1)})
	}
	types := make([]uint32, 2000)
	for i := range types {
		types[i] = tAny
	}
	p := craftBase()
	p.Functions = []*Function{{Name: "<module>", LocalCount: 2000, LocalTypes: types, MaxStack: 1, Code: code, Handlers: hs}}
	start := time.Now()
	err := Verify(p)
	if err == nil || !strings.Contains(err.Error(), "too costly") {
		t.Fatalf("got %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
}

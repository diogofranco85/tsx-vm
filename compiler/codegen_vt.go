package compiler

import (
	"fmt"
	"sort"
	"strconv"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Type declarations for the bytecode verifier (bytecode v11, spec/bytecode.md,
// "Verification"). The checker's types are lowered to descriptors of the
// program's VTypes table; the VM never reads them except to verify.

// vt returns the descriptor index of t; 0 is "no value" (void). Anything the
// descriptors cannot say (`$any`, the library's placeholders) is Top.
func (g *gen) vt(t Type) uint32 {
	if t == TypeVoid {
		return 0
	}
	if t.IsNullable() {
		return g.vtUnion([]uint32{g.vt(t.NonNull()), g.vtNode(vm.VTNode{Kind: vm.VTNull})})
	}
	switch {
	case t == TypeNumber:
		return g.vtNode(vm.VTNode{Kind: vm.VTNumber})
	case t == TypeI32:
		return g.vtNode(vm.VTNode{Kind: vm.VTI32})
	case t == TypeI64:
		return g.vtNode(vm.VTNode{Kind: vm.VTI64})
	case t == TypeBigInt:
		return g.vtNode(vm.VTNode{Kind: vm.VTBigint})
	case t == TypeBool:
		return g.vtNode(vm.VTNode{Kind: vm.VTBool})
	case t == TypeString:
		return g.vtNode(vm.VTNode{Kind: vm.VTString})
	case t == TypeNull:
		return g.vtNode(vm.VTNode{Kind: vm.VTNull})
	case t.IsLiteral():
		return g.vt(t.litBase())
	case t.IsUnion():
		var ms []uint32
		for _, m := range t.Members() {
			ms = append(ms, g.vt(m))
		}
		return g.vtUnion(ms)
	case t.IsArray():
		return g.vtNode(vm.VTNode{Kind: vm.VTArray, Elem: g.vtValue(t.Elem())})
	case t.IsTuple():
		var ms []uint32
		for _, e := range t.TupleElems() {
			ms = append(ms, g.vt(e))
		}
		return g.vtNode(vm.VTNode{Kind: vm.VTArray, Elem: g.vtUnion(ms)})
	case t.IsPromise():
		return g.vtNode(vm.VTNode{Kind: vm.VTPromise, Elem: g.vt(t.Elem())})
	case t.IsFunc():
		ps := make([]uint32, 0, len(t.Params()))
		for _, p := range t.Params() {
			ps = append(ps, g.vtValue(p))
		}
		return g.vtNode(vm.VTNode{Kind: vm.VTClosure, List: ps, Elem: g.vt(t.Result())})
	case t.IsClass() || t.IsObject():
		return g.vtNode(vm.VTNode{Kind: vm.VTObject, Type: uint32(g.typeIndex(t))})
	}
	return g.vtTop()
}

// vtValue is vt for a place that holds a value: void becomes Top.
func (g *gen) vtValue(t Type) uint32 {
	if v := g.vt(t); v != 0 {
		return v
	}
	return g.vtTop()
}

func (g *gen) vtTop() uint32 { return g.vtNode(vm.VTNode{Kind: vm.VTTop}) }

// vtNode interns a descriptor.
func (g *gen) vtNode(n vm.VTNode) uint32 {
	if len(g.vtypes) == 0 {
		g.vtypes = []vm.VTNode{{}}
		g.vtIdx = map[string]uint32{}
	}
	var buf [48]byte
	key := vtKeyBytes(buf[:0], n)
	if id, ok := g.vtIdx[string(key)]; ok {
		return id
	}
	id := uint32(len(g.vtypes))
	g.vtypes = append(g.vtypes, n)
	g.vtIdx[string(key)] = id
	return id
}

func vtKey(n vm.VTNode) string { return string(vtKeyBytes(nil, n)) }

// vtKeyBytes appends the key to b; a map lookup of string(b) does not allocate.
func vtKeyBytes(b []byte, n vm.VTNode) []byte {
	b = strconv.AppendInt(b, int64(n.Kind), 10)
	b = append(b, '/')
	b = strconv.AppendUint(b, uint64(n.Type), 10)
	b = append(b, '/')
	b = strconv.AppendUint(b, uint64(n.Elem), 10)
	for _, c := range n.List {
		b = append(b, ',')
		b = strconv.AppendUint(b, uint64(c), 10)
	}
	return b
}

// vtUnion is the union of descriptors, flattened and deduplicated; Top
// absorbs everything.
func (g *gen) vtUnion(ms []uint32) uint32 {
	var flat []uint32
	seen := map[uint32]bool{}
	var add func(m uint32)
	add = func(m uint32) {
		switch n := g.vtypes[m]; {
		case m == 0:
		case n.Kind == vm.VTUnion:
			for _, c := range n.List {
				add(c)
			}
		case !seen[m]:
			seen[m] = true
			flat = append(flat, m)
		}
	}
	for _, m := range ms {
		if m != 0 && g.vtypes[m].Kind == vm.VTTop {
			return m
		}
		add(m)
	}
	sort.Slice(flat, func(i, j int) bool { return flat[i] < flat[j] })
	switch len(flat) {
	case 0:
		return g.vtTop()
	case 1:
		return flat[0]
	}
	return g.vtNode(vm.VTNode{Kind: vm.VTUnion, List: flat})
}

// hint records the declared type of the array, Promise or yielded value the
// instruction about to be emitted produces.
func (g *gen) hint(t uint32) {
	g.hints = append(g.hints, vm.Hint{PC: uint32(len(g.code)), VT: t})
}

// slotType is the declared type of local slot s: a cell's descriptor for a
// variable that lives in a cell. A slot nothing declared is Top (a scratch
// slot; the verifier tracks what is stored in it).
func (g *gen) localTypes(fn *FuncDecl, sig Signature, locals int) []uint32 {
	out := make([]uint32, locals)
	for i := range out {
		out[i] = g.vtTop()
	}
	for i := range fn.Params {
		if i < len(sig.Params) {
			out[i] = g.vtValue(sig.Params[i])
		}
	}
	for slot := range out {
		sym := g.declared[slot]
		if sym == nil {
			continue
		}
		out[slot] = g.cellOf(g.vtValue(sym.Type), sym.isCell())
	}
	return out
}

func nativeKey(name string, argc int, params []uint32, result uint32) string {
	return fmt.Sprintf("%s/%d/%v/%d", name, argc, params, result)
}

// finishTypes declares the globals and hands the descriptor table to the
// program. It runs before the type table is copied, because lowering a type
// may add entries to it.
func (g *gen) finishTypes() {
	g.vtTop()
	g.prog.GlobalTypes = make([]uint32, len(g.info.Globals))
	for i := range g.prog.GlobalTypes {
		t := g.vtTop()
		if i < len(g.info.GlobalSyms) && g.info.GlobalSyms[i] != nil {
			t = g.vtValue(g.info.GlobalSyms[i].Type)
		}
		g.prog.GlobalTypes[i] = t
		if i < len(g.info.GlobalSyms) && g.info.GlobalSyms[i] != nil && g.info.GlobalSyms[i].linked != "" {
			sym := g.info.GlobalSyms[i]
			g.prog.GlobalStubs = append(g.prog.GlobalStubs, vm.GlobalStub{Index: uint32(i), Lib: sym.linked, Name: sym.Name})
		}
	}
	g.prog.VTypes = g.vtypes
}

// methodSig is a method's type without its receiver, as a closure descriptor.
func (g *gen) methodSig(t Type) uint32 {
	if t.IsFunc() {
		return g.vt(t)
	}
	return g.vtNode(vm.VTNode{Kind: vm.VTClosure, Elem: 0})
}

// cellOf wraps t in a cell descriptor for a variable that lives in a cell.
func (g *gen) cellOf(t uint32, cell bool) uint32 {
	if !cell {
		return t
	}
	return g.vtNode(vm.VTNode{Kind: vm.VTCell, Elem: t})
}

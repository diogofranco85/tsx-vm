package vm

import (
	"fmt"
)

// Verify proves that a program is safe to run without the checks the
// interpreter leaves out (spec/bytecode.md, "Verification"). It repeats the
// loader's structural validation, checks every declaration, and then runs an
// abstract interpretation of each function over its control-flow graph: the
// operand stack height and the abstract type of every stack slot and local
// at every instruction. It is iterative (a worklist), so deep code never
// recurses on the host stack.
//
// A failure names the function, the offset and the opcode:
//
//	verify: function "foo" at 0x1a (ADD_NUM): operand 2 is string, expected number
func Verify(p *Program) error {
	if err := p.validate(); err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	v, err := newVerifier(p)
	if err != nil {
		return fmt.Errorf("verify: %w", err)
	}
	if e := p.Functions[p.Entry]; e.Gen {
		return fmt.Errorf("verify: the entry function %q is a generator body", e.Name)
	}
	for _, f := range p.Functions {
		f.expect = nil // a re-verified function is stamped afresh
	}
	for i, f := range p.Functions {
		if err := v.function(i, f); err != nil {
			return err
		}
	}
	return nil
}

type verifier struct {
	p *Program
	a *arena
	// canon maps a descriptor of the program to its arena type.
	canon []uint32
	// bySlot finds a field or a method by its slot, per type.
	fieldAt  []map[uint16]uint32
	methodAt []map[uint16]uint32
}

func newVerifier(p *Program) (*verifier, error) {
	if len(p.VTypes) == 0 {
		return nil, fmt.Errorf("the program carries no type declarations (bytecode v11 or later is required)")
	}
	if err := p.validateVTypes(); err != nil {
		return nil, err
	}
	v := &verifier{p: p, a: newArena(p.Types)}
	v.canon = make([]uint32, len(p.VTypes))
	for i := 1; i < len(p.VTypes); i++ {
		n := p.VTypes[i]
		switch n.Kind {
		case VTUnion:
			ms := make([]uint32, len(n.List))
			for k, c := range n.List {
				ms[k] = v.canon[c]
			}
			v.canon[i] = v.a.union(ms)
		case VTClosure:
			ps := make([]uint32, len(n.List))
			for k, c := range n.List {
				ps[k] = v.canon[c]
			}
			v.canon[i] = v.a.intern(VTNode{Kind: VTClosure, List: ps, Elem: v.canon[n.Elem]})
		case VTArray, VTCell, VTPromise:
			v.canon[i] = v.a.intern(VTNode{Kind: n.Kind, Elem: v.canon[n.Elem]})
		case VTObject:
			v.canon[i] = v.a.intern(VTNode{Kind: VTObject, Type: n.Type})
		default:
			v.canon[i] = v.a.intern(VTNode{Kind: n.Kind})
		}
	}
	if err := v.checkDeclarations(); err != nil {
		return nil, err
	}
	if v.a.spent {
		return nil, fmt.Errorf("the program's type declarations make the verifier compare more than %d type pairs; it is rejected as too costly to verify", maxOverlapWork)
	}
	v.fieldAt = make([]map[uint16]uint32, len(p.Types))
	v.methodAt = make([]map[uint16]uint32, len(p.Types))
	for i, t := range p.Types {
		v.fieldAt[i] = make(map[uint16]uint32, len(t.Fields))
		for _, f := range t.Fields {
			v.fieldAt[i][f.Slot] = v.canon[f.VT]
		}
		v.methodAt[i] = make(map[uint16]uint32, len(t.Methods))
		for _, m := range t.Methods {
			v.methodAt[i][m.Slot] = v.canon[m.Sig]
		}
	}
	return v, nil
}

// checkDeclarations validates every declaration the instructions rely on:
// each is present, names a descriptor, and agrees with the code it
// describes.
func (v *verifier) checkDeclarations() error {
	p, a := v.p, v.a
	value := func(i uint32, what string) error {
		if i == 0 || int(i) >= len(p.VTypes) {
			return fmt.Errorf("%s declares type %d, which is not a value type", what, i)
		}
		return nil
	}
	if len(p.GlobalTypes) != len(p.Globals) {
		return fmt.Errorf("the global table declares %d type(s) for %d global(s)", len(p.GlobalTypes), len(p.Globals))
	}
	for i, t := range p.GlobalTypes {
		if err := value(t, fmt.Sprintf("global %q", p.Globals[i])); err != nil {
			return err
		}
	}
	for _, f := range p.Functions {
		what := fmt.Sprintf("function %q", f.Name)
		if len(f.LocalTypes) != int(f.LocalCount) {
			return fmt.Errorf("%s declares %d local type(s) for %d slot(s)", what, len(f.LocalTypes), f.LocalCount)
		}
		if f.ParamCount > f.LocalCount {
			return fmt.Errorf("%s has %d parameter(s) but only %d local slot(s)", what, f.ParamCount, f.LocalCount)
		}
		for k, t := range f.LocalTypes {
			if err := value(t, fmt.Sprintf("%s local %d", what, k)); err != nil {
				return err
			}
		}
		if int(f.Result) >= len(p.VTypes) {
			return fmt.Errorf("%s declares result type %d, out of range", what, f.Result)
		}
		if f.Gen && f.Async {
			return fmt.Errorf("%s is both async and a generator body", what)
		}
		for k, u := range f.Upvalues {
			if err := value(u.VT, fmt.Sprintf("%s upvalue %d", what, k)); err != nil {
				return err
			}
		}
		last := -1
		for _, h := range f.Hints {
			if int(h.PC) >= len(f.Code) || int(h.PC) <= last || h.VT == 0 || int(h.VT) >= len(p.VTypes) {
				return fmt.Errorf("%s has a malformed type hint at %d", what, h.PC)
			}
			last = int(h.PC)
		}
	}
	for i := 1; i < len(p.Types); i++ {
		t := p.Types[i]
		for _, f := range t.Fields {
			if err := value(f.VT, fmt.Sprintf("field %s.%s", t.Name, f.Name)); err != nil {
				return err
			}
		}
		for _, m := range t.Methods {
			what := fmt.Sprintf("method %s.%s", t.Name, m.Name)
			if err := value(m.Sig, what); err != nil {
				return err
			}
			if p.VTypes[m.Sig].Kind != VTClosure {
				return fmt.Errorf("%s declares signature %s, which is not a function type", what, p.vtString(m.Sig))
			}
			if m.FuncIndex == 0 {
				continue
			}
			fn := p.Functions[m.FuncIndex]
			if fn.Gen {
				return fmt.Errorf("%s is implemented by %q, a generator body, which only GEN_RESUME may run", what, fn.Name)
			}
			sig := a.nodes[v.canon[m.Sig]]
			if fn.ParamCount == 0 || len(sig.List) != int(fn.ParamCount)-1 {
				return fmt.Errorf("%s declares %d parameter(s) but its function %q takes %d besides the receiver",
					what, len(sig.List), fn.Name, int(fn.ParamCount)-1)
			}
			for k, pt := range sig.List {
				if !a.overlap(pt, uncell(a, v.canon[fn.LocalTypes[k+1]])) {
					return fmt.Errorf("%s: parameter %d is declared %s but its function takes %s",
						what, k+1, a.text(pt), a.text(uncell(a, v.canon[fn.LocalTypes[k+1]])))
				}
			}
			// What the call leaves on the stack is decided by the callee at
			// run time, and INVOKE_* trusts this signature: it must be the
			// function's own result, exactly.
			if got := v.callResult(fn); sig.Elem != got {
				return fmt.Errorf("%s declares the result %s but its function %q returns %s", what, a.text(sig.Elem), fn.Name, a.text(got))
			}
		}
	}
	if err := v.checkOverrides(); err != nil {
		return err
	}
	for i, n := range p.Natives {
		what := fmt.Sprintf("native %q", n.Name)
		if len(n.Params) != int(n.ArgCount) {
			return fmt.Errorf("%s (entry %d) declares %d parameter type(s) for %d argument(s)", what, i, len(n.Params), n.ArgCount)
		}
		for k, t := range n.Params {
			if err := value(t, fmt.Sprintf("%s parameter %d", what, k+1)); err != nil {
				return err
			}
		}
		if int(n.Result) >= len(p.VTypes) {
			return fmt.Errorf("%s declares result type %d, out of range", what, n.Result)
		}
		if n.IsAsync && (n.Result == 0 || a.mask[v.canon[n.Result]]&(1<<VTPromise|1<<VTTop) == 0) {
			return fmt.Errorf("%s is async but does not declare a Promise result", what)
		}
	}
	return nil
}

// uncell is the argument a parameter takes: the variable, not the cell that
// may replace it in the callee's slot.
func uncell(a *arena, t uint32) uint32 {
	if a.only(t, VTCell) {
		return a.nodes[t].Elem
	}
	return t
}

// callResult is what calling fn leaves on the stack: its result, or the
// Promise an async function's frame settles.
func (v *verifier) callResult(fn *Function) uint32 {
	r := v.canon[fn.Result]
	if fn.Async {
		return v.a.intern(VTNode{Kind: VTPromise, Elem: r})
	}
	return r
}

// checkOverrides requires a method that fills a slot a base class already
// has to take the same number of parameters and leave the same number of
// values: INVOKE_VIRTUAL checks the call against the receiver's static type
// and runs whichever implementation the object's class has in that slot.
func (v *verifier) checkOverrides() error {
	p, a := v.p, v.a
	for i := 1; i < len(p.Types); i++ {
		t := p.Types[i]
		if t.Kind != TypeClass {
			continue
		}
		for _, m := range t.Methods {
			seen := 0
			for sup := t.SuperIndex; sup != 0 && int(sup) < len(p.Types) && seen <= len(p.Types); sup = p.Types[sup].SuperIndex {
				seen++
				for _, bm := range p.Types[sup].Methods {
					if bm.Slot != m.Slot {
						continue
					}
					mn, bn := a.nodes[v.canon[m.Sig]], a.nodes[v.canon[bm.Sig]]
					if len(mn.List) != len(bn.List) || (mn.Elem == 0) != (bn.Elem == 0) {
						return fmt.Errorf("method %s.%s (slot %d) overrides %s.%s with a different signature: %s against %s",
							t.Name, m.Name, m.Slot, p.Types[sup].Name, bm.Name, a.text(v.canon[m.Sig]), a.text(v.canon[bm.Sig]))
					}
				}
			}
		}
	}
	return nil
}

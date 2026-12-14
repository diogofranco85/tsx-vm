package vm

import (
	"fmt"
	"strconv"
	"strings"
)

// VTKind is the kind of a verifier type descriptor (bytecode v11): the
// declared type the compiler proved for a local, a field, a global, a
// native's parameter or a function's result. The verifier (verify_types.go)
// checks every instruction against these declarations; the interpreter never
// reads them.
type VTKind byte

// Descriptor kinds. Top is the type of `$any`, the standard library's
// escape hatch: a value of unknown kind, accepted wherever a kind is
// required (the interpreter's checked readers still trap a wrong kind).
const (
	VTTop VTKind = iota
	VTNull
	VTNumber
	VTI32
	VTI64
	VTBool
	VTString
	VTBigint
	VTArray   // Elem
	VTObject  // Type: a type table index, 0 meaning any object
	VTClosure // List: parameters, Elem: result (0 = void)
	VTUnion   // List: two or more members, none a union or Top
	VTPromise // Elem: the value it settles with (0 = void)
	VTCell    // Elem: the variable it holds
	VTBytes
	VTGen
	vtKinds
)

var vtKindNames = [...]string{"any", "null", "number", "i32", "i64", "boolean", "string", "bigint",
	"array", "object", "function", "union", "promise", "cell", "bytes", "generator"}

// VTNode is one descriptor of Program.VTypes. Index 0 is reserved and means
// "no value" (a void result); a child always has a smaller index than its
// parent, so a descriptor is a finite tree and every walk over it ends.
type VTNode struct {
	Kind VTKind
	Type uint32   // VTObject
	Elem uint32   // VTArray, VTPromise, VTCell, VTClosure (the result)
	List []uint32 // VTClosure (parameters), VTUnion (members)
}

// maxVTList bounds a closure's parameters and a union's members.
const maxVTList = 255

// validateVTypes checks the descriptor table: known kinds, children before
// parents, type indices in range, a union made of two or more plain members.
func (p *Program) validateVTypes() error {
	for i, n := range p.VTypes {
		if i == 0 {
			continue
		}
		if n.Kind >= vtKinds {
			return fmt.Errorf("type descriptor %d has unknown kind %d", i, n.Kind)
		}
		child := func(c uint32, what string) error {
			if c >= uint32(i) {
				return fmt.Errorf("type descriptor %d: %s %d is not an earlier descriptor", i, what, c)
			}
			return nil
		}
		switch n.Kind {
		case VTObject:
			if int(n.Type) >= len(p.Types) {
				return fmt.Errorf("type descriptor %d: object type %d out of range", i, n.Type)
			}
		case VTArray, VTCell:
			if n.Elem == 0 {
				return fmt.Errorf("type descriptor %d: a %s of no value", i, vtKindNames[n.Kind])
			}
			if err := child(n.Elem, "element"); err != nil {
				return err
			}
		case VTPromise:
			if err := child(n.Elem, "result"); err != nil {
				return err
			}
		case VTClosure:
			if len(n.List) > maxVTList {
				return fmt.Errorf("type descriptor %d: %d parameters", i, len(n.List))
			}
			if err := child(n.Elem, "result"); err != nil {
				return err
			}
			for _, c := range n.List {
				if c == 0 {
					return fmt.Errorf("type descriptor %d: a parameter of no value", i)
				}
				if err := child(c, "parameter"); err != nil {
					return err
				}
			}
		case VTUnion:
			if len(n.List) < 2 || len(n.List) > maxVTList {
				return fmt.Errorf("type descriptor %d: a union of %d members", i, len(n.List))
			}
			for _, c := range n.List {
				if err := child(c, "member"); err != nil {
					return err
				}
				if c == 0 || p.VTypes[c].Kind == VTUnion || p.VTypes[c].Kind == VTTop {
					return fmt.Errorf("type descriptor %d: member %d is void, a union or any", i, c)
				}
			}
		}
	}
	return nil
}

// vtString renders a descriptor for diagnostics and the disassembler.
func (p *Program) vtString(i uint32) string {
	return vtText(p.VTypes, p.Types, i, 0)
}

func vtText(vts []VTNode, types []TypeInfo, i uint32, depth int) string {
	budget := maxVTTextNodes
	return vtTextN(vts, types, i, depth, &budget)
}

// maxVTTextNodes bounds the descriptors one rendering visits: a descriptor
// can list 255 children, each with 255 more, so depth alone does not bound
// the output of an image built to make `tsv disasm` or a diagnostic huge.
const maxVTTextNodes = 200

func vtTextN(vts []VTNode, types []TypeInfo, i uint32, depth int, budget *int) string {
	if i == 0 {
		return "void"
	}
	if *budget--; *budget < 0 || int(i) >= len(vts) || depth > 8 {
		return "…"
	}
	n := vts[i]
	switch n.Kind {
	case VTArray:
		return vtTextN(vts, types, n.Elem, depth+1, budget) + "[]"
	case VTCell:
		return "cell<" + vtTextN(vts, types, n.Elem, depth+1, budget) + ">"
	case VTPromise:
		return "Promise<" + vtTextN(vts, types, n.Elem, depth+1, budget) + ">"
	case VTObject:
		if n.Type == 0 || int(n.Type) >= len(types) {
			return "object"
		}
		return types[n.Type].Name
	case VTClosure:
		parts := make([]string, len(n.List))
		for k, c := range n.List {
			parts[k] = vtTextN(vts, types, c, depth+1, budget)
		}
		return "(" + strings.Join(parts, ", ") + ") => " + vtTextN(vts, types, n.Elem, depth+1, budget)
	case VTUnion:
		parts := make([]string, len(n.List))
		for k, c := range n.List {
			parts[k] = vtTextN(vts, types, c, depth+1, budget)
		}
		return strings.Join(parts, " | ")
	}
	if int(n.Kind) < len(vtKindNames) {
		return vtKindNames[n.Kind]
	}
	return "kind" + strconv.Itoa(int(n.Kind))
}

// writeTypeInfo appends the verification table (version 11): the descriptor
// table, then the declarations that point into it.
func (p *Program) writeTypeInfo(w *writer) {
	w.u32(uint32(len(p.VTypes)))
	for _, n := range p.VTypes {
		w.u8(byte(n.Kind))
		w.u32(n.Type)
		w.u32(n.Elem)
		w.u32(uint32(len(n.List)))
		for _, c := range n.List {
			w.u32(c)
		}
	}
	w.vec32(p.GlobalTypes)
	for _, t := range p.Types {
		fields := make([]uint32, len(t.Fields))
		for i, f := range t.Fields {
			fields[i] = f.VT
		}
		sigs := make([]uint32, len(t.Methods))
		for i, m := range t.Methods {
			sigs[i] = m.Sig
		}
		w.vec32(fields)
		w.vec32(sigs)
	}
	for _, f := range p.Functions {
		w.vec32(f.LocalTypes)
		w.u32(f.Result)
		ups := make([]uint32, len(f.Upvalues))
		for i, u := range f.Upvalues {
			ups[i] = u.VT
		}
		w.vec32(ups)
		w.u32(uint32(len(f.Hints)))
		for _, h := range f.Hints {
			w.u32(h.PC)
			w.u32(h.VT)
		}
	}
	for _, n := range p.Natives {
		w.vec32(n.Params)
		w.u32(n.Result)
	}
}

func (w *writer) vec32(v []uint32) {
	w.u32(uint32(len(v)))
	for _, x := range v {
		w.u32(x)
	}
}

func (r *reader) vec32() ([]uint32, error) {
	n, err := r.count(4)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	out := make([]uint32, n)
	for i := range out {
		if out[i], err = r.u32(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// readTypeInfo reads what writeTypeInfo wrote into p, whose tables are
// already loaded. A declaration vector is either empty (an image without
// declarations, which Verify refuses) or exactly as long as what it
// describes.
func (p *Program) readTypeInfo(r *reader) error {
	n, err := r.count(13)
	if err != nil {
		return fmt.Errorf("reading type descriptor count: %w", err)
	}
	for i := 0; i < n; i++ {
		var d VTNode
		k, err := r.u8()
		if err != nil {
			return err
		}
		d.Kind = VTKind(k)
		if d.Type, err = r.u32(); err != nil {
			return err
		}
		if d.Elem, err = r.u32(); err != nil {
			return err
		}
		if d.List, err = r.vec32(); err != nil {
			return err
		}
		p.VTypes = append(p.VTypes, d)
	}
	exact := func(got []uint32, want int, what string) error {
		if len(got) != 0 && len(got) != want {
			return fmt.Errorf("%s declares %d type(s), expected %d", what, len(got), want)
		}
		return nil
	}
	if p.GlobalTypes, err = r.vec32(); err != nil {
		return err
	}
	if err := exact(p.GlobalTypes, len(p.Globals), "the global table"); err != nil {
		return err
	}
	for i := range p.Types {
		t := &p.Types[i]
		fields, err := r.vec32()
		if err != nil {
			return err
		}
		sigs, err := r.vec32()
		if err != nil {
			return err
		}
		if err := exact(fields, len(t.Fields), fmt.Sprintf("type %d fields", i)); err != nil {
			return err
		}
		if err := exact(sigs, len(t.Methods), fmt.Sprintf("type %d methods", i)); err != nil {
			return err
		}
		for k, v := range fields {
			t.Fields[k].VT = v
		}
		for k, v := range sigs {
			t.Methods[k].Sig = v
		}
	}
	for i, f := range p.Functions {
		if f.LocalTypes, err = r.vec32(); err != nil {
			return err
		}
		if err := exact(f.LocalTypes, int(f.LocalCount), fmt.Sprintf("function %d locals", i)); err != nil {
			return err
		}
		if f.Result, err = r.u32(); err != nil {
			return err
		}
		ups, err := r.vec32()
		if err != nil {
			return err
		}
		if err := exact(ups, len(f.Upvalues), fmt.Sprintf("function %d upvalues", i)); err != nil {
			return err
		}
		for k, v := range ups {
			f.Upvalues[k].VT = v
		}
		nh, err := r.count(8)
		if err != nil {
			return err
		}
		for k := 0; k < nh; k++ {
			var h Hint
			if h.PC, err = r.u32(); err != nil {
				return err
			}
			if h.VT, err = r.u32(); err != nil {
				return err
			}
			f.Hints = append(f.Hints, h)
		}
	}
	for i := range p.Natives {
		nat := &p.Natives[i]
		if nat.Params, err = r.vec32(); err != nil {
			return err
		}
		if err := exact(nat.Params, int(nat.ArgCount), fmt.Sprintf("native %d", i)); err != nil {
			return err
		}
		if nat.Result, err = r.u32(); err != nil {
			return err
		}
	}
	return nil
}

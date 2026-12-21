package vm

import (
	"fmt"
	"math"
	"sort"
)

// Split is the inverse of linking (stage 55b, spec/stage55b-plan.md): a program
// compiled in unit mode becomes one Library (a unit) per id of units. A unit
// holds what its module owns, a copy of what has no owner (generic instances,
// helpers), and a stub for every item of another unit it refers to; the stubs
// are listed in Library.Foreign by (unit, key). Every table of a unit is
// numbered in the order the walk meets its items, starting from the init and
// the owned items sorted by key, so a unit's bytes depend only on its code.
// Function 0 of a unit is its init, so no method points at it (index 0 means
// abstract).

// Carry says which unit already carries a copy (a generic instance, a helper),
// by CarryKey. A unit that needs a copy a unit it depends on carries refers to
// that one instead of carrying its own: a chain of generic instances reached
// through field types would otherwise be carried again by every unit.
type Carry func(kind ForeignKind, key string) (unit string, ok bool)

// Split builds the units named by units from p, whose items m classifies. The
// units are cut in the order given; carry, when set, tells for each one which
// copies units it depends on carry (done holds the units already cut).
func Split(p *Program, m *UnitMap, units []string, carry func(unit string, done map[string]*Library) Carry) (res map[string]*Library, err error) {
	if len(m.Funcs) != len(p.Functions) || len(m.Types) != len(p.Types) || len(m.Globals) != len(p.Globals) {
		return nil, fmt.Errorf("the unit map does not fit the program")
	}
	meta := map[uint32]*ClassMeta{}
	for i := range p.Classes {
		meta[p.Classes[i].Type] = &p.Classes[i]
	}
	// What each unit owns, found once (not once per unit).
	isInit := map[uint32]bool{}
	for _, i := range m.AllInits {
		isInit[i] = true
	}
	owned := map[string]*ownedItems{}
	for _, u := range units {
		owned[u] = &ownedItems{}
	}
	for i, r := range m.Funcs {
		if o := owned[r.Unit]; o != nil && !r.Copy && !isInit[uint32(i)] {
			o.funcs = append(o.funcs, uint32(i))
		}
	}
	for i, r := range m.Types {
		if o := owned[r.Unit]; o != nil && i > 0 && !r.Copy {
			o.types = append(o.types, uint32(i))
		}
	}
	for i, r := range m.Globals {
		if o := owned[r.Unit]; o != nil && !r.Copy {
			o.globals = append(o.globals, uint32(i))
		}
	}
	res = map[string]*Library{}
	digests := map[uint32]string{}
	for _, u := range units {
		var c Carry
		if carry != nil {
			c = carry(u, res)
		}
		lib, err := splitUnit(p, m, meta, u, owned[u], c, digests)
		if err != nil {
			return nil, fmt.Errorf("splitting unit %s: %w", u, err)
		}
		res[u] = lib
	}
	return res, nil
}

type splitter struct {
	p    *Program
	m    *UnitMap
	meta map[uint32]*ClassMeta
	unit string
	// carry: the copies other units carry.
	carry   Carry
	digests map[uint32]string // layout digests, shared by the units of one split
	out     *Program
	lib     *Library

	files, consts, natives, vts, types, funcs, globals map[uint32]uint32
	constAt, nativeAt, vtAt, fileAt                    map[string]uint32

	fnQ, tyQ []uint32 // old indices whose body or layout is still to copy
	patched  map[uint32]*Function
	idx      *idxMap
}

// ownedItems are the old indices of what a unit owns.
type ownedItems struct{ funcs, types, globals []uint32 }

func splitUnit(p *Program, m *UnitMap, meta map[uint32]*ClassMeta, unit string, own *ownedItems, carry Carry, digests map[uint32]string) (lib *Library, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("malformed program (%v)", r)
		}
	}()
	s := &splitter{p: p, m: m, meta: meta, unit: unit, carry: carry, digests: digests,
		files: map[uint32]uint32{}, consts: map[uint32]uint32{}, natives: map[uint32]uint32{}, vts: map[uint32]uint32{},
		types: map[uint32]uint32{}, funcs: map[uint32]uint32{}, globals: map[uint32]uint32{},
		constAt: map[string]uint32{}, nativeAt: map[string]uint32{}, vtAt: map[string]uint32{}, fileAt: map[string]uint32{},
		patched: map[uint32]*Function{}}
	s.out = &Program{Flags: p.Flags &^ FlagLibrary, Files: []string{""}, VTypes: []VTNode{{}}, Types: []TypeInfo{p.Types[0]},
		Functions: []*Function{nil}}
	s.lib = &Library{Name: unit, Init: 0, Prog: s.out}
	s.idx = &idxMap{Const: s.constant, Global: s.global, Func: s.fn, Native: s.native, Type: s.typ,
		File: s.file, VT: s.vt}

	// The init, joined from the module inits of the unit (the standard
	// modules all belong to one unit).
	var inits []*Function
	var parts [][]uint32 // the closures made by each init
	for _, i := range m.AllInits {
		if r := m.Funcs[i]; r.Unit == unit {
			inits = append(inits, p.Functions[i])
			ts, err := closureTargets(p.Functions[i].Code)
			if err != nil {
				return nil, err
			}
			parts = append(parts, ts)
		}
	}
	if len(inits) == 0 { // a unit with no top-level code (the standard unit of a program that imports none)
		inits = append(inits, &Function{Name: InitStub, Code: []byte{byte(OpRet)}})
		parts = append(parts, nil)
	}
	init := inits[0]
	if len(inits) > 1 {
		var bases []uint16
		if init, bases, err = concatInits(InitStub, inits); err != nil {
			return nil, err
		}
		for k, ts := range parts {
			for _, t := range ts {
				c := *p.Functions[t]
				c.Upvalues = append([]Upvalue(nil), c.Upvalues...)
				if err := rebaseCaptures(&c, bases[k]); err != nil {
					return nil, err
				}
				s.patched[t] = &c
			}
		}
	}
	g, err := s.idx.function(init)
	if err != nil {
		return nil, err
	}
	s.out.Functions[0] = g

	// What the unit owns, in key order.
	fs, ts, gs := own.funcs, own.types, own.globals
	byKey := func(refs []UnitRef, xs []uint32) {
		sort.SliceStable(xs, func(a, b int) bool { return refs[xs[a]].Key < refs[xs[b]].Key })
	}
	byKey(m.Types, ts)
	byKey(m.Globals, gs)
	byKey(m.Funcs, fs)
	for _, t := range ts {
		s.typ(t)
	}
	for _, x := range gs {
		s.global(x)
	}
	for _, f := range fs {
		s.fn(f)
	}
	if err := s.drain(); err != nil {
		return nil, err
	}
	s.out.Entry = 0
	if err := s.lib.checkSplit(); err != nil {
		return nil, err
	}
	return s.lib, nil
}

// drain copies the bodies and layouts the walk has met until none is left.
func (s *splitter) drain() error {
	for len(s.fnQ) > 0 || len(s.tyQ) > 0 {
		if len(s.tyQ) > 0 {
			old := s.tyQ[0]
			s.tyQ = s.tyQ[1:]
			s.fillType(old)
			continue
		}
		old := s.fnQ[0]
		s.fnQ = s.fnQ[1:]
		f := s.patched[old]
		if f == nil {
			f = s.p.Functions[old]
		}
		g, err := s.idx.function(f)
		if err != nil {
			return fmt.Errorf("function %q: %w", f.Name, err)
		}
		s.out.Functions[s.funcs[old]] = g
	}
	return nil
}

// ref is the owner of an item as this unit sees it: a copy another unit
// already carries belongs to that unit.
func (s *splitter) ref(kind ForeignKind, r UnitRef) UnitRef {
	if r.Copy && s.carry != nil {
		if d, ok := s.carry(kind, r.Key); ok && d != s.unit {
			return UnitRef{Unit: d, Key: r.Key}
		}
	}
	return r
}

// mine says whether an item is part of this unit: owned by it or ownerless.
func (s *splitter) mine(r UnitRef) bool { return r.Copy || r.Unit == s.unit }

func (s *splitter) foreign(kind ForeignKind, index uint32, r UnitRef) {
	s.lib.Foreign = append(s.lib.Foreign, ForeignRef{Kind: kind, Index: index, Unit: r.Unit, Key: r.Key})
}

// fn maps a function; one of another unit becomes a stub.
func (s *splitter) fn(old uint32) (uint32, bool) {
	if int(old) >= len(s.p.Functions) {
		return 0, false
	}
	if n, ok := s.funcs[old]; ok {
		return n, true
	}
	r, f := s.ref(ForeignFunc, s.m.Funcs[old]), s.p.Functions[old]
	n := uint32(len(s.out.Functions))
	s.funcs[old] = n
	if !s.mine(r) {
		s.foreign(ForeignFunc, n, r)
		// A stub is its signature only: the locals of the body it stands for
		// must not leak into the unit (the declarations have none).
		params := f.LocalTypes[:min(int(f.ParamCount), len(f.LocalTypes))]
		s.out.Functions = append(s.out.Functions, &Function{Name: f.Name, ParamCount: f.ParamCount, LocalCount: f.ParamCount,
			Async: f.Async, Gen: f.Gen, Code: []byte{byte(OpRet)}, Result: s.vt(f.Result), LocalTypes: s.vts_(params)})
		return n, true
	}
	s.out.Functions = append(s.out.Functions, nil)
	s.fnQ = append(s.fnQ, old)
	switch {
	case r.Copy:
		s.lib.Copies = append(s.lib.Copies, ForeignRef{Kind: ForeignFunc, Index: n, Key: r.Key})
	default:
		s.lib.Funcs = append(s.lib.Funcs, LibRef{Name: r.Key, Index: n})
	}
	return n, true
}

func (s *splitter) vts_(ts []uint32) []uint32 {
	out := make([]uint32, len(ts))
	for i, t := range ts {
		out[i] = s.vt(t)
	}
	return out
}

// typ maps a type; one of another unit becomes a stub that keeps its layout.
func (s *splitter) typ(old uint32) (uint32, bool) {
	if old == 0 {
		return 0, true
	}
	if int(old) >= len(s.p.Types) {
		return 0, false
	}
	if n, ok := s.types[old]; ok {
		return n, true
	}
	r := s.ref(ForeignType, s.m.Types[old])
	n := uint32(len(s.out.Types))
	s.types[old] = n
	s.out.Types = append(s.out.Types, TypeInfo{})
	s.tyQ = append(s.tyQ, old)
	switch {
	case !s.mine(r):
		s.foreign(ForeignType, n, r)
		d, ok := s.digests[old]
		if !ok {
			d = LayoutDigest(s.p, s.p.Types[old])
			s.digests[old] = d
		}
		s.lib.Foreign[len(s.lib.Foreign)-1].Check = d
	case r.Copy:
		s.lib.Copies = append(s.lib.Copies, ForeignRef{Kind: ForeignType, Index: n, Key: r.Key})
	default:
		s.lib.Classes = append(s.lib.Classes, LibRef{Name: r.Key, Index: n})
	}
	return n, true
}

// fillType copies the layout of a type (and its metadata, if it is ours).
func (s *splitter) fillType(old uint32) {
	t, own := s.p.Types[old], s.mine(s.ref(ForeignType, s.m.Types[old]))
	n := s.types[old]
	if !own {
		// A stub keeps the shape the unit's code is checked against (how many
		// fields and methods, which slots) but none of the types they name:
		// those are the owner's, proved by the digest at link, and must not
		// drag the classes a field mentions into every unit that mentions
		// this one.
		out := TypeInfo{Kind: t.Kind, Name: t.Name, VTableSize: t.VTableSize}
		out.SuperIndex, _ = s.typ(t.SuperIndex)
		for _, f := range t.Fields {
			f.VT = 0
			out.Fields = append(out.Fields, f)
		}
		for _, m := range t.Methods {
			m.Sig, m.FuncIndex = 0, 0
			out.Methods = append(out.Methods, m)
		}
		s.out.Types[n] = out
		return
	}
	out := TypeInfo{Kind: t.Kind, Name: t.Name, VTableSize: t.VTableSize, Line: t.Line}
	out.SuperIndex, _ = s.typ(t.SuperIndex)
	for _, x := range t.Interfaces {
		i, _ := s.typ(x)
		out.Interfaces = append(out.Interfaces, i)
	}
	for _, f := range t.Fields {
		f.VT = s.vt(f.VT)
		out.Fields = append(out.Fields, f)
	}
	for _, m := range t.Methods {
		m.Sig = s.vt(m.Sig)
		if own && m.FuncIndex != 0 {
			m.FuncIndex, _ = s.fn(m.FuncIndex)
		} else {
			m.FuncIndex = 0
		}
		out.Methods = append(out.Methods, m)
	}
	if own {
		out.File = s.file(t.File)
		if cm := s.meta[old]; cm != nil {
			s.out.Classes = append(s.out.Classes, s.classMeta(cm, n))
		}
	} else {
		out.Line = 0
	}
	s.out.Types[n] = out
}

func (s *splitter) classMeta(cm *ClassMeta, n uint32) ClassMeta {
	var ref func(t TypeRefInfo) TypeRefInfo
	ref = func(t TypeRefInfo) TypeRefInfo {
		if t.Class != 0 {
			t.Class, _ = s.typ(t.Class)
		}
		args := make([]TypeRefInfo, len(t.Args))
		for i, a := range t.Args {
			args[i] = ref(a)
		}
		t.Args = args
		return t
	}
	out := ClassMeta{Type: n}
	for _, c := range cm.Ctor {
		out.Ctor = append(out.Ctor, CtorParam{Name: c.Name, Type: ref(c.Type)})
	}
	for _, f := range cm.Fields {
		out.Fields = append(out.Fields, FieldMeta{Name: f.Name, Readonly: f.Readonly, Type: ref(f.Type)})
	}
	for _, site := range cm.Sites {
		site.File = s.file(site.File)
		out.Sites = append(out.Sites, site)
	}
	if pi := cm.Provider; pi != nil {
		q := *pi
		q.Provides = nil
		for _, x := range pi.Provides {
			t, _ := s.typ(x)
			q.Provides = append(q.Provides, t)
		}
		q.Deps = nil
		for _, d := range pi.Deps {
			if d.Type != 0 {
				d.Type, _ = s.typ(d.Type)
			}
			q.Deps = append(q.Deps, d)
		}
		out.Provider = &q
	}
	return out
}

// global maps a global; one of another unit is a name and a type.
func (s *splitter) global(old uint32) (uint32, bool) {
	if int(old) >= len(s.p.Globals) {
		return 0, false
	}
	if n, ok := s.globals[old]; ok {
		return n, true
	}
	r := s.ref(ForeignGlobal, s.m.Globals[old])
	n := uint32(len(s.out.Globals))
	s.globals[old] = n
	s.out.Globals = append(s.out.Globals, s.p.Globals[old])
	s.out.GlobalTypes = append(s.out.GlobalTypes, s.vt(s.p.GlobalTypes[old]))
	switch {
	case !s.mine(r):
		s.foreign(ForeignGlobal, n, r)
	case r.Copy:
		s.lib.Copies = append(s.lib.Copies, ForeignRef{Kind: ForeignGlobal, Index: n, Key: r.Key})
	default:
		s.lib.Vars = append(s.lib.Vars, LibRef{Name: r.Key, Index: n})
	}
	return n, true
}

func (s *splitter) file(old uint32) uint32 {
	if old == 0 {
		return 0
	}
	if n, ok := s.files[old]; ok {
		return n
	}
	name := s.p.Files[old]
	n, ok := s.fileAt[name]
	if !ok {
		n = uint32(len(s.out.Files))
		s.out.Files = append(s.out.Files, name)
		s.fileAt[name] = n
	}
	s.files[old] = n
	return n
}

func (s *splitter) constant(old uint32) (uint32, bool) {
	if int(old) >= len(s.p.Constants) {
		return 0, false
	}
	if n, ok := s.consts[old]; ok {
		return n, true
	}
	c := s.p.Constants[old]
	if c.Kind == ConstNumber && math.Float64bits(c.Num)&^0xFFFF_FFFF == libClassBits {
		t, ok := s.typ(uint32(math.Float64bits(c.Num)))
		if !ok {
			return 0, false
		}
		c = Constant{Kind: ConstNumber, Num: LibClassMark(t)}
	}
	if c.Kind == ConstString && isMarkedSchema(c.Str) {
		var good bool
		if c.Str, good = renumberSchema(c.Str, s.typ, true); !good {
			return 0, false
		}
	}
	n, ok := s.constAt[constKey(c)]
	if !ok {
		n = uint32(len(s.out.Constants))
		s.out.Constants = append(s.out.Constants, c)
		s.constAt[constKey(c)] = n
	}
	s.consts[old] = n
	return n, true
}

func (s *splitter) native(old uint32) (uint32, bool) {
	if int(old) >= len(s.p.Natives) {
		return 0, false
	}
	if n, ok := s.natives[old]; ok {
		return n, true
	}
	r := s.p.Natives[old]
	r.Params = s.vts_(r.Params)
	r.Result = s.vt(r.Result)
	k := fmt.Sprintf("%s/%d/%t/%v/%d", r.Name, r.ArgCount, r.IsAsync, r.Params, r.Result)
	n, ok := s.nativeAt[k]
	if !ok {
		n = uint32(len(s.out.Natives))
		s.out.Natives = append(s.out.Natives, r)
		s.nativeAt[k] = n
	}
	s.natives[old] = n
	return n, true
}

// vt maps a type descriptor, children first.
func (s *splitter) vt(old uint32) uint32 {
	if old == 0 {
		return 0
	}
	if n, ok := s.vts[old]; ok {
		return n
	}
	n := s.p.VTypes[old]
	m := VTNode{Kind: n.Kind, Elem: s.vt(n.Elem)}
	if n.Kind == VTObject && n.Type != 0 {
		m.Type, _ = s.typ(n.Type)
	}
	for _, c := range n.List {
		m.List = append(m.List, s.vt(c))
	}
	if n.Kind == VTUnion { // listed by index, as the compiler does
		sort.Slice(m.List, func(a, b int) bool { return m.List[a] < m.List[b] })
	}
	k := vtKey(m)
	j, ok := s.vtAt[k]
	if !ok {
		j = uint32(len(s.out.VTypes))
		s.out.VTypes = append(s.out.VTypes, m)
		s.vtAt[k] = j
	}
	s.vts[old] = j
	return j
}

// checkSplit refuses a unit that names two items by one key.
func (l *Library) checkSplit() error {
	for _, refs := range [][]LibRef{l.Funcs, l.Classes, l.Vars} {
		seen := map[string]bool{}
		for _, r := range refs {
			if seen[r.Name] {
				return fmt.Errorf("two owned items have the key %q", r.Name)
			}
			seen[r.Name] = true
		}
	}
	return nil
}

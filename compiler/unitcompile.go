package compiler

import (
	"fmt"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// compileUnits checks and generates mods in unit mode (stage 55b): the
// program is open (a class id is a LibClassMark, calls stay virtual) and each
// module has its own init function. The UnitMap says who owns what, so the
// program can be split into one unit per module.
func compileUnits(mods []*Module) (*vm.Program, *vm.UnitMap, error) {
	r, err := compileRound(mods, programAsync(mods))
	if err != nil {
		return nil, nil, err
	}
	return r.prog, r.um, nil
}

// unitOf is the unit id a module's items belong to.
func unitOf(m *Module) string {
	if m.Key == stdEntryKey { // the stand-in entry of the standard unit holds nothing
		return vm.EntryUnit
	}
	if m.Std {
		return vm.StdUnit
	}
	return m.Key
}

// ownership classifies every function, type and global of a unit-mode program.
func ownership(mods []*Module, info *Info, g *gen) *vm.UnitMap {
	byFile := map[int]*Module{}
	for _, m := range mods {
		byFile[fileID(m.Name)] = m
		for _, n := range m.alias {
			byFile[fileID(n)] = m
		}
	}
	// What a module declares at its top level, methods included: anything
	// else is made by the checker (instances, extensions, helpers).
	declared := map[*FuncDecl]bool{}
	for _, m := range mods {
		for _, fn := range m.File.Funcs {
			declared[fn] = true
		}
	}
	for _, k := range info.Classes {
		if k.decl == nil || k.inst != nil || k.tenv != nil {
			continue
		}
		if k.decl.Ctor != nil {
			declared[k.decl.Ctor] = true
		}
		for _, mem := range k.decl.Members {
			if mem.Fn != nil {
				declared[mem.Fn] = true
			}
		}
	}
	um := &vm.UnitMap{
		Funcs:   make([]vm.UnitRef, len(info.Funcs)),
		Types:   make([]vm.UnitRef, len(g.types)),
		Globals: make([]vm.UnitRef, len(info.Globals)),
		Inits:   map[string]uint32{},
	}
	done := make([]bool, len(info.Funcs))
	var funcRef func(i int) vm.UnitRef
	funcRef = func(i int) vm.UnitRef {
		if done[i] {
			return um.Funcs[i]
		}
		fn := info.Funcs[i]
		ref := vm.UnitRef{Key: g.keys[i], Copy: true}
		switch _, isInit := info.Inits[fn]; {
		case fn == info.Module:
			ref = vm.UnitRef{Unit: vm.EntryUnit, Key: g.keys[i]}
		case isInit:
			if m := byFile[fn.Pos.File]; m != nil {
				ref.Unit, ref.Copy = unitOf(m), false
				um.Inits[ref.Unit] = uint32(g.fnIdx(i))
				um.AllInits = append(um.AllInits, uint32(g.fnIdx(i)))
			}
		case info.Parent[fn] != nil:
			ref = funcRef(info.FuncOf[info.Parent[fn]])
			ref.Key = g.keys[i]
		case declared[fn] && strings.Index(fn.Name, "<") <= 0:
			if m := byFile[fn.Pos.File]; m != nil {
				ref.Unit, ref.Copy = unitOf(m), false
			}
		}
		done[i], um.Funcs[i] = true, ref
		return ref
	}
	for i := range info.Funcs {
		funcRef(i)
	}
	byType := map[int]Type{}
	for t, idx := range g.typeIdx {
		byType[idx] = t
	}
	for idx := range g.types {
		t, ok := byType[idx]
		if !ok { // the reserved "no type"
			um.Types[idx] = vm.UnitRef{Key: g.types[idx].Name, Copy: true}
			continue
		}
		um.Types[idx] = typeRef(t, byFile)
	}
	for i, name := range info.Globals {
		ref := vm.UnitRef{Key: name, Copy: true}
		if sym := info.GlobalSyms[i]; sym != nil && sym.mod != nil && !strings.Contains(name, "<") {
			ref.Unit, ref.Copy = unitOf(sym.mod), false
		}
		um.Globals[i] = ref
	}
	return um
}

// typeRef classifies a type: a plain class belongs to the module that declares
// it; instances of generic classes, views and shapes are copies.
func typeRef(t Type, byFile map[int]*Module) vm.UnitRef {
	if !t.IsClass() {
		return vm.UnitRef{Key: shapeKey(t), Copy: true}
	}
	k := t.obj().class
	if k.decl == nil {
		return vm.UnitRef{Key: t.String(), Copy: true}
	}
	key := classKey(t)
	m := byFile[k.decl.Pos.File]
	if k.inst != nil || k.tenv != nil || m == nil {
		return vm.UnitRef{Key: key, Copy: true}
	}
	return vm.UnitRef{Unit: unitOf(m), Key: key}
}

// shapeKey is the name of a type; a named interface also lists its members,
// because two interfaces of one name in different files are different types.
func shapeKey(t Type) string {
	key := t.String()
	if !t.IsObject() || t.obj().name == "" {
		return key
	}
	for _, m := range t.obj().members {
		key += fmt.Sprintf("|%s:%s:%v%v%v", m.Name, m.Type, m.Optional, m.Readonly, m.Method)
	}
	return key
}

// classKey is "file:Class"; for a generic instance the type arguments are
// written with their own declaring files, so two Box<number> of different
// classes stay distinct.
func classKey(t Type) string {
	k := t.obj().class
	key := fileName(k.decl.Pos.File) + ":" + t.String()
	if k.inst != nil {
		for _, a := range k.inst.args {
			if a.IsClass() && a.obj().class.decl != nil {
				key += "|" + fileName(a.obj().class.decl.Pos.File) + ":" + a.String()
			}
		}
	}
	return key
}

// linkUnits compiles mods in one unit-mode round, splits the program into one
// unit per module (the standard modules share one) and links the units again:
// the pipeline of a cold unit build (stage 55b). The program is not verified.
func linkUnits(mods []*Module) (*vm.Program, error) {
	p, um, err := compileUnits(mods)
	if err != nil {
		return nil, err
	}
	ids := unitIDs(mods)
	units, err := vm.Split(p, um, ids, carryFunc(mods, nil))
	if err != nil {
		return nil, err
	}
	order := make([]*vm.Library, len(ids))
	for i, id := range ids {
		order[i] = units[id]
	}
	// The standard unit is the one every build of these standard modules
	// makes, whatever the round it was cut from.
	keys, errs, async := stdPart(mods)
	if order[0], err = compileStdUnit(keys, errs, async); err != nil {
		return nil, err
	}
	return vm.LinkUnits(order)
}

// BuildFileUnits is BuildFile through the unit pipeline: every module compiled
// in unit mode, split and linked. It exists for the tests and for `tsv build`
// of phase 6 to build on; the default build does not use it.
func BuildFileUnits(path string) (*vm.Program, error) {
	mods, err := LoadProgram(path, osRead)
	if err != nil {
		return nil, err
	}
	return linkUnits(mods)
}

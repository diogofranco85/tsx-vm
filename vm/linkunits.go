package vm

import (
	"errors"
	"fmt"
	"reflect"
)

// ErrStale says a unit does not fit the units it was compiled against: an
// item it refers to is missing or has another shape. The unit cache discards
// the unit and rebuilds it.
var ErrStale = errors.New("stale compiled unit")

// entryName is the name of the entry function LinkUnits builds, the one a
// whole-program build calls its module function.
const entryName = "<module>"

// LinkUnits links the units Split made into one program (stage 55b). order
// lists the standard unit first, then the others in import order, the entry
// module last; a unit only refers to units before it. One pass: the lookup
// tables live across units, so the cost is linear in the program. The module
// inits are joined into the entry function, which sits at function 0 as in a
// whole-program build.
func LinkUnits(order []*Library) (p *Program, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("linking units: malformed unit (%v)", r)
		}
	}()
	if len(order) == 0 {
		return nil, fmt.Errorf("linking units: no units")
	}
	first := order[0].Prog
	u := &unitLinker{
		dst:    &Program{Files: []string{""}, Functions: []*Function{nil}, VTypes: []VTNode{{}}, Types: []TypeInfo{first.Types[0]}, Flags: first.Flags &^ FlagLibrary},
		fileAt: map[string]uint32{}, constAt: map[string]uint32{}, nativeAt: map[string]uint32{}, vtAt: map[string]uint32{},
		symF: map[string]uint32{}, symT: map[string]uint32{}, symG: map[string]uint32{},
		cpF: map[string]uint32{}, cpT: map[string]uint32{}, cpG: map[string]uint32{},
	}
	for _, lib := range order {
		if lib.Prog.Flags&FlagDebugInfo != first.Flags&FlagDebugInfo {
			return nil, fmt.Errorf("linking units: unit %s and unit %s differ in debug info", lib.Name, order[0].Name)
		}
		if err := u.add(lib); err != nil {
			return nil, fmt.Errorf("linking unit %s: %w", lib.Name, err)
		}
	}
	if err := u.finish(); err != nil {
		return nil, err
	}
	return u.dst, nil
}

type unitLinker struct {
	dst                             *Program
	fileAt, constAt, nativeAt, vtAt map[string]uint32
	symF, symT, symG, cpF, cpT, cpG map[string]uint32 // by unit+key (sym) or key (cp)
	inits                           []*Function
	children                        [][]uint32
}

func symKey(unit, key string) string { return unit + "\x00" + key }

func stale(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrStale, fmt.Sprintf(format, a...))
}

// unitRefs indexes what a unit says about its tables.
type unitRefs struct {
	foreign map[[2]uint32]ForeignRef // kind, index
	copies  map[[2]uint32]string
	owned   map[[2]uint32]string
}

func newUnitRefs(lib *Library) *unitRefs {
	r := &unitRefs{foreign: map[[2]uint32]ForeignRef{}, copies: map[[2]uint32]string{}, owned: map[[2]uint32]string{}}
	for _, f := range lib.Foreign {
		r.foreign[[2]uint32{uint32(f.Kind), f.Index}] = f
	}
	for _, c := range lib.Copies {
		r.copies[[2]uint32{uint32(c.Kind), c.Index}] = c.Key
	}
	for kind, refs := range [][]LibRef{lib.Funcs, lib.Classes, lib.Vars} {
		for _, o := range refs {
			r.owned[[2]uint32{uint32(kind), o.Index}] = o.Name
		}
	}
	return r
}

func (u *unitLinker) add(lib *Library) error {
	l := &linker{dst: u.dst, lib: lib.Prog, id: lib.Name, fileAt: u.fileAt, constAt: u.constAt, nativeAt: u.nativeAt, vtIdx: u.vtAt, canon: true, units: true}
	refs := newUnitRefs(lib)
	l.mapFiles()
	merged, err := u.mapTypes(l, lib, refs)
	if err != nil {
		return err
	}
	if err := l.mapConsts(); err != nil {
		return err
	}
	l.mapVTypes()
	if err := l.fixTypes(); err != nil {
		return stale("%v", err)
	}
	for _, i := range merged {
		if a, b := l.fingerprint(l.lib, l.lib.Types[i]), l.fingerprint(l.dst, l.dst.Types[l.types[i]]); a != b {
			return fmt.Errorf("the copies of %s differ between units:\n%s\n%s", l.lib.Types[i].Name, a, b)
		}
	}
	same, err := u.mapFuncs(l, lib, refs)
	if err != nil {
		return err
	}
	if err := u.mapGlobals(l, lib, refs); err != nil {
		return err
	}
	if err := l.mapNatives(); err != nil {
		return err
	}
	if err := u.copyFuncs(l, lib, refs, same); err != nil {
		return err
	}
	l.copyMeta()
	if lib.Init != NoInit {
		g, err := l.function(lib.Prog.Functions[lib.Init])
		if err != nil {
			return fmt.Errorf("the init: %w", err)
		}
		ts, err := closureTargets(g.Code)
		if err != nil {
			return err
		}
		u.inits, u.children = append(u.inits, g), append(u.children, ts)
	}
	return nil
}

// mapTypes gives each type of the unit its place: the target of a stub, a new
// entry for an owned class, the one entry every copy of a key shares. It
// returns the copies that merged with an earlier one.
func (u *unitLinker) mapTypes(l *linker, lib *Library, refs *unitRefs) (merged []int, err error) {
	n := len(l.lib.Types)
	l.types, l.fresh, l.stubbed = make([]uint32, n), make([]bool, n), make([]bool, n)
	l.checks = map[int]string{}
	for i := 1; i < n; i++ {
		at := [2]uint32{uint32(ForeignType), uint32(i)}
		if f, ok := refs.foreign[at]; ok {
			j, ok := u.symT[symKey(f.Unit, f.Key)]
			if !ok { // a copy that unit carries
				j, ok = u.cpT[f.Key]
			}
			if !ok {
				return nil, stale("the class %s of unit %s is not there", f.Key, f.Unit)
			}
			l.types[i], l.stubbed[i], l.checks[i] = j, true, f.Check
			continue
		}
		var syms, cps map[string]uint32
		key, ok := refs.owned[[2]uint32{1, uint32(i)}] // LibRef tables: functions 0, classes 1, variables 2
		if ok {
			syms = u.symT
			key = symKey(lib.Name, key)
		} else if key, ok = refs.copies[at]; ok {
			cps = u.cpT
		} else {
			return nil, fmt.Errorf("type %d (%s) has no owner", i, l.lib.Types[i].Name)
		}
		if cps != nil {
			if j, ok := cps[key]; ok {
				l.types[i] = j
				merged = append(merged, i)
				continue
			}
		} else if _, dup := syms[key]; dup {
			return nil, fmt.Errorf("the class %q is defined twice", key)
		}
		l.types[i] = uint32(len(l.dst.Types))
		l.fresh[i] = true
		l.dst.Types = append(l.dst.Types, l.lib.Types[i])
		if cps != nil {
			cps[key] = l.types[i]
		} else {
			syms[key] = l.types[i]
		}
	}
	return merged, nil
}

// mapFuncs assigns the functions of the unit their slots: the target of a
// stub, a new slot for an owned function, the slot every copy of a key
// shares. The init gets none. It returns the copies that merged with an
// earlier one.
func (u *unitLinker) mapFuncs(l *linker, lib *Library, refs *unitRefs) (same map[int]bool, err error) {
	same = map[int]bool{}
	l.funcs = make([]uint32, len(l.lib.Functions))
	next := uint32(len(u.dst.Functions))
	for i := range l.lib.Functions {
		at := [2]uint32{uint32(ForeignFunc), uint32(i)}
		var syms, cps map[string]uint32
		key, owned := refs.owned[at]
		switch f, foreign := refs.foreign[at]; {
		case uint32(i) == lib.Init:
			l.funcs[i] = noIdx
			continue
		case foreign:
			j, ok := u.symF[symKey(f.Unit, f.Key)]
			if !ok {
				j, ok = u.cpF[f.Key]
			}
			if !ok {
				return nil, stale("the function %s of unit %s is not there", f.Key, f.Unit)
			}
			l.funcs[i] = j
			continue
		case owned:
			syms, key = u.symF, symKey(lib.Name, key)
		default:
			if key, owned = refs.copies[at]; !owned {
				return nil, fmt.Errorf("function %d (%s) has no owner", i, l.lib.Functions[i].Name)
			}
			cps = u.cpF
		}
		if cps != nil {
			if j, ok := cps[key]; ok {
				l.funcs[i], same[i] = j, true
				continue
			}
			cps[key] = next
		} else {
			if _, dup := syms[key]; dup {
				return nil, fmt.Errorf("the function %q is defined twice", key)
			}
			syms[key] = next
		}
		l.funcs[i] = next
		next++
	}
	for uint32(len(u.dst.Functions)) < next {
		u.dst.Functions = append(u.dst.Functions, nil)
	}
	l.finishMethods()
	return same, nil
}

func (u *unitLinker) mapGlobals(l *linker, lib *Library, refs *unitRefs) error {
	l.globals = make([]uint32, len(l.lib.Globals))
	for i, name := range l.lib.Globals {
		at := [2]uint32{uint32(ForeignGlobal), uint32(i)}
		vt := l.vt(l.lib.GlobalTypes[i])
		if f, ok := refs.foreign[at]; ok {
			j, ok := u.symG[symKey(f.Unit, f.Key)]
			if !ok {
				j, ok = u.cpG[f.Key]
			}
			if !ok {
				return stale("the variable %s of unit %s is not there", f.Key, f.Unit)
			}
			if u.dst.GlobalTypes[j] != vt {
				return stale("the variable %s is %s in unit %s but %s here", f.Key, u.dst.describeVT(u.dst.GlobalTypes[j]), f.Unit, u.dst.describeVT(vt))
			}
			l.globals[i] = j
			continue
		}
		var syms map[string]uint32
		key, owned := refs.owned[[2]uint32{2, uint32(i)}]
		var ok bool
		if owned {
			syms, key = u.symG, symKey(lib.Name, key)
		} else if key, ok = refs.copies[at]; ok {
			syms = u.cpG
			if j, ok := syms[key]; ok {
				if u.dst.GlobalTypes[j] != vt {
					return fmt.Errorf("the copies of the variable %s differ between units", key)
				}
				l.globals[i] = j
				continue
			}
		} else {
			return fmt.Errorf("global %d (%s) has no owner", i, name)
		}
		if _, dup := syms[key]; dup {
			return fmt.Errorf("the variable %q is defined twice", key)
		}
		l.globals[i] = uint32(len(u.dst.Globals))
		syms[key] = l.globals[i]
		u.dst.Globals = append(u.dst.Globals, name)
		u.dst.GlobalTypes = append(u.dst.GlobalTypes, vt)
	}
	return nil
}

// copyFuncs places the code of the unit's functions, and checks each stub
// against the function it stands for and each merged copy against the one it
// merged with.
func (u *unitLinker) copyFuncs(l *linker, lib *Library, refs *unitRefs, same map[int]bool) error {
	for i, f := range l.lib.Functions {
		if uint32(i) == lib.Init {
			continue
		}
		g, err := l.function(f)
		if err != nil {
			return fmt.Errorf("function %q: %w", f.Name, err)
		}
		j := l.funcs[i]
		if _, ok := refs.foreign[[2]uint32{uint32(ForeignFunc), uint32(i)}]; ok {
			if u.dst.Functions[j] == nil {
				return stale("the function %s is not there", f.Name)
			}
			if err := l.sameSignature(g, u.dst.Functions[j]); err != nil {
				return stale("%v", err)
			}
			continue
		}
		if same[i] {
			if !reflect.DeepEqual(u.dst.Functions[j], g) {
				return fmt.Errorf("the copies of function %q differ between units", f.Name)
			}
			continue
		}
		u.dst.Functions[j] = g
	}
	return nil
}

// finish joins the inits into the entry function and fixes what they capture.
func (u *unitLinker) finish() error {
	entry, bases, err := concatInits(entryName, u.inits)
	if err != nil {
		return fmt.Errorf("joining the inits: %w", err)
	}
	done := map[uint32]bool{}
	for k, ts := range u.children {
		for _, t := range ts {
			if bases[k] == 0 {
				continue
			}
			if done[t] {
				return fmt.Errorf("a closure of an init is shared by two inits")
			}
			done[t] = true
			if err := rebaseCaptures(u.dst.Functions[t], bases[k]); err != nil {
				return err
			}
		}
	}
	u.dst.Functions[0], u.dst.Entry = entry, 0
	return nil
}

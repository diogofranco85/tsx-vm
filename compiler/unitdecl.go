package compiler

import (
	"fmt"
	"math/bits"
	"runtime"
	"strings"
	"sync"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Unit declarations (stage 55b, spec/stage55b-plan.md "Unit declarations"): the
// part of a module that a module importing it may learn from, kept as text so
// the importer can be compiled without the module's source. The text is
// written so every declaration sits on the line the source has it (a class
// keeps its TypeInfo line, a generic body its positions); the bodies of
// generic functions, classes and methods are IR items that remember the
// position of their first token.

// unitDeclOf is the unit that stands for the module at key, when the loader
// was given the declarations of units.
func (l *loader) unitDeclOf(key string, ctx *pkgCtx) (*vm.Library, bool) {
	if l.unitDecl == nil || ctx == nil {
		return nil, false
	}
	return l.unitDecl(key)
}

// parseUnit reads the declarations of a unit as the module key. It is parsed
// in declaration mode under the module's own name, so the identity of its
// functions and types is the source module's.
func (l *loader) parseUnit(key, name string, lib *vm.Library, ctx *pkgCtx) (*Module, error) {
	f, err := parseDecl(lib.Decl, name)
	if err != nil {
		return nil, err
	}
	for _, n := range lib.Std {
		f.UsesErrors = f.UsesErrors || n == "<prelude:error>"
		f.UsesAsync = f.UsesAsync || n == "<prelude:async>"
	}
	if len(lib.IRItems) > 0 {
		ir, err := irFile(lib.IRItems, name)
		if err != nil {
			return nil, err
		}
		if err := attachIR(f, ir, name, name); err != nil {
			return nil, err
		}
	}
	if err := noGenericStubs(f, name); err != nil {
		return nil, err
	}
	return l.newModule(key, name, "", f, ctx)
}

// irFile parses the items of a unit as one file: each one is written back at
// the line and column it came from.
func irFile(items []vm.IRItem, name string) (*File, error) {
	out := &File{Name: name}
	for _, it := range items {
		if it.Line < 1 || it.Col < 1 {
			return nil, fmt.Errorf("%s: an IR item has no position", name)
		}
		f, err := Parse(strings.Repeat("\n", int(it.Line)-1)+strings.Repeat(" ", int(it.Col)-1)+it.Text, name)
		if err != nil {
			return nil, err
		}
		out.Funcs = append(out.Funcs, f.Funcs...)
		out.Classes = append(out.Classes, f.Classes...)
	}
	return out, nil
}

// unitRound is a compiled unit-mode round with what is needed to cut it into
// units and to write the declarations of its modules.
type unitRound struct {
	mods []*Module
	info *Info
	prog *vm.Program
	um   *vm.UnitMap
}

// compileRound is compileUnits that keeps the checker's results. async says
// whether any module of the whole program (not only of this round) uses async
// code, which changes the code of every loop.
func compileRound(mods []*Module, async bool) (*unitRound, error) {
	info, err := checkAll(mods, checkOpts{units: true, async: async})
	if err != nil {
		return nil, err
	}
	p, g, err := compile(mods[len(mods)-1].File, info, nil)
	if err != nil {
		return nil, err
	}
	return &unitRound{mods: mods, info: info, prog: p, um: ownership(mods, info, g)}, nil
}

// decls writes the declarations of module m, which was source in the round.
func (r *unitRound) decls(m *Module, inferred map[*ClassDecl]map[string]string, s *libSource) (*vm.Library, error) {
	if m.src == "" || m.Std || m.Lib != nil {
		return nil, fmt.Errorf("%s: a unit has no declarations of a module that was not read from source", m.Name)
	}
	if s == nil {
		var err error
		if s, err = newLibSource(m, m.src); err != nil {
			return nil, err
		}
	}
	decl, items, err := generateUnitDecls(s, func(d *ClassDecl, field string) string { return inferred[d][field] },
		func(d *VarDecl) string { return r.info.Refs[d].sym.Type.str(true) })
	if err != nil {
		return nil, err
	}
	lib := &vm.Library{Name: m.Key, Decl: decl, IRItems: items}
	if m.File.UsesErrors {
		lib.Std = append(lib.Std, "<prelude:error>")
	}
	if m.File.UsesAsync {
		lib.Std = append(lib.Std, "<prelude:async>")
	}
	return lib, nil
}

// compileStdUnit compiles the standard library alone, in unit mode: the
// standard modules a program needs (their keys, "@std/name.tsv") and, when
// the program uses them, the error and async preludes. The result is the
// "@std" unit, which is the same for every program that links the same set.
func compileStdUnit(stdKeys []string, errs, async bool) (*vm.Library, error) {
	l := &loader{read: osRead, mods: map[string]*Module{}, pkgs: map[node]*pkgCtx{}, remote: newRemoteSet(nil, false)}
	f, err := Parse("", stdEntryKey)
	if err != nil {
		return nil, err
	}
	f.UsesStd = map[string]bool{}
	for _, k := range stdKeys {
		name, ok := strings.CutPrefix(k, "@std/")
		if !ok {
			return nil, fmt.Errorf("%q is not a standard module", k)
		}
		f.UsesStd[strings.TrimSuffix(name, ".tsv")] = true
	}
	f.UsesErrors, f.UsesAsync = errs, async
	entry := &Module{Key: stdEntryKey, Name: stdEntryKey, File: f, Std: true}
	l.mods[entry.Key] = entry
	if err := l.visit(entry); err != nil {
		return nil, err
	}
	mods, err := l.finish()
	if err != nil {
		return nil, err
	}
	r, err := compileRound(mods, async)
	if err != nil {
		return nil, err
	}
	units, err := vm.Split(r.prog, r.um, []string{vm.StdUnit}, nil)
	if err != nil {
		return nil, err
	}
	return units[vm.StdUnit], nil
}

// unitIDs are the unit ids of mods in link order: the standard unit, then each
// module's own.
func unitIDs(mods []*Module) []string {
	ids := []string{vm.StdUnit}
	seen := map[string]bool{vm.StdUnit: true}
	for _, m := range mods {
		if id := unitOf(m); !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// roundOf is the part of mods (in link order) a round that compiles the
// modules `roots` as source needs: the roots and what they import, directly or
// not; the preludes stay.
func roundOf(mods []*Module, roots map[*Module]bool) []*Module {
	need := map[*Module]bool{}
	var walk func(m *Module)
	walk = func(m *Module) {
		if need[m] {
			return
		}
		need[m] = true
		for _, d := range m.deps {
			walk(d)
		}
	}
	for m := range roots {
		walk(m)
	}
	var out []*Module
	for _, m := range mods {
		if need[m] || isPrelude(m.Name) {
			out = append(out, m)
		}
	}
	return out
}

// programAsync reports whether any of mods uses async code.
func programAsync(mods []*Module) bool {
	for _, m := range mods {
		if m.File.UsesAsync {
			return true
		}
	}
	return false
}

// stdEntryKey is the module that stands for the program in the standard unit.
const stdEntryKey = "<std>"

// stdPart is what a program asks of the standard unit.
func stdPart(mods []*Module) (keys []string, errs, async bool) {
	for _, m := range mods {
		if _, ok := strings.CutPrefix(m.Key, "@std/"); ok {
			keys = append(keys, m.Key)
		}
		errs = errs || m.File.UsesErrors
		async = async || m.File.UsesAsync
	}
	return keys, errs, async
}

// carryFunc tells Split which copies the units a module imports carry (stage
// 55b phase 6): a unit then refers to them instead of carrying its own, which
// keeps the size of a unit independent of how many units precede it. known
// finds the unit of a module that was cut in an earlier round. A copy is
// found among the units the module imports, directly or not (a bitset of
// ancestors per module); of several the one that comes first in link order.
func carryFunc(mods []*Module, known func(id string) *vm.Library) func(string, map[string]*vm.Library) vm.Carry {
	var user []*Module
	at := map[string]int{}
	for _, m := range mods {
		if !m.Std {
			at[m.Key] = len(user)
			user = append(user, m)
		}
	}
	words := (len(user) + 63) / 64
	anc := make([][]uint64, len(user)) // ancestors of each module, as bits
	for i, m := range user {
		a := make([]uint64, words)
		for _, d := range userDeps(m) {
			j, ok := at[d.Key]
			if !ok || j >= i {
				continue
			}
			a[j/64] |= 1 << (j % 64)
			for w, b := range anc[j] {
				a[w] |= b
			}
		}
		anc[i] = a
	}
	carriers := map[string][]int{} // copy -> the modules whose unit carries it
	indexed := make([]bool, len(user))
	index := func(j int, lib *vm.Library) {
		if indexed[j] || lib == nil {
			return
		}
		indexed[j] = true
		for _, cp := range lib.Copies {
			k := string(rune('0'+cp.Kind)) + cp.Key
			carriers[k] = append(carriers[k], j)
		}
	}
	return func(id string, done map[string]*vm.Library) vm.Carry {
		i, ok := at[id]
		if !ok {
			return nil
		}
		for w, b := range anc[i] {
			for ; b != 0; b &= b - 1 {
				j := w*64 + bits.TrailingZeros64(b)
				lib := done[user[j].Key]
				if lib == nil && known != nil {
					lib = known(user[j].Key)
				}
				index(j, lib)
			}
		}
		return func(kind vm.ForeignKind, key string) (string, bool) {
			best := -1
			for _, j := range carriers[string(rune('0'+kind))+key] {
				if anc[i][j/64]&(1<<(j%64)) != 0 && (best < 0 || j < best) {
					best = j
				}
			}
			if best < 0 {
				return "", false
			}
			return user[best].Key, true
		}
	}
}

// parallel runs f(0..n-1) on as many goroutines as there are processors.
func parallel(n int, f func(i int)) {
	workers := min(runtime.GOMAXPROCS(0), n)
	var wg sync.WaitGroup
	next := make(chan int, n)
	for i := 0; i < n; i++ {
		next <- i
	}
	close(next)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				f(i)
			}
		}()
	}
	wg.Wait()
}

// sources tokenizes the text of mods in the background (it only reads the
// text), for their declarations: wait(m) gives the source of m.
func sources(mods []*Module) (wait func(*Module) *libSource) {
	done := make([]chan struct{}, len(mods))
	out := make([]*libSource, len(mods))
	at := map[*Module]int{}
	for i, m := range mods {
		done[i], at[m] = make(chan struct{}), i
	}
	jobs := make(chan int, len(mods))
	for i := range mods {
		jobs <- i
	}
	close(jobs)
	for w := 0; w < max(1, min(runtime.GOMAXPROCS(0)/2, len(mods))); w++ {
		go func() {
			for i := range jobs {
				if s, err := newLibSource(mods[i], mods[i].src); err == nil {
					out[i] = s
				}
				close(done[i])
			}
		}()
	}
	return func(m *Module) *libSource {
		i := at[m]
		<-done[i]
		return out[i]
	}
}

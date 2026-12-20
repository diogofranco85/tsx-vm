package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
)

// The per-module build (stage 55b, spec/stage55b-plan.md "Keys and rounds"): a
// program is the link of one unit per module and of the standard unit; a
// module whose source, imports and dependencies' interfaces are as in an
// earlier build keeps its unit.

const (
	unitSchema = "55b-1"
	// unitMinModules is how many user modules make the unit pipeline worth
	// its cost; a smaller program is a whole-program build.
	unitMinModulesDefault = 16
)

// unitMinModules is a variable for the tests.
var unitMinModules = unitMinModulesDefault

// UnitCacheOn reports whether the unit pipeline is asked for
// (TSV_UNIT_CACHE=on, stage 55b phase 6; off by default).
func UnitCacheOn() bool { return os.Getenv("TSV_UNIT_CACHE") == "on" }

// UnitStats is what a unit build did (`tsv build --timings`).
type UnitStats struct {
	// Modules is the number of user modules, Reused those whose unit came
	// from the cache, Compiled those that were compiled, Rounds the number
	// of compile rounds that ran (0 when everything was reused).
	Modules, Reused, Compiled, Rounds        int
	Load, Check, Codegen, Split, Link, Store time.Duration
	// Fallback is why the build was the whole-program one ("" when units).
	Fallback string
}

// errNoUnits says the program is built as a whole.
type errNoUnits struct{ why string }

func (e errNoUnits) Error() string { return "no unit build: " + e.why }

// unitStore is the units and index folders of a cache; a nil store reads and
// writes nothing.
type unitStore struct{ dir string }

func (s *unitStore) path(kind, name string) string { return filepath.Join(s.dir, kind, name) }

// get reads a unit; ok is false when it is missing or does not verify.
func (s *unitStore) get(name string) (*vm.Library, bool) {
	if s == nil {
		return nil, false
	}
	p := s.path("units", name+".unit")
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	lib, err := vm.UnmarshalLibrary(data)
	if err != nil {
		return nil, false
	}
	now := time.Now()
	os.Chtimes(p, now, now) // least recently used goes first
	return lib, true
}

// put writes a unit or an index (kind "units" or "index") atomically.
func (s *unitStore) put(kind, name string, data []byte) {
	if s == nil {
		return
	}
	d := filepath.Join(s.dir, kind)
	if os.MkdirAll(d, 0o700) != nil || checkCacheDir(s.dir) != nil {
		return
	}
	tmp, err := os.CreateTemp(d, cacheTmp+"*")
	if err != nil {
		return
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(d, name))
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
}

// unitRec is what an index remembers of a module.
type unitRec struct {
	Key     string `json:"key"`
	SrcKey  string `json:"src"`
	Iface   string `json:"iface"`
	Ifc     string `json:"ifc"`
	UnitKey string `json:"unit"`
}

type unitIndex struct {
	Schema string    `json:"schema"`
	Mods   []unitRec `json:"mods"`
}

func hashOf(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p)) + ":"))
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// iface is the hash of what an importer may learn from a unit: its
// declarations, IR items and preludes.
func iface(l *vm.Library) string {
	parts := []string{l.Decl, strings.Join(l.Std, ",")}
	for _, it := range l.IRItems {
		parts = append(parts, fmt.Sprintf("%d:%d", it.Line, it.Col), it.Text)
	}
	return hashOf(parts...)
}

// unitEligible says whether the program can be built from units, and why not.
func unitEligible(mods []*Module) (user []*Module, reason string) {
	for _, m := range mods {
		if m.Std {
			continue
		}
		if m.Lib != nil {
			return nil, "imports a compiled library (.tsvl)"
		}
		for _, d := range m.deps {
			switch d.Key {
			case stdModuleKey("di"), stdModuleKey("events"), stdModuleKey("decorators"):
				return nil, "uses dependency injection, events or decorators (stage 55c)"
			}
		}
		user = append(user, m)
	}
	if len(user) < unitMinModules {
		return nil, fmt.Sprintf("only %d modules (the unit build starts at %d)", len(user), unitMinModules)
	}
	return user, ""
}

// ctxHash hashes what the build read besides module sources: manifests,
// configuration, lockfile, negative probes, vendor folders, the autoImport list.
func ctxHash(rec *recorder, abs string, mods []*Module) (string, bool) {
	meta, ok := rec.meta(abs, mods)
	if !ok {
		return "", false
	}
	isMod := map[string]bool{}
	for _, m := range mods {
		isMod[m.Key] = true
	}
	deps := meta.Deps[:0:0]
	for _, d := range meta.Deps {
		if !isMod[d.P] {
			deps = append(deps, d)
		}
	}
	meta.Deps = deps
	js, err := json.Marshal(meta)
	if err != nil {
		return "", false
	}
	return hashOf(string(js)), true
}

// userDeps are the user modules m imports, in order.
func userDeps(m *Module) []*Module {
	var out []*Module
	for _, d := range m.deps {
		if !d.Std {
			out = append(out, d)
		}
	}
	return out
}

// srcKey identifies the source of a module and everything the module's own
// compilation reads that is not another unit's interface.
func srcKey(m *Module, ctx string, async bool) string {
	parts := []string{unitSchema, binaryID(), ctx, strconv.FormatBool(async), m.Key, m.Name, hashOf(m.src)}
	for _, ri := range m.imports {
		parts = append(parts, ri.decl.Ref.Path, ri.target.Key)
	}
	parts = append(parts, "deps")
	for _, d := range m.deps {
		parts = append(parts, d.Key)
	}
	return hashOf(parts...)
}

// BuildUnits builds the program at abs from units. A program that cannot be
// (or whose unit build fails) is an errNoUnits-like fallback: ok is false and
// the caller builds the whole program. store may be nil (--no-cache).
func (c *BuildCache) buildUnits(abs string, opts BuildOptions, rec *recorder, st *UnitStats) (*vm.Program, []*Module, error) {
	var store *unitStore
	if c != nil {
		store = &unitStore{dir: c.Dir}
	}
	return buildUnits(abs, opts, rec, store, c.indexName(abs, opts), st)
}

func (c *BuildCache) indexName(abs string, opts BuildOptions) string {
	if c == nil {
		return ""
	}
	return c.key(abs, false, opts) + ".json"
}

func buildUnits(abs string, opts BuildOptions, rec *recorder, store *unitStore, index string, st *UnitStats) (*vm.Program, []*Module, error) {
	t0 := time.Now()
	mods, err := LoadProgram(abs, rec.read, opts)
	if err != nil {
		return nil, nil, err
	}
	st.Load = time.Since(t0)
	user, why := unitEligible(mods)
	if why != "" {
		return nil, mods, errNoUnits{why}
	}
	ctx, ok := ctxHash(rec, abs, mods)
	if !ok {
		return nil, mods, errNoUnits{"the build read something that cannot be cached"}
	}
	var prev map[string]unitRec
	if store != nil && index != "" {
		prev = readIndex(store.path("index", index))
	}
	p, err := linkProgram(abs, opts, rec, store, index, mods, user, ctx, prev, st)
	if err != nil && prev != nil { // a stale or damaged unit: once more from nothing
		*st = UnitStats{Load: st.Load}
		p, err = linkProgram(abs, opts, rec, store, index, mods, user, ctx, nil, st)
	}
	if err != nil {
		return nil, mods, errNoUnits{err.Error()}
	}
	return p, mods, nil
}

func readIndex(path string) map[string]unitRec {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var ix unitIndex
	if json.Unmarshal(data, &ix) != nil || ix.Schema != unitSchema {
		return nil
	}
	out := map[string]unitRec{}
	for _, r := range ix.Mods {
		out[r.Key] = r
	}
	return out
}

// linkProgram is the build proper: decide which modules to compile, compile
// them in at most two rounds, link every unit.
func linkProgram(abs string, opts BuildOptions, rec *recorder, store *unitStore, index string, mods, user []*Module, ctx string, prev map[string]unitRec, st *UnitStats) (*vm.Program, error) {
	keys, errs, async := stdPart(mods)
	// The standard unit does not depend on the user's modules: made meanwhile.
	stdKey := hashOf(append([]string{unitSchema, binaryID(), strconv.FormatBool(errs), strconv.FormatBool(async)}, sortedCopy(keys)...)...)
	stdDone := make(chan stdUnit, 1)
	go func() {
		lib, ok := store.get("std-" + stdKey)
		var err error
		if !ok {
			lib, err = compileStdUnit(keys, errs, async)
		}
		stdDone <- stdUnit{lib, !ok, err}
	}()
	st.Modules, st.Reused, st.Compiled, st.Rounds = len(user), 0, 0, 0
	src := map[string]string{}
	for _, m := range user {
		src[m.Key] = srcKey(m, ctx, async)
	}
	// What is already known: the unit of every module whose source key is the
	// one of the earlier build.
	have := map[string]*vm.Library{}
	haveKey := map[string]string{}
	need := map[string]bool{}
	var cand []unitRec
	for _, m := range user {
		if r, ok := prev[m.Key]; ok && r.SrcKey == src[m.Key] && store != nil {
			cand = append(cand, r)
		} else {
			need[m.Key] = true
		}
	}
	got := make([]*vm.Library, len(cand))
	parallel(len(cand), func(i int) {
		if lib, ok := store.get(cand[i].UnitKey); ok && lib.Name == cand[i].Key {
			got[i] = lib
		}
	})
	for i, r := range cand {
		if got[i] != nil {
			have[r.Key], haveKey[r.Key] = got[i], r.UnitKey
		} else {
			need[r.Key] = true
		}
	}
	fresh := map[string]*vm.Library{} // compiled in this build
	first := mods                     // the modules as loaded; compiling them uses them up
	round := func(set map[string]bool) error {
		if len(set) == 0 {
			return nil
		}
		st.Rounds++
		units, err := compileSet(abs, opts, rec, set, user, have, fresh, async, st, &first)
		if err != nil {
			return err
		}
		for k, u := range units {
			fresh[k] = u
			delete(have, k)
		}
		return nil
	}
	if err := round(need); err != nil {
		return nil, err
	}
	// Interface closures, in link order. A module is redone when a unit it
	// was compiled against may have changed: a dependency to be redone, or
	// whose interface is not the one its earlier build recorded.
	ifc := map[string]string{}
	redo := map[string]bool{}
	for _, m := range user {
		deps := userDeps(m)
		bad := false
		for _, d := range deps {
			bad = bad || redo[d.Key]
			// A reused unit was compiled against the interfaces its build
			// recorded; one that is not the same now makes it stale.
			if r, ok := prev[d.Key]; !need[m.Key] && !bad && (!ok || r.Ifc != ifc[d.Key]) {
				bad = true
			}
		}
		if bad {
			redo[m.Key] = true
			continue
		}
		lib := fresh[m.Key]
		if lib == nil {
			lib = have[m.Key]
		}
		ifc[m.Key] = ifcOf(lib, deps, ifc)
	}
	if err := round(redo); err != nil {
		return nil, err
	}
	for _, m := range user {
		if redo[m.Key] {
			ifc[m.Key] = ifcOf(fresh[m.Key], userDeps(m), ifc)
		}
	}
	// The standard unit.
	t0 := time.Now()
	sr := <-stdDone
	if sr.err != nil {
		return nil, sr.err
	}
	std := sr.lib
	if sr.fresh {
		if data, err := std.Marshal(); err == nil {
			store.put("units", "std-"+stdKey+".unit", data)
		}
	}
	order := []*vm.Library{std}
	ix := unitIndex{Schema: unitSchema}
	var writes []unitWrite
	for _, m := range user {
		lib, isNew := fresh[m.Key], true
		if lib == nil {
			lib, isNew = have[m.Key], false
		}
		var depIfc []string
		for _, d := range userDeps(m) {
			depIfc = append(depIfc, ifc[d.Key])
		}
		key := hashOf(append([]string{src[m.Key]}, depIfc...)...)
		if isNew {
			if store != nil {
				writes = append(writes, unitWrite{key, lib})
			}
			st.Compiled++
		} else {
			if haveKey[m.Key] != key {
				return nil, fmt.Errorf("%w: unit of %s was built against other interfaces", vm.ErrStale, m.Name)
			}
			st.Reused++
		}
		ix.Mods = append(ix.Mods, unitRec{Key: m.Key, SrcKey: src[m.Key], Iface: iface(lib), Ifc: ifc[m.Key], UnitKey: key})
		order = append(order, lib)
	}
	// The units are written while they are linked.
	stored := make(chan struct{})
	go func() {
		parallel(len(writes), func(i int) {
			if data, err := writes[i].lib.Marshal(); err == nil {
				store.put("units", writes[i].key+".unit", data)
			}
		})
		close(stored)
	}()
	st.Store += time.Since(t0)
	t0 = time.Now()
	p, err := vm.LinkUnits(order)
	st.Link = time.Since(t0)
	t0 = time.Now()
	<-stored
	st.Store += time.Since(t0)
	if err != nil {
		return nil, err
	}
	if store != nil {
		if data, err := json.Marshal(ix); err == nil {
			store.put("index", index, data)
		}
	}
	return p, nil
}

func sortedCopy(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

// ifcOf is the interface closure of a module: its own interface and those of
// its dependencies.
func ifcOf(lib *vm.Library, deps []*Module, ifc map[string]string) string {
	parts := []string{iface(lib)}
	for _, d := range deps {
		parts = append(parts, ifc[d.Key])
	}
	return hashOf(parts...)
}

// compileSet compiles the modules of set from source, with every other user
// module read from its unit's declarations (a unit in have, or one compiled
// in this build), and returns their units.
func compileSet(abs string, opts BuildOptions, rec *recorder, set map[string]bool, user []*Module, have, fresh map[string]*vm.Library, async bool, st *UnitStats, first *[]*Module) (map[string]*vm.Library, error) {
	known := func(k string) *vm.Library {
		if l := fresh[k]; l != nil && !set[k] {
			return l
		}
		return have[k]
	}
	o := opts
	o.unitDecl = func(k string) (*vm.Library, bool) {
		if set[k] {
			return nil, false
		}
		l := known(k)
		return l, l != nil
	}
	t0 := time.Now()
	var all []*Module
	if *first != nil && len(set) == len(user) { // everything is source: the program as it was loaded
		all, *first = *first, nil
	} else {
		var err error
		if all, err = LoadProgram(abs, rec.read, o); err != nil {
			return nil, err
		}
		*first = nil // the checker has changed the modules
	}
	roots := map[*Module]bool{}
	var ids []string
	for _, m := range all {
		if set[m.Key] {
			roots[m] = true
			ids = append(ids, unitOf(m))
		}
	}
	if len(roots) != len(set) {
		return nil, fmt.Errorf("the modules of the program changed while it was built")
	}
	st.Load += time.Since(t0)
	t0 = time.Now()
	var rootMods []*Module
	for _, m := range all {
		if roots[m] {
			rootMods = append(rootMods, m)
		}
	}
	srcs := sources(rootMods) // meanwhile, for the declarations
	r, err := compileRoundTimed(roundOf(all, roots), async, st)
	if err != nil {
		return nil, err
	}
	t0 = time.Now()
	units, err := vm.Split(r.prog, r.um, ids, carryFunc(all, known))
	if err != nil {
		return nil, err
	}
	inferred := inferredFields(r.info)
	for _, m := range rootMods {
		d, err := r.decls(m, inferred, srcs(m))
		if err != nil {
			return nil, err
		}
		u := units[unitOf(m)]
		u.Decl, u.IRItems, u.Std = d.Decl, d.IRItems, d.Std
	}
	st.Split += time.Since(t0)
	return units, nil
}

// compileRoundTimed is compileRound that adds its phases to st.
func compileRoundTimed(mods []*Module, async bool, st *UnitStats) (*unitRound, error) {
	t0 := time.Now()
	info, err := checkAll(mods, checkOpts{units: true, async: async})
	if err != nil {
		return nil, err
	}
	st.Check += time.Since(t0)
	t0 = time.Now()
	p, g, err := compile(mods[len(mods)-1].File, info, nil)
	if err != nil {
		return nil, err
	}
	um := ownership(mods, info, g)
	st.Codegen += time.Since(t0)
	return &unitRound{mods: mods, info: info, prog: p, um: um}, nil
}

// unitWrite is a unit to store under its key.
type unitWrite struct {
	key string
	lib *vm.Library
}

// stdUnit is the result of making the standard unit.
type stdUnit struct {
	lib   *vm.Library
	fresh bool
	err   error
}

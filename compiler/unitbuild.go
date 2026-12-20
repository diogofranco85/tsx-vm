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
	unitSchema = "55b-2"
	// unitMinModules is how many user modules make the unit pipeline worth
	// its cost; a smaller program is a whole-program build.
	unitMinModulesDefault = 16
)

// unitMinModules is a variable for the tests.
var unitMinModules = unitMinModulesDefault

// UnitCacheOn reports whether the unit pipeline may be used (stage 55b): on
// unless TSV_UNIT_CACHE=off (`--no-unit-cache` sets it).
func UnitCacheOn() bool { return os.Getenv("TSV_UNIT_CACHE") != "off" }

// UnitStats is what a unit build did (`tsv build --timings`).
type UnitStats struct {
	// Modules is the number of user modules, Reused those whose unit came
	// from the cache, Compiled those that were compiled, Rounds the number
	// of compile rounds that ran (0 when everything was reused).
	Modules, Reused, Compiled, Rounds              int
	Load, Read, Check, Codegen, Split, Link, Store time.Duration
	// Fast is a build that did not load the modules whose files are as they were.
	Fast bool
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
	// What the fast path needs without loading the module: the file it was
	// read from, the hash of what it imports (Shape), its user imports.
	Path  string   `json:"path,omitempty"`
	Name  string   `json:"name,omitempty"`
	Shape string   `json:"shape,omitempty"`
	Deps  []string `json:"deps,omitempty"`
}

// unitIndex is the record of the last unit build of an entry. Meta (what the
// build read) and the program-wide facts let the next build skip loading the
// modules whose files did not change (phase 7); nil Meta: no fast path.
type unitIndex struct {
	Schema string     `json:"schema"`
	Mods   []unitRec  `json:"mods"`
	Meta   *cacheMeta `json:"meta,omitempty"`
	Ctx    string     `json:"ctx,omitempty"`
	Std    []string   `json:"std,omitempty"`
	Errs   bool       `json:"errs,omitempty"`
	Async  bool       `json:"async,omitempty"`
}

// umod is a user module as the build needs it: enough to key, order and
// link it without the loaded module.
type umod struct {
	Key, Name, Path, Shape string
	Deps                   []string // user imports, in order
}

// shapeOf hashes what a module's key reads of its imports and flags: when it
// is the same, an edit of the source did not change what the build sees of
// the module's place in the program.
func shapeOf(m *Module) string {
	parts := []string{strconv.FormatBool(m.File.UsesAsync), strconv.FormatBool(m.File.UsesErrors)}
	for _, ri := range m.imports {
		parts = append(parts, ri.decl.Ref.Path, ri.target.Key)
	}
	parts = append(parts, "deps")
	for _, d := range m.deps {
		parts = append(parts, d.Key)
	}
	return hashOf(parts...)
}

func umodOf(m *Module, rec *recorder) *umod {
	u := &umod{Key: m.Key, Name: m.Name, Shape: shapeOf(m)}
	if _, ok := rec.files[m.Key]; ok && m.src != "" {
		u.Path = m.Key
	}
	for _, d := range userDeps(m) {
		u.Deps = append(u.Deps, d.Key)
	}
	return u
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
	var ix *unitIndex
	if store != nil && index != "" {
		ix = readIndex(store.path("index", index))
	}
	if ix != nil {
		if p, mods, ok := fastUnits(abs, opts, rec, store, index, ix, st); ok {
			return p, mods, nil
		}
		*st = UnitStats{}
		*rec = recorder{files: map[string]string{}}
	}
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
	var um []*umod
	src := map[string]string{}
	async := programAsync(mods)
	for _, m := range user {
		um = append(um, umodOf(m, rec))
		src[m.Key] = srcKey(m, ctx, async)
	}
	var prev map[string]unitRec
	if ix != nil {
		prev = recMap(ix)
	}
	lp := &linkPlan{abs: abs, opts: opts, rec: rec, store: store, index: index, mods: mods, user: um, src: src, ctx: ctx}
	lp.keys, lp.errs, lp.async = stdPart(mods)
	mods, user = nil, nil // the checker uses them up; do not hold the syntax trees
	p, err := lp.link(prev, st)
	if err != nil && prev != nil { // a stale or damaged unit: once more from nothing
		*st = UnitStats{Load: st.Load}
		mods, err = LoadProgram(abs, rec.read, opts)
		if err != nil {
			return nil, nil, err
		}
		lp.first, lp.mods, lp.all, lp.light = nil, mods, nil, nil
		mods = nil
		p, err = lp.link(nil, st)
	}
	if err != nil {
		return nil, nil, errNoUnits{err.Error()}
	}
	return p, lp.metaMods(), nil
}

func readIndex(path string) *unitIndex {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var ix unitIndex
	if json.Unmarshal(data, &ix) != nil || ix.Schema != unitSchema {
		return nil
	}
	return &ix
}

func recMap(ix *unitIndex) map[string]unitRec {
	out := map[string]unitRec{}
	for _, r := range ix.Mods {
		out[r.Key] = r
	}
	return out
}

// fastUnits is the build of a program whose last build left an index with
// its Meta (phase 7): when only the sources of some modules changed, the
// others are not parsed, only read as the declarations of their units. A
// changed module that imports otherwise than before (or flips the
// program-wide async, error or standard-module facts) is not a fast edit: ok
// is false and the caller loads the whole program.
func fastUnits(abs string, opts BuildOptions, rec *recorder, store *unitStore, index string, ix *unitIndex, st *UnitStats) (*vm.Program, []*Module, bool) {
	if ix.Meta == nil || ix.Ctx == "" || len(ix.Mods) == 0 {
		return nil, nil, false
	}
	isSrc := map[string]bool{}
	for _, r := range ix.Mods {
		if r.Path == "" {
			return nil, nil, false
		}
		isSrc[r.Path] = true
	}
	changed, ok := ix.Meta.changes(abs, isSrc)
	if !ok || len(changed) == 0 {
		return nil, nil, false
	}
	lp := &linkPlan{abs: abs, opts: opts, rec: rec, store: store, index: index, ctx: ix.Ctx, fast: map[string]bool{},
		keys: ix.Std, errs: ix.Errs, async: ix.Async}
	lp.src = map[string]string{}
	for _, r := range ix.Mods {
		lp.user = append(lp.user, &umod{Key: r.Key, Name: r.Name, Path: r.Path, Shape: r.Shape, Deps: r.Deps})
		lp.src[r.Key] = r.SrcKey
	}
	for _, p := range changed {
		lp.fast[p] = true
		lp.src[p] = ""
	}
	p, err := lp.link(recMap(ix), st)
	if err != nil {
		return nil, nil, false
	}
	st.Fast = true
	return p, lp.metaMods(), true
}

// linkPlan is what a unit build knows before it compiles: the user modules
// (as the index or the loader gave them), their source keys and the
// program-wide facts. fast is set for a build that did not load the program:
// the changed modules (their source key is not known until they are loaded).
type linkPlan struct {
	abs         string
	opts        BuildOptions
	rec         *recorder
	store       *unitStore
	index       string
	mods        []*Module // the program as loaded; nil in a fast build
	user        []*umod
	src         map[string]string
	ctx         string
	keys        []string
	errs, async bool
	fast        map[string]bool
	first       []*Module
	all         []*Module // the modules of the last round's load
	light       []*Module
}

// metaMods are the modules the stage 54 entry's dependencies are taken from.
func (lp *linkPlan) metaMods() []*Module {
	if lp.light != nil {
		return lp.light
	}
	if lp.all != nil {
		return lp.all
	}
	return lp.mods
}

// lightMods keeps of the modules what rec.meta reads (their package
// context), so the syntax trees can be freed before the link.
func lightMods(mods []*Module) []*Module {
	seen := map[*pkgCtx]bool{}
	out := []*Module{}
	for _, m := range mods {
		if !seen[m.ctx] {
			seen[m.ctx] = true
			out = append(out, &Module{ctx: m.ctx})
		}
	}
	return out
}

// link is the build proper: decide which modules to compile, compile them in
// at most two rounds, link every unit.
func (lp *linkPlan) link(prev map[string]unitRec, st *UnitStats) (*vm.Program, error) {
	abs, opts, rec, store, index := lp.abs, lp.opts, lp.rec, lp.store, lp.index
	user, src, ctx, async := lp.user, lp.src, lp.ctx, lp.async
	keys, errs := lp.keys, lp.errs
	lp.first = lp.mods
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
	tRead := time.Now()
	got := make([]*vm.Library, len(cand))
	parallel(len(cand), func(i int) {
		if lib, ok := store.get(cand[i].UnitKey); ok && lib.Name == cand[i].Key {
			got[i] = lib
		}
	})
	st.Read = time.Since(tRead)
	for i, r := range cand {
		if got[i] != nil {
			have[r.Key], haveKey[r.Key] = got[i], r.UnitKey
		} else {
			need[r.Key] = true
		}
	}
	fresh := map[string]*vm.Library{} // compiled in this build
	first := &lp.first                // the modules as loaded; compiling them uses them up
	round := func(set map[string]bool) error {
		if len(set) == 0 {
			return nil
		}
		st.Rounds++
		units, all, err := compileSet(abs, opts, rec, set, len(user), have, fresh, async, st, first)
		if err != nil {
			return err
		}
		lp.all = all
		for k, u := range units {
			fresh[k] = u
			delete(have, k)
		}
		return nil
	}
	if err := round(need); err != nil {
		return nil, err
	}
	if lp.fast != nil {
		if err := lp.checkFast(); err != nil {
			return nil, err
		}
	}
	// Interface closures, in link order. A module is redone when a unit it
	// was compiled against may have changed: a dependency to be redone, or
	// whose interface is not the one its earlier build recorded.
	ifc := map[string]string{}
	redo := map[string]bool{}
	for _, m := range user {
		deps := m.Deps
		bad := false
		for _, d := range deps {
			bad = bad || redo[d]
			// A reused unit was compiled against the interfaces its build
			// recorded; one that is not the same now makes it stale.
			if r, ok := prev[d]; !need[m.Key] && !bad && (!ok || r.Ifc != ifc[d]) {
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
			ifc[m.Key] = ifcOf(fresh[m.Key], m.Deps, ifc)
		}
	}
	lp.light = lightMods(lp.metaMods())
	lp.all, lp.mods, lp.first = nil, nil, nil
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
		for _, d := range m.Deps {
			depIfc = append(depIfc, ifc[d])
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
		ix.Mods = append(ix.Mods, unitRec{Key: m.Key, SrcKey: src[m.Key], Iface: iface(lib), Ifc: ifc[m.Key], UnitKey: key,
			Path: m.Path, Name: m.Name, Shape: m.Shape, Deps: m.Deps})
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
	ix.Ctx, ix.Std, ix.Errs, ix.Async = ctx, keys, errs, async
	if mm := lp.metaMods(); mm != nil && store != nil {
		fast := true
		for _, m := range user {
			fast = fast && m.Path != ""
		}
		if meta, ok := rec.meta(abs, mm); ok && fast {
			ix.Meta = meta
		}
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
func ifcOf(lib *vm.Library, deps []string, ifc map[string]string) string {
	parts := []string{iface(lib)}
	for _, d := range deps {
		parts = append(parts, ifc[d])
	}
	return hashOf(parts...)
}

// compileSet compiles the modules of set from source, with every other user
// module read from its unit's declarations (a unit in have, or one compiled
// in this build), and returns their units.
func compileSet(abs string, opts BuildOptions, rec *recorder, set map[string]bool, nUser int, have, fresh map[string]*vm.Library, async bool, st *UnitStats, first *[]*Module) (map[string]*vm.Library, []*Module, error) {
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
	if *first != nil && len(set) == nUser { // everything is source: the program as it was loaded
		all, *first = *first, nil
	} else {
		var err error
		if all, err = LoadProgram(abs, rec.read, o); err != nil {
			return nil, nil, err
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
		return nil, nil, fmt.Errorf("the modules of the program changed while it was built")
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
		return nil, nil, err
	}
	t0 = time.Now()
	units, err := vm.Split(r.prog, r.um, ids, carryFunc(all, known))
	if err != nil {
		return nil, nil, err
	}
	inferred := inferredFields(r.info)
	for _, m := range rootMods {
		d, err := r.decls(m, inferred, srcs(m))
		if err != nil {
			return nil, nil, err
		}
		u := units[unitOf(m)]
		u.Decl, u.IRItems, u.Std = d.Decl, d.IRItems, d.Std
	}
	st.Split += time.Since(t0)
	return units, all, nil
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

// checkFast confirms, once the changed modules are loaded, that the fast
// build was sound: each of them imports what its record says, so neither the
// resolution, nor the standard modules, nor the program-wide async and error
// facts moved. It also gives them their source keys.
func (lp *linkPlan) checkFast() error {
	byKey := map[string]*Module{}
	for _, m := range lp.all {
		byKey[m.Key] = m
	}
	for _, u := range lp.user {
		if !lp.fast[u.Key] {
			continue
		}
		m := byKey[u.Key]
		if m == nil || m.src == "" {
			return fmt.Errorf("%s was not loaded from source", u.Name)
		}
		if shapeOf(m) != u.Shape {
			return fmt.Errorf("%s imports otherwise than before", u.Name)
		}
		lp.src[u.Key] = srcKey(m, lp.ctx, lp.async)
	}
	return nil
}

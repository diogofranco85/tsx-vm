package compiler

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// `tsv dev` builds (stage 25, spec/hotreload.md). A dev build is the normal
// build plus two things: the facts vm.Plan compares (an Image), and a seed
// taken from the image already running. The seed keeps every index the
// running program may have baked into live frames, closures and shapes: a
// function keeps its table index through its key, a type through its name,
// and the constants, natives and files only grow. The result is a program the
// running VM can be moved to without translating anything.

// BuildImage loads, checks and compiles the program whose entry is entry,
// reading sources through read. With prior (the image now running) indices
// stay compatible with it. It also returns the files the program is made of
// (absolute paths, even when the build fails after loading), which is what
// the watcher polls.
func BuildImage(entry string, read ReadFunc, prior *vm.Image, opts ...BuildOptions) (*vm.Image, []string, error) {
	mods, err := LoadProgram(entry, read, opts...)
	if err != nil {
		return nil, nil, err
	}
	var files []string
	for _, m := range mods {
		if filepath.IsAbs(m.Key) {
			files = append(files, m.Key)
		}
	}
	info, err := checkModules(mods)
	if err != nil {
		return nil, files, err
	}
	img, err := imageOf(mods, info, prior)
	return img, files, err
}

// imageOf generates the program of checked modules and the facts about it that
// the next seeded build compares or keeps (shared by `tsv dev` and `tsv repl`).
func imageOf(mods []*Module, info *Info, prior *vm.Image) (*vm.Image, error) {
	p, g, err := compile(mods[len(mods)-1].File, info, prior)
	if err != nil {
		return nil, err
	}
	img := &vm.Image{Prog: p, Funcs: make([]vm.FuncMeta, len(p.Functions)), TypeSigs: g.typeSigs, Literals: info.Literals}
	for i, sym := range info.GlobalSyms {
		if sym == nil { // a seeded global nothing declares any more (`tsv repl`)
			img.Globals = append(img.Globals, info.Globals[i]+": null")
			continue
		}
		img.Globals = append(img.Globals, info.Globals[i]+": "+sym.Type.String())
	}
	for i := range info.Funcs {
		sig := info.Sigs[i]
		var ps []string
		for _, t := range sig.Params {
			ps = append(ps, t.String())
		}
		meta := vm.FuncMeta{Key: g.keys[i], Sig: "(" + strings.Join(ps, ", ") + ") => " + sig.Result.String(), Fixed: true, Parent: -1}
		if parent, nested := info.Parent[info.Funcs[i]]; nested {
			meta.Fixed, meta.Parent = false, g.fnIdx(info.FuncOf[parent])
		}
		img.Funcs[g.fnIdx(i)] = meta
	}
	if prior != nil {
		for i := range img.Funcs {
			if img.Funcs[i].Key == "" {
				// A function that no longer exists keeps its slot. One moved to a
				// fresh slot (freshen) leaves its old body there, with its key retired.
				img.Funcs[i] = prior.Funcs[i]
				if g.vacated[i] {
					img.Funcs[i].Key = "~" + img.Funcs[i].Key
				}
			}
		}
	}
	return img, nil
}

// funcKeys names every function so that it can be found again in the next
// build: top-level functions and methods by file and name, nested ones by
// their parent's key and their own name, with an ordinal for repeats.
func funcKeys(info *Info) []string {
	keys := make([]string, len(info.Funcs))
	seen := map[string]int{}
	for i, fn := range info.Funcs {
		key := fileName(fn.Pos.File) + ":" + fn.Name
		if p, ok := info.Parent[fn]; ok {
			key = keys[info.FuncOf[p]] + "/" + fn.Name
		}
		if n := seen[key]; n > 0 {
			seen[key]++
			key = fmt.Sprintf("%s#%d", key, n)
		} else {
			seen[key] = 1
		}
		keys[i] = key
	}
	return keys
}

// seed starts the tables from the running image's.
func (g *gen) seed(prior *vm.Image) {
	g.prior = prior
	p := prior.Prog
	g.constants = append(g.constants, p.Constants...)
	for i, c := range p.Constants {
		g.pool[poolKeyOf(c)] = i
	}
	g.natives = append(g.natives, p.Natives...)
	g.vtypes = append([]vm.VTNode(nil), p.VTypes...)
	g.vtIdx = map[string]uint32{}
	for i, n := range g.vtypes {
		if i > 0 {
			g.vtIdx[vtKey(n)] = uint32(i)
		}
	}
	for i, n := range g.natives {
		g.nativePool[nativeKey(n.Name, int(n.ArgCount), n.Params, n.Result)] = i
	}
	g.prog.Files = append([]string(nil), p.Files...)
	g.types = append([]vm.TypeInfo(nil), p.Types...)
	g.typeSigs = append([][]string(nil), prior.TypeSigs...)
	g.claimed = map[int]bool{}
	g.seedTyp = map[string]int{}
	for i := 1; i < len(p.Types); i++ {
		if key := seedTypeKey(p.Types[i], p.Files); g.seedTyp[key] == 0 {
			g.seedTyp[key] = i
		}
	}
	have := map[string]int{}
	for i, m := range prior.Funcs {
		have[m.Key] = i
	}
	next := len(prior.Funcs)
	g.freshNext = next
	g.remap = make([]int, len(g.keys))
	for i, key := range g.keys {
		if j, ok := have[key]; ok {
			g.remap[i] = j
			delete(have, key)
		} else {
			g.remap[i] = next
			next++
		}
	}
	g.freshNext = next
	g.fresh = map[int]bool{}
	g.vacated = map[int]bool{}
}

// freshen moves to a new slot each nested function whose old body cannot be
// reached from old code that resumes (vm.NeedsFreshSlot), and reports whether
// any moved: the callers' MAKE_CLOSURE indices change, so the code is built
// again until nothing moves. The old slot keeps the old body.
func (g *gen) freshen(outs []*vm.Function) bool {
	if g.remap == nil {
		return false
	}
	moved := false
	old := g.prior.Prog.Functions
	for i, fn := range g.info.Funcs {
		parent, nested := g.info.Parent[fn]
		j := g.remap[i]
		if !nested || j >= len(old) || g.fresh[i] {
			continue
		}
		pi := g.info.FuncOf[parent]
		pj := g.remap[pi]
		parentChanged := pj >= len(old) || vm.CodeChanged(old[pj], outs[pi])
		if vm.NeedsFreshSlot(old[j], outs[i], parentChanged) {
			g.fresh[i] = true
			g.vacated[j] = true
			g.remap[i] = g.freshNext
			g.freshNext++
			moved = true
		}
	}
	return moved
}

func poolKeyOf(c vm.Constant) poolKey {
	switch c.Kind {
	case vm.ConstNumber:
		return poolKey{kind: c.Kind, bits: math.Float64bits(c.Num)}
	case vm.ConstI32:
		return poolKey{kind: c.Kind, bits: uint64(uint32(c.I32))}
	case vm.ConstI64:
		return poolKey{kind: c.Kind, bits: uint64(c.I64)}
	}
	return poolKey{kind: c.Kind, str: c.Str}
}

// seedTypeKey identifies a type across builds: a class by name and file (its
// line moves when code above it changes), a view by its name.
func seedTypeKey(t vm.TypeInfo, files []string) string {
	if t.Kind == vm.TypeClass {
		file := ""
		if int(t.File) < len(files) {
			file = files[t.File]
		}
		return "c:" + t.Name + "@" + file
	}
	return "v:" + t.Name
}

// fnIdx is where function i of the checker goes in the function table.
func (g *gen) fnIdx(i int) int {
	if g.remap == nil {
		return i
	}
	return g.remap[i]
}

// claim reserves the type table entry of t: the one it had in the running
// program, or a new one at the end.
func (g *gen) claim(t Type) int {
	key := "v:" + t.String()
	if t.IsClass() {
		file := ""
		if k := t.obj().class; k.decl != nil && !isPrelude(fileName(k.decl.Pos.File)) && k.decl.Pos.File != 0 {
			file = fileName(k.decl.Pos.File)
		}
		key = "c:" + t.String() + "@" + file
	}
	if i := g.seedTyp[key]; i != 0 && !g.claimed[i] {
		g.claimed[i] = true
		return i
	}
	g.types = append(g.types, vm.TypeInfo{})
	g.typeSigs = append(g.typeSigs, nil)
	return len(g.types) - 1
}

// keepTypes checks that every class of the running program still exists. A
// view nobody mentions any more stays in the table as it was.
func (g *gen) keepTypes() error {
	if g.prior == nil {
		return nil
	}
	for i := 1; i < len(g.prior.Prog.Types); i++ {
		if t := g.prior.Prog.Types[i]; !g.claimed[i] && t.Kind == vm.TypeClass {
			return &vm.RestartError{Reason: fmt.Sprintf("class %s was removed", t.Name)}
		}
	}
	return nil
}

// place puts each compiled function at its slot. A function of the running
// program that has no counterpart any more stays where it was: nothing in the
// new code can call it, but values that already hold it still can.
func (g *gen) place(outs []*vm.Function) []*vm.Function {
	if g.remap == nil {
		return outs
	}
	n := max(len(g.prior.Prog.Functions), g.freshNext)
	funcs := make([]*vm.Function, n)
	copy(funcs, g.prior.Prog.Functions)
	for i, out := range outs {
		funcs[g.remap[i]] = out
	}
	return funcs
}

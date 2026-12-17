package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Compiled libraries (stage 39b, spec/bytecode.md "Compiled libraries",
// spec/decisions.md "Stage 39b").

// LibSuffix ends the name of a compiled library.
const LibSuffix = ".tsvl"

// LibUse is a compiled library linked into a program: the identity of its
// declarations (the Stub every one of them carries) and the library.
type LibUse struct {
	ID  string
	Lib *vm.Library
}

// readModule reads the module at abs: the file itself, or, for the
// `index.tsv` of a directory that has none, its `index.tsvl`.
func (l *loader) readModule(abs string) ([]byte, string, error) {
	data, err := l.read(abs)
	if err != nil && filepath.Base(abs) == "index.tsv" {
		lib := strings.TrimSuffix(abs, ".tsv") + LibSuffix
		if data, lerr := l.read(lib); lerr == nil {
			return data, lib, nil
		}
	}
	return data, abs, err
}

// parseLib reads a .tsvl: its declarations become the module the checker
// sees, its generic bodies are attached to the generic declarations, and a
// call of the stub of its own top-level code is added to the module.
func (l *loader) parseLib(key, name, source string, ctx *pkgCtx) (*Module, error) {
	lib, err := vm.UnmarshalLibrary([]byte(source))
	if err != nil {
		return nil, newError(name, 1, 1, "%v", err)
	}
	declName := strings.TrimSuffix(name, LibSuffix) + DeclSuffix
	m, err := l.parse(strings.TrimSuffix(key, LibSuffix)+DeclSuffix, declName, lib.Decl, ctx)
	if err != nil {
		return nil, err
	}
	l.mods[key] = m
	m.Lib = lib
	m.libPath = key
	f := m.File
	for _, n := range lib.Std {
		f.UsesErrors = f.UsesErrors || n == "<prelude:error>"
		f.UsesAsync = f.UsesAsync || n == "<prelude:async>"
	}
	if lib.IR != "" {
		irName := strings.TrimSuffix(name, LibSuffix) + ".ir.tsv"
		ir, err := Parse(lib.IR, irName)
		if err != nil {
			return nil, err
		}
		m.alias = append(m.alias, irName)
		for _, body := range ir.Funcs {
			decl := (*FuncDecl)(nil)
			for _, d := range f.Funcs {
				if d.Name == body.Name && len(d.TypeParams) > 0 {
					decl = d
				}
			}
			if decl == nil {
				return nil, newError(irName, body.Pos.Line, body.Pos.Col, "the library's generic body %q has no declaration in %s", body.Name, declName)
			}
			decl.Body, decl.Toks, decl.Extern, decl.Linked = body.Body, body.Toks, false, ""
		}
	}
	for _, d := range f.Funcs {
		if len(d.TypeParams) > 0 && d.Extern {
			return nil, newError(declName, d.NamePos.Line, d.NamePos.Col, "the generic function %q has no body in the library", d.Name)
		}
	}
	at := Pos{Line: 1, Col: 1, File: fileID(declName)}
	f.Funcs = append(f.Funcs, &FuncDecl{Pos: at, Name: vm.InitStub, NamePos: at, Result: &TypeNode{Pos: at, Name: "void"},
		Body: &Block{Pos: at}, Extern: true, Linked: declName})
	f.Stmts = append(f.Stmts, &ExprStmt{Pos: at, Expr: &Call{Pos: at, Callee: &Ident{Pos: at, Name: vm.InitStub}}})
	return m, nil
}

// libStd makes the standard modules the library's code needs part of the
// program: their state (globals) is shared with the library's.
func (l *loader) libStd(m *Module) error {
	for _, n := range m.Lib.Std {
		if isPrelude(n) {
			continue
		}
		dep, err := l.std(n)
		if err != nil {
			return newError(m.Name, 1, 1, "the library needs the standard module %q, which this tsv does not have", n)
		}
		have := false
		for _, d := range m.deps {
			have = have || d == dep
		}
		if !have {
			m.deps = append(m.deps, dep)
		}
	}
	return nil
}

// linkLibs links every compiled library of the program into p and proves the
// result: the library's bytecode is third-party code, so Verify runs even for
// an in-memory program.
func (g *gen) linkLibs() error {
	if len(g.info.Libs) == 0 {
		return g.noStubs()
	}
	if g.prior != nil {
		return fmt.Errorf("compiled libraries (.tsvl) are not supported by `tsv dev` and `tsv repl` yet: use the library's source")
	}
	for _, u := range g.info.Libs {
		if err := g.prog.Link(u.Lib, u.ID); err != nil {
			return g.linkError(u, err)
		}
	}
	if err := g.noStubs(); err != nil {
		return err
	}
	if err := vm.Verify(g.prog); err != nil {
		return fmt.Errorf("the linked libraries do not verify: %w", err)
	}
	return nil
}

// noStubs refuses a declaration nothing implements: a .d.tsv imported by
// itself, without the .tsvl it describes.
func (g *gen) noStubs() error {
	for i, fn := range g.info.Funcs {
		if fn.Extern && g.prog.Functions[g.fnIdx(i)].Stub != "" {
			return newError(fn.Linked, fn.NamePos.Line, fn.NamePos.Col, "%q is declared here but no compiled library implements it: import the .tsvl, not its .d.tsv", fn.Name)
		}
	}
	return nil
}

// linkError places a mismatch between a declaration and the library's
// bytecode at the declaration.
func (g *gen) linkError(u LibUse, err error) error {
	le, ok := err.(*vm.LinkError)
	if !ok {
		return newError(u.ID, 1, 1, "%v", err)
	}
	at := Pos{Line: 1, Col: 1, File: fileID(u.ID)}
	if le.Class {
		for _, k := range g.info.Classes {
			if k.decl != nil && k.decl.Linked == u.ID && k.name == le.Name {
				at = k.decl.NamePos
			}
		}
	} else {
		for _, fn := range g.info.Funcs {
			if fn.Linked == u.ID && fn.Name == le.Name {
				at = fn.NamePos
			}
		}
	}
	return newError(u.ID, at.Line, at.Col, "%s", le.Msg)
}

// LibraryResult is what `tsv build --lib` produces.
type LibraryResult struct {
	Name string
	Lib  *vm.Library
	// Decl is the text of the .d.tsv.
	Decl string
}

// BuildLibrary compiles the file at entry (and the files it imports) as a
// library: its program without the standard library's own top-level code, the
// declarations of everything the entry exports and the intermediate text of
// its generic functions.
func BuildLibrary(entry string, opts ...BuildOptions) (*LibraryResult, error) {
	mods, err := LoadProgram(entry, osRead, opts...)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSuffix(filepath.Base(entry), filepath.Ext(entry))
	var srcs []*libSource
	own := map[int]bool{}
	var std []string
	for _, m := range mods {
		if m.Lib != nil {
			return nil, newError(m.Name, 1, 1, "a compiled library cannot import another compiled library yet")
		}
		if m.Std {
			if n, ok := strings.CutPrefix(m.Key, "@std/"); ok {
				std = append(std, strings.TrimSuffix(n, ".tsv"))
			} else if isPrelude(m.Name) {
				std = append(std, m.Name)
			}
			continue
		}
		if !filepath.IsAbs(m.Key) || (m.ctx != nil && m.ctx.remote != nil) {
			return nil, newError(m.Name, 1, 1, "a compiled library may import only files of its own project and the standard library")
		}
		text, err := osRead(m.Key)
		if err != nil {
			return nil, err
		}
		s, err := newLibSource(m, string(text))
		if err != nil {
			return nil, err
		}
		srcs = append(srcs, s)
		own[fileID(m.Name)] = true
	}
	info, err := checkAll(mods, checkOpts{keep: func(m *Module, _ Stmt) bool { return !m.Std }, open: true})
	if err != nil {
		return nil, err
	}
	p, g, err := compile(mods[len(mods)-1].File, info, nil)
	if err != nil {
		return nil, err
	}
	inferred := map[*ClassDecl]map[string]string{}
	for _, k := range info.Classes {
		for _, f := range k.fields {
			if k.decl != nil && f.owner == k {
				if inferred[k.decl] == nil {
					inferred[k.decl] = map[string]string{}
				}
				inferred[k.decl][f.name] = f.typ.String()
			}
		}
	}
	_, decl, ir, err := generateDecls(srcs, name, func(d *ClassDecl, field string) string { return inferred[d][field] })
	if err != nil {
		return nil, err
	}
	stripNames(p)
	lib := &vm.Library{Name: name, Std: std, Decl: decl, IR: ir, Prog: p}
	byName := map[string][]uint32{}
	for i, fn := range info.Funcs {
		if _, nested := info.Parent[fn]; nested || !own[fn.Pos.File] || strings.Contains(fn.Name, "<") {
			continue
		}
		byName[fn.Name] = append(byName[fn.Name], uint32(g.fnIdx(i)))
	}
	for n, idx := range byName {
		if len(idx) == 1 {
			lib.Funcs = append(lib.Funcs, vm.LibRef{Name: n, Index: idx[0]})
		}
	}
	classes := map[string][]uint32{}
	for _, k := range info.Classes {
		if k.decl != nil && own[k.decl.Pos.File] && len(k.decl.TypeParams) == 0 && k.tenv == nil {
			classes[k.typ.String()] = append(classes[k.typ.String()], uint32(g.typeIndex(k.typ)))
		}
	}
	for n, idx := range classes {
		if len(idx) == 1 {
			lib.Classes = append(lib.Classes, vm.LibRef{Name: n, Index: idx[0]})
		}
	}
	sort.Slice(lib.Funcs, func(i, j int) bool { return lib.Funcs[i].Name < lib.Funcs[j].Name })
	sort.Slice(lib.Classes, func(i, j int) bool { return lib.Classes[i].Name < lib.Classes[j].Name })
	return &LibraryResult{Name: name, Lib: lib, Decl: decl}, nil
}

// stripNames drops what only a debugger reads (local and upvalue names,
// columns): bytecode only makes the code harder to read, but there is no
// reason to ship the names too. Lines and files stay, for stack traces, and the
// types' files stay: the linker tells a library's class from the standard
// library's by them.
func stripNames(p *vm.Program) {
	for _, f := range p.Functions {
		f.Locals, f.LocalNames = nil, nil
		for i := range f.Upvalues {
			f.Upvalues[i].Name, f.Upvalues[i].Type = "", ""
		}
		for i := range f.Lines {
			f.Lines[i].Col = 0
		}
	}
}

// WriteLibrary writes <name>.tsvl and <name>.d.tsv into dir (or to out, the
// .tsvl path) and checks the result the way a consumer would.
func WriteLibrary(r *LibraryResult, out string) (tsvl, dtsv string, err error) {
	data, err := r.Lib.Marshal()
	if err != nil {
		return "", "", err
	}
	tsvl = out
	dtsv = strings.TrimSuffix(out, LibSuffix) + DeclSuffix
	if err := os.WriteFile(tsvl, data, 0o644); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(dtsv, []byte(r.Decl), 0o644); err != nil {
		return "", "", err
	}
	return tsvl, dtsv, nil
}

// CheckLibrary links the library at path into a program that imports every
// export, as a consumer would: the declarations must parse, check and match
// the bytecode, and the whole must verify.
func CheckLibrary(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lib, err := vm.UnmarshalLibrary(data)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	f, err := Parse(lib.Decl, lib.Name+DeclSuffix)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range f.Exports {
		names = append(names, e.Local)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	src := fmt.Sprintf("import { %s } from %q;\n", strings.Join(names, ", "), "./"+filepath.Base(abs))
	entry := filepath.Join(filepath.Dir(abs), "$check.tsv")
	mods, err := loadFrom(entry, src, osRead, BuildOptions{SkipSignatures: true})
	if err != nil {
		return err
	}
	_, err = buildModules(mods)
	return err
}

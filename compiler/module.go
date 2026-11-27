package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/diogofranco85/tsx-vm/stdlib"
	"github.com/diogofranco85/tsx-vm/vm"
)

// Modules and linking (stage 13); see spec/types.md section 13.
//
// A program is the entry file plus every file it imports, parsed once each
// and ordered by a post-order depth-first walk of the imports, so a module's
// dependencies always come before it and an import cycle is an error. The
// checker then checks the modules in that order, each with a name
// environment of its own, and the code generator emits one `<module>`
// function that runs every module's top level once, in that same order.

// Module is one source file of a program.
type Module struct {
	// Key identifies the module: an absolute path, "@std/name.tsv" or
	// "<prelude:name>". Name is how diagnostics and stack traces call it.
	Key, Name string
	// Dir is the directory the `internal` rule compares; empty for the
	// standard library, whose modules have no `internal` exports.
	Dir string
	// Std marks an embedded standard-library module or prelude chunk.
	Std  bool
	File *File
	// deps are the modules this one imports, in import order, followed by
	// the implicit standard-library modules it mentions.
	deps []*Module
	// imports pairs each import statement with its target.
	imports []resolvedImport
	// implicit are the standard modules whose exports this one sees as
	// globals (Map, JSON...).
	implicit []*Module
	// exports are the bindings other modules may import, by exported name.
	exports map[string]*exportEntry
	env     *modEnv
	state   int // 1 visiting, 2 done
}

type resolvedImport struct {
	decl   *ImportDecl
	target *Module
}

// exportEntry is an exported binding: the name it has in the environment of
// module mod. internal is the directory an `internal` export is restricted
// to, "" when it is not.
type exportEntry struct {
	mod      *Module
	name     string
	internal string
	pos      Pos
}

// stdSpecifiers maps the import specifiers of the standard library, without
// the optional `node:` prefix, to the embedded module that provides them.
var stdSpecifiers = map[string]string{
	"fs": "fs", "path": "path", "fs/promises": "fs_promises", "process": "process",
	"buffer": "bytes", "crypto": "crypto", "url": "url", "dotenv": "dotenv", "logger": "logger",
	"net": "net", "http": "http",
}

// stdModuleKey is the key of an embedded standard-library module.
func stdModuleKey(name string) string { return "@std/" + name + ".tsv" }

// ReadFunc reads a source file.
type ReadFunc func(path string) ([]byte, error)

type loader struct {
	read  ReadFunc
	entry string // display root: the directory of the entry file
	mods  map[string]*Module
	order []*Module
	stack []*Module
}

// displayName is the name of a source file in diagnostics: the path relative
// to the entry file's directory, with forward slashes.
func (l *loader) displayName(abs string) string {
	rel, err := filepath.Rel(l.entry, abs)
	if err != nil {
		return filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}

// LoadProgram reads and parses the entry file and everything it imports, and
// returns the modules in link order: standard-library chunks, then each
// module after its dependencies, the entry last. The entry's diagnostics use
// its base name; other files are named relative to its directory.
func LoadProgram(entry string, read ReadFunc) ([]*Module, error) {
	abs, err := filepath.Abs(entry)
	if err != nil {
		return nil, err
	}
	src, err := read(abs)
	if err != nil {
		return nil, err
	}
	return loadFrom(abs, string(src), read)
}

// loadFrom is LoadProgram for an entry whose source is already in hand.
func loadFrom(abs, source string, read ReadFunc) ([]*Module, error) {
	l := &loader{read: read, entry: filepath.Dir(abs), mods: map[string]*Module{}}
	m, err := l.parse(abs, filepath.Base(abs), source)
	if err != nil {
		return nil, err
	}
	if err := l.visit(m); err != nil {
		return nil, err
	}
	return l.finish()
}

func (l *loader) parse(key, name, source string) (*Module, error) {
	f, err := Parse(source, name)
	if err != nil {
		return nil, err
	}
	m := &Module{Key: key, Name: name, File: f, Std: isStdFile(name)}
	if !m.Std {
		m.Dir = filepath.Dir(key)
	}
	l.mods[key] = m
	return m, nil
}

// visit loads m's dependencies depth-first and appends m to the order.
func (l *loader) visit(m *Module) error {
	m.state = 1
	l.stack = append(l.stack, m)
	for _, d := range m.File.Imports {
		dep, err := l.resolve(m, d.Ref)
		if err != nil {
			return err
		}
		m.imports = append(m.imports, resolvedImport{decl: d, target: dep})
		m.deps = append(m.deps, dep)
	}
	if err := l.implicitStd(m); err != nil {
		return err
	}
	for _, dep := range m.deps {
		switch dep.state {
		case 1:
			return l.cycle(m, dep, importPos(m, dep))
		case 0:
			if err := l.visit(dep); err != nil {
				return err
			}
		}
	}
	l.stack = l.stack[:len(l.stack)-1]
	m.state = 2
	l.order = append(l.order, m)
	return nil
}

// importPos is where m imports dep, for a diagnostic about that import.
func importPos(m, dep *Module) Pos {
	for _, ri := range m.imports {
		if ri.target == dep {
			return ri.decl.Ref.Pos
		}
	}
	return Pos{}
}

// cycle reports `a -> b -> a`: the chain of imports from the module that is
// imported again, through the one that imports it, back to it.
func (l *loader) cycle(from, again *Module, at Pos) error {
	var chain []string
	start := false
	for _, m := range l.stack {
		start = start || m == again
		if start {
			chain = append(chain, m.Name)
		}
	}
	chain = append(chain, again.Name)
	return newError(fileName(at.File), at.Line, at.Col, "import cycle: %s", strings.Join(chain, " -> "))
}

// resolve finds the module a path names, loading it when it is new.
func (l *loader) resolve(from *Module, ref *ModuleRef) (*Module, error) {
	spec := ref.Path
	errAt := func(format string, args ...any) error {
		return newError(from.Name, ref.Pos.Line, ref.Pos.Col, format, args...)
	}
	if name, ok := stdSpecifiers[strings.TrimPrefix(spec, "node:")]; ok {
		return l.std(name)
	}
	if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
		return nil, errAt("cannot import %q: only relative paths ('./x.tsv') and the standard modules (fs, fs/promises, path, process, buffer, crypto, url, dotenv, logger, net, http) are supported", spec)
	}
	if !strings.HasSuffix(spec, ".tsv") {
		return nil, errAt("import path %q must end with \".tsv\"; did you mean %q?", spec, spec+".tsv")
	}
	if from.Std {
		return nil, errAt("a standard module can only import other standard modules")
	}
	abs := filepath.Join(from.Dir, filepath.FromSlash(spec))
	if m, ok := l.mods[abs]; ok {
		return m, nil
	}
	src, err := l.read(abs)
	if err != nil {
		return nil, errAt("cannot find module %q: %s does not exist or cannot be read", spec, l.displayName(abs))
	}
	return l.parse(abs, l.displayName(abs), string(src))
}

// std loads an embedded standard-library module by file name.
func (l *loader) std(name string) (*Module, error) {
	key := stdModuleKey(name)
	if m, ok := l.mods[key]; ok {
		return m, nil
	}
	src, ok := stdlib.Module(name)
	if !ok {
		return nil, fmt.Errorf("internal error: no standard module %q", name)
	}
	return l.parse(key, key, src)
}

// implicitStd adds the standard modules m mentions by name (Map, JSON, ...)
// as dependencies whose exports m sees as globals.
func (l *loader) implicitStd(m *Module) error {
	names := make([]string, 0, len(m.File.UsesStd))
	for n := range m.File.UsesStd {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if m.Key == stdModuleKey(n) {
			continue
		}
		dep, err := l.std(n)
		if err != nil {
			return err
		}
		m.implicit = append(m.implicit, dep)
		m.deps = append(m.deps, dep)
	}
	return nil
}

// finish prepends the prelude chunks the program needs and builds every
// module's export table.
func (l *loader) finish() ([]*Module, error) {
	var needErr, needAsync bool
	for _, m := range l.order {
		needErr = needErr || m.File.UsesErrors
		needAsync = needAsync || m.File.UsesAsync
	}
	var pre []*Module
	if needErr || needAsync {
		p, err := l.prelude("error", stdlib.ErrorPrelude)
		if err != nil {
			return nil, err
		}
		pre = append(pre, p)
	}
	if needAsync {
		p, err := l.prelude("async", stdlib.PromiseLib)
		if err != nil {
			return nil, err
		}
		p.File.Funcs = nil // its generic functions are templates, not module code
		pre = append(pre, p)
	}
	all := append(pre, l.order...)
	for _, m := range all {
		if err := l.buildExports(m); err != nil {
			return nil, err
		}
	}
	return all, nil
}

func (l *loader) prelude(name, source string) (*Module, error) {
	key := "<prelude:" + name + ">"
	m, err := l.parse(key, key, source)
	if err != nil {
		return nil, fmt.Errorf("internal error: %w", err)
	}
	m.File.UsesErrors, m.File.UsesAsync = false, false
	return m, nil
}

// declared lists the names a file declares at its top level.
func declared(f *File) map[string]bool {
	out := map[string]bool{}
	for _, fn := range f.Funcs {
		out[fn.Name] = true
	}
	for _, a := range f.Aliases {
		out[a.Name] = true
	}
	for _, d := range f.Interfaces {
		out[d.Name] = true
	}
	for _, d := range f.Classes {
		out[d.Name] = true
	}
	for _, d := range f.Enums {
		out[d.Name] = true
	}
	for _, s := range f.Stmts {
		if v, ok := s.(*VarDecl); ok {
			out[v.Name] = true
		}
	}
	return out
}

// buildExports fills m.exports from its export clauses. A re-export points
// at the entry of the module it comes from, so it keeps that module's
// environment (and its `internal` restriction) however far it travels.
func (l *loader) buildExports(m *Module) error {
	m.exports = map[string]*exportEntry{}
	own := declared(m.File)
	if isPrelude(m.Name) {
		for n := range own {
			m.exports[n] = &exportEntry{mod: m, name: n}
		}
		return nil
	}
	imported := map[string]*exportEntry{}
	for _, ri := range m.imports {
		d := ri.decl
		if d.Namespace != "" || d.Ref == nil {
			continue
		}
		if d.Default != "" {
			if e := ri.target.exports["default"]; e != nil {
				imported[d.Default] = e
			}
		}
		for _, s := range d.Names {
			if e := ri.target.exports[s.Name]; e != nil {
				imported[s.Alias] = e
			}
		}
	}
	add := func(name string, e *exportEntry) error {
		if prev, dup := m.exports[name]; dup {
			return newError(m.Name, e.pos.Line, e.pos.Col, "duplicate export %q (first exported at line %d)", name, prev.pos.Line)
		}
		m.exports[name] = e
		return nil
	}
	// A declaration exported `internal` stays internal under any other name
	// its own file exports it as: `export { secret as pub }` cannot widen it.
	internalLocal := map[string]bool{}
	for _, spec := range m.File.Exports {
		if spec.Internal && spec.From == nil {
			internalLocal[spec.Local] = true
		}
	}
	for _, spec := range m.File.Exports {
		e := &exportEntry{mod: m, name: spec.Local, pos: spec.Pos}
		if spec.Internal || (spec.From == nil && internalLocal[spec.Local]) {
			e.internal = m.Dir
		}
		switch {
		case spec.From != nil:
			target := l.target(m, spec.From)
			src := target.exports[spec.Local]
			if src == nil {
				return newError(m.Name, spec.Pos.Line, spec.Pos.Col, "module %q has no export %q", spec.From.Path, spec.Local)
			}
			e = &exportEntry{mod: src.mod, name: src.name, internal: src.internal, pos: spec.Pos}
		case imported[spec.Local] != nil:
			src := imported[spec.Local]
			e = &exportEntry{mod: src.mod, name: src.name, internal: src.internal, pos: spec.Pos}
		case !own[spec.Local]:
			return newError(m.Name, spec.Pos.Line, spec.Pos.Col, "cannot export %q: it is not declared in this file", spec.Local)
		}
		if err := add(spec.Export, e); err != nil {
			return err
		}
	}
	fromStar := map[string]*exportEntry{}
	for _, ref := range m.File.Stars {
		target := l.target(m, ref)
		names := make([]string, 0, len(target.exports))
		for n := range target.exports {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if n == "default" {
				continue
			}
			src := target.exports[n]
			if prev := fromStar[n]; prev != nil {
				if prev.mod != src.mod || prev.name != src.name {
					return newError(m.Name, ref.Pos.Line, ref.Pos.Col, "module %q has already exported a member named %q; the `export *` are ambiguous", ref.Path, n)
				}
				continue
			}
			if _, dup := m.exports[n]; dup {
				continue // an explicit export wins over `export *`, as in ES
			}
			e := &exportEntry{mod: src.mod, name: src.name, internal: src.internal, pos: ref.Pos}
			fromStar[n] = e
			m.exports[n] = e
		}
	}
	return nil
}

// target is the module a reference of m resolved to.
func (l *loader) target(m *Module, ref *ModuleRef) *Module {
	for _, ri := range m.imports {
		if ri.decl.Ref == ref {
			return ri.target
		}
	}
	return nil
}

func osRead(path string) ([]byte, error) { return os.ReadFile(path) }

// BuildFile compiles the program whose entry is the file at path.
func BuildFile(path string) (*vm.Program, error) {
	mods, err := LoadProgram(path, osRead)
	if err != nil {
		return nil, err
	}
	return buildModules(mods)
}

// buildModules checks and generates the program of linked modules.
func buildModules(mods []*Module) (*vm.Program, error) {
	info, err := checkModules(mods)
	if err != nil {
		return nil, err
	}
	return Compile(mods[len(mods)-1].File, info)
}

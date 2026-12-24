package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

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
	// Pkg is the root `internal` is scoped to: the package root when a
	// tsv.package.json governs the file (or the tree of a remote module), else
	// Dir. Empty for the standard library.
	Pkg string
	// Std marks an embedded standard-library module or prelude chunk.
	Std  bool
	File *File
	// libPath is the .tsvl a compiled library was read from; sigChecked
	// is set once its signature passed the manifest's policy.
	libPath    string
	sigChecked bool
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
	// ctx is the package the file belongs to: its aliases and its manifest.
	ctx *pkgCtx
	// Lib is the compiled library this module stands for (a .tsvl): its File
	// is the library's declarations, and the linker puts the library's
	// bytecode in place of them (stage 39b).
	Lib *vm.Library
	// alias are other file names whose positions belong to this module (the
	// text of a library's generic bodies).
	alias []string
	// src is the text of a user module (stage 55b reads it again to write
	// the module's declarations); empty for a module read from a unit.
	src string
}

// nsDefault reports whether the default import of m, when it declares no
// default, is the namespace of its exports: standard modules and the modules
// of a dependency package (decisions.md "Named dependencies and package
// defaults"). A local file only has a default if it writes `export default`.
func (m *Module) nsDefault() bool {
	return m.Std || (m.ctx != nil && m.ctx.remote != nil)
}

// pkgCtx is what a file's imports are resolved against: the project's
// configuration and manifest for local files, the module's own for remote
// ones. root bounds `internal`; a remote package's imports stay inside it.
type pkgCtx struct {
	cfg    *Config
	man    *Manifest
	root   string
	remote *node // nil for the project itself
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
// the `tsv:` or `node:` prefix, to the embedded module that provides them.
var stdSpecifiers = map[string]string{
	"fs": "fs", "path": "path", "fs/promises": "fs_promises", "process": "process",
	"buffer": "bytes", "crypto": "crypto", "url": "url", "json": "json", "querystring": "querystring", "util": "util", "os": "os", "child_process": "child_process", "cluster": "cluster", "dotenv": "dotenv", "logger": "logger",
	"net": "net", "http": "http", "http/core": "http_core", "decorators": "decorators", "di": "di", "context": "context", "flow": "flow", "iter": "iter", "seq": "seq",
	"events": "events", "test": "test", "test/di": "test_di", "test/http": "test_http",
	"regex": "regex", "tdbc": "tdbc", "tdbc/core": "tdbc_core", "tdbc/sqlite": "tdbc_sqlite",
}

// nodeModules are the standard modules that also exist in Node, the only ones
// `node:` may name. `tsv:` is canonical for every module (spec/types.md §13).
var nodeModules = map[string]bool{
	"fs": true, "fs/promises": true, "path": true, "process": true, "buffer": true,
	"crypto": true, "url": true, "querystring": true, "util": true, "os": true, "child_process": true, "cluster": true, "net": true, "http": true, "events": true,
}

// stdSpec resolves an import specifier to a standard module. ok is false when
// spec is not a standard specifier (a relative path, a remote package...);
// err is set when it carries a `tsv:`/`node:` prefix that is wrong.
func stdSpec(spec string) (name string, ok bool, err error) {
	switch {
	case strings.HasPrefix(spec, "tsv:"):
		bare := spec[len("tsv:"):]
		if name, ok := stdSpecifiers[bare]; ok {
			return name, true, nil
		}
		return "", true, fmt.Errorf("cannot import %q: there is no standard module %q (%s)", spec, bare, stdList)
	case strings.HasPrefix(spec, "node:"):
		bare := spec[len("node:"):]
		if name, ok := stdSpecifiers[bare]; ok {
			if nodeModules[bare] {
				return name, true, nil
			}
			return "", true, fmt.Errorf("%q is not a Node module; import \"tsv:%s\"", spec, bare)
		}
		return "", true, fmt.Errorf("cannot import %q: there is no Node module %q among the standard modules (%s)", spec, bare, stdList)
	}
	name, ok = stdSpecifiers[spec]
	return name, ok, nil
}

var stdList = "tsv:fs, tsv:fs/promises, tsv:path, tsv:process, tsv:buffer, tsv:crypto, tsv:url, tsv:json, tsv:querystring, tsv:util, tsv:os, tsv:child_process, tsv:cluster, tsv:dotenv, tsv:logger, tsv:net, tsv:http, tsv:http/core, tsv:decorators, tsv:di, tsv:context, tsv:flow, tsv:iter, tsv:events, tsv:test, tsv:test/di, tsv:test/http, tsv:regex, tsv:tdbc, tsv:tdbc/core, tsv:tdbc/sqlite"

// stdModuleKey is the key of an embedded standard-library module.
func stdModuleKey(name string) string { return "@std/" + name + ".tsv" }

// ReadFunc reads a source file.
type ReadFunc func(path string) ([]byte, error)

type loader struct {
	noSig bool // BuildOptions.SkipSignatures
	read  ReadFunc
	entry string // display root: the directory of the entry file
	mods  map[string]*Module
	order []*Module
	stack []*Module
	// local is the project of the entry file; remote the packages it needs,
	// and pkgs the context of each one already opened.
	local  *pkgCtx
	remote *remoteSet
	pkgs   map[node]*pkgCtx
	// members are the contexts of the workspace members already opened.
	members map[string]*pkgCtx
	// imports is the `import` permission: which remote hosts may be used.
	imports ImportPolicy
	// unitDecl, when set, stands in for the source of a module: the
	// declarations of its unit in the per-module cache (stage 55b).
	unitDecl func(key string) (*vm.Library, bool)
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
func LoadProgram(entry string, read ReadFunc, opts ...BuildOptions) ([]*Module, error) {
	abs, err := filepath.Abs(entry)
	if err != nil {
		return nil, err
	}
	src, err := read(abs)
	if err != nil {
		return nil, err
	}
	if err := RefuseBytecodeEntry(abs, src); err != nil {
		return nil, err
	}
	return loadFrom(abs, string(src), read, opts...)
}

// loadFrom is LoadProgram for an entry whose source is already in hand.
func loadFrom(abs, source string, read ReadFunc, opts ...BuildOptions) ([]*Module, error) {
	l, err := newLoader(abs, read)
	if err != nil {
		return nil, err
	}
	if o := firstOpts(opts); o.Import != nil {
		l.imports = *o.Import
	}
	l.noSig = firstOpts(opts).SkipSignatures
	l.unitDecl = firstOpts(opts).unitDecl
	l.remote.offline = firstOpts(opts).Offline
	l.remote.imports = l.imports
	l.remote.omitDev = !firstOpts(opts).AllowDev
	m, err := l.parse(abs, filepath.Base(abs), source, l.local)
	if err != nil {
		return nil, err
	}
	if err := l.loadAuto(m); err != nil {
		return nil, err
	}
	if err := l.visit(m); err != nil {
		return nil, err
	}
	return l.finish()
}

// newLoader opens the project the entry file belongs to.
func newLoader(abs string, read ReadFunc) (*loader, error) {
	dir := filepath.Dir(abs)
	proj, err := FindProject(dir)
	if err != nil {
		return nil, err
	}
	l := &loader{read: read, entry: dir, mods: map[string]*Module{}, pkgs: map[node]*pkgCtx{},
		local: &pkgCtx{cfg: proj.Config, man: proj.Manifest, root: dir}, remote: newRemoteSet(proj.Manifest, false)}
	if proj.Manifest != nil {
		l.local.root = proj.Manifest.Dir
		if proj.Manifest.Perms != nil {
			l.imports = proj.Manifest.Perms.Base.ImportPolicy()
		}
	}
	return l, nil
}

// parse reads one file of the package ctx; ctx is nil for the standard library.
func (l *loader) parse(key, name, source string, ctx *pkgCtx) (*Module, error) {
	if ctx != nil {
		name = userName(name)
		if strings.HasSuffix(key, LibSuffix) {
			return l.parseLib(key, name, source, ctx)
		}
	}
	if lib, ok := l.unitDeclOf(key, ctx); ok {
		return l.parseUnit(key, name, lib, ctx)
	}
	f, err := Parse(source, name)
	if err != nil {
		return nil, err
	}
	if err := noNamespaces(f, name); err != nil {
		return nil, err
	}
	return l.newModule(key, name, source, f, ctx)
}

// newModule is the module of the parsed file f.
func (l *loader) newModule(key, name, source string, f *File, ctx *pkgCtx) (*Module, error) {
	m := &Module{Key: key, Name: name, File: f, Std: ctx == nil, ctx: ctx, src: source}
	if !m.Std {
		m.Dir = filepath.Dir(key)
		// The `internal` rule follows the file's real directory: a symlink in
		// another directory must not move an internal export out of its own.
		real := m.Dir
		if r, err := filepath.EvalSymlinks(key); err == nil {
			real = filepath.Dir(r)
		}
		m.Pkg = real
		if ctx != nil && (ctx.remote != nil || ctx.man != nil) {
			root := ctx.root
			if r, err := filepath.EvalSymlinks(root); err == nil {
				root = r
			}
			if within(root, real) {
				m.Pkg = ctx.root
			}
		}
	}
	l.mods[key] = m
	return m, nil
}

// visit loads m's dependencies depth-first and appends m to the order.
func (l *loader) visit(m *Module) error {
	m.state = 1
	l.stack = append(l.stack, m)
	// deps may already hold the entry's auto-imported modules: they come
	// before its own imports.
	for _, d := range m.File.Imports {
		dep, err := l.resolve(m, d.Ref)
		if err != nil {
			return err
		}
		if dep.Lib != nil && !dep.sigChecked && !l.noSig {
			if err := l.checkSignature(dep.Lib, dep.libPath); err != nil {
				return newError(m.Name, d.Ref.Pos.Line, d.Ref.Pos.Col, "%v", err)
			}
			dep.sigChecked = true
		}
		m.imports = append(m.imports, resolvedImport{decl: d, target: dep})
		m.deps = append(m.deps, dep)
	}
	if err := l.implicitStd(m); err != nil {
		return err
	}
	if m.Lib != nil {
		if err := l.libStd(m); err != nil {
			return err
		}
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

// resolve finds the module a path names, loading it when it is new. This is
// the one resolver every command shares. The order is: a relative path, an
// alias of the file's own package, the standard library, a remote package
// (from vendor/ when it exists, else the cache).
func (l *loader) resolve(from *Module, ref *ModuleRef) (*Module, error) {
	spec := ref.Path
	errAt := func(format string, args ...any) error {
		return newError(from.Name, ref.Pos.Line, ref.Pos.Col, format, args...)
	}
	if from.Std {
		if name, ok, err := stdSpec(spec); ok {
			if err != nil {
				return nil, errAt("%v", err)
			}
			return l.std(name)
		}
		return nil, errAt("a standard module can only import other standard modules")
	}
	if strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
		abs := filepath.Join(from.Dir, filepath.FromSlash(spec))
		if from.ctx.remote != nil && !within(from.ctx.root, abs) {
			return nil, errAt("import %q leaves the root of %s: a remote package can only import its own files and its dependencies", spec, from.ctx.remote.mod)
		}
		return l.load(from, abs, spec, errAt)
	}
	if name, ok, err := stdSpec(spec); ok {
		if err != nil {
			return nil, errAt("%v", err)
		}
		return l.std(name)
	}
	if cfg := from.ctx.cfg; cfg != nil {
		rule, star, err := cfg.aliasMatch(spec)
		if err != nil {
			return nil, errAt("%v", err)
		}
		if rule != nil {
			return l.viaAlias(from, rule, star, spec, errAt)
		}
	}
	if man := from.ctx.man; man != nil {
		member, rest, err := man.memberFor(spec)
		if err != nil {
			return nil, errAt("%v", err)
		}
		if member != nil {
			return l.viaMember(from, member, rest, spec, errAt)
		}
		if full, named := man.expandName(spec); named {
			return l.viaRemote(from, full, errAt)
		}
	}
	if remoteLike(spec) {
		return l.viaRemote(from, spec, errAt)
	}
	return nil, errAt("cannot import %q: it is not a relative path ('./x.tsv'), an alias of tsv.config.json, a remote package (github.com/user/repo) or a standard module (%s)", spec, stdList)
}

func hasExt(path string) bool {
	return strings.HasSuffix(path, ".tsv") || strings.HasSuffix(path, LibSuffix)
}

// find resolves an import target like Node: a path with an explicit extension
// is that file; otherwise X.tsv, then X.tsvl, then X/index.tsv (or .tsvl). A
// dir path (the specifier ends in "/" or names the root itself) only has the
// index candidates. It returns the file's bytes and path, or the candidates
// tried when none exists.
func (l *loader) find(abs string, dir bool) ([]byte, string, []string, error) {
	if hasExt(abs) {
		data, found, err := l.readModule(abs)
		return data, found, []string{abs}, err
	}
	var tried []string
	if !dir {
		tsv, e1 := l.read(abs + ".tsv")
		lib, e2 := l.read(abs + LibSuffix)
		switch {
		case e1 == nil && e2 == nil:
			return nil, abs, nil, fmt.Errorf("ambiguous import: both %s and %s exist; import one of them with its extension",
				abs+".tsv", abs+LibSuffix)
		case e1 == nil:
			return tsv, abs + ".tsv", nil, nil
		case e2 == nil:
			return lib, abs + LibSuffix, nil, nil
		}
		tried = append(tried, abs+".tsv", abs+LibSuffix)
	}
	idx := filepath.Join(abs, "index.tsv")
	data, found, err := l.readModule(idx)
	if err == nil {
		return data, found, nil, nil
	}
	return nil, abs, append(tried, idx, filepath.Join(abs, "index"+LibSuffix)), err
}

// isDirSpec reports whether spec can only name a directory.
func isDirSpec(spec string) bool {
	return spec == "" || strings.HasSuffix(spec, "/") || strings.HasSuffix(spec, "..") || strings.HasSuffix(spec, "/.")
}

func (l *loader) names(ctx *pkgCtx, paths []string) string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = l.nameOf(ctx, p)
	}
	return strings.Join(out, ", ")
}

// load reads and parses the file at abs (a path inside the package of from)
// unless it is already loaded.
func (l *loader) load(from *Module, abs, spec string, errAt func(string, ...any) error) (*Module, error) {
	if m, ok := l.mods[abs]; ok {
		return m, nil
	}
	src, found, tried, err := l.find(abs, isDirSpec(spec))
	if tried == nil && err != nil {
		return nil, errAt("%v", err)
	}
	if err != nil {
		return nil, errAt("cannot find module %q (tried %s)", spec, l.names(from.ctx, tried))
	}
	if m, ok := l.mods[found]; ok {
		return m, nil
	}
	return l.parse(found, l.nameOf(from.ctx, found), string(src), from.ctx)
}

// nameOf is how diagnostics call a file of package ctx.
func (l *loader) nameOf(ctx *pkgCtx, abs string) string {
	if ctx.remote != nil {
		rel, _ := filepath.Rel(ctx.root, abs)
		return ctx.remote.String() + "/" + filepath.ToSlash(rel)
	}
	return l.displayName(abs)
}

func (l *loader) rootName(ctx *pkgCtx) string {
	if ctx.remote != nil {
		return ctx.remote.mod
	}
	return "the project"
}

// aliasRoot bounds alias targets: the directory of the config that declares
// them, which may sit above the entry file or the manifest.
func aliasRoot(ctx *pkgCtx) string {
	if ctx.remote == nil && ctx.cfg != nil {
		return ctx.cfg.Dir
	}
	return ctx.root
}

// viaAlias tries the targets of an alias in order; the first file that exists wins.
func (l *loader) viaAlias(from *Module, r *aliasRule, star, spec string, errAt func(string, ...any) error) (*Module, error) {
	var tried []string
	for _, t := range r.targets {
		abs := filepath.Clean(strings.Replace(t, "*", star, 1))
		if !within(aliasRoot(from.ctx), abs) { // a "*" holding ".." must not climb out of the root
			return nil, errAt("import %q leaves the root of %s", spec, l.rootName(from.ctx))
		}
		if m, ok := l.mods[abs]; ok {
			return m, nil
		}
		src, found, cands, err := l.find(abs, false)
		if cands == nil && err != nil {
			return nil, errAt("%v", err)
		}
		if err == nil {
			if m, ok := l.mods[found]; ok {
				return m, nil
			}
			return l.parse(found, l.nameOf(from.ctx, found), string(src), from.ctx)
		}
		tried = append(tried, l.names(from.ctx, cands))
	}
	return nil, errAt("cannot find module %q: alias %q has no existing target (tried %s)", spec, r.pattern, strings.Join(tried, ", "))
}

// allowImport is the `import` permission (stage 26a): it gates each remote
// module here before it is read.
func (l *loader) allowImport(from *Module, mod string) error {
	if l.imports.Allows(mod) {
		return nil
	}
	host, _, _ := strings.Cut(mod, "/")
	return errorf("import of remote module %q is not allowed; run with --allow-import=%s or list %q in permissions.import of tsv.package.json", mod, host, host)
}

// viaRemote resolves host/owner/repo[/path] against the manifest of the
// package that imports it: the longest listed module that prefixes the path.
func (l *loader) viaRemote(from *Module, spec string, errAt func(string, ...any) error) (*Module, error) {
	mod, rest := "", ""
	pick := func(deps map[string]string) {
		for dep := range deps {
			if (spec == dep || strings.HasPrefix(spec, dep+"/")) && len(dep) > len(mod) {
				mod, rest = dep, strings.TrimPrefix(strings.TrimPrefix(spec, dep), "/")
			}
		}
	}
	peer := false
	if man := from.ctx.man; man != nil {
		pick(man.TSV.Dependencies)
		if from.ctx.remote == nil {
			if l.remote.omitDev {
				if pick(man.TSV.DevDependencies); mod != "" {
					if _, ok := man.TSV.Dependencies[mod]; !ok {
						return nil, errAt("package %q is a devDependency of %s; it can only be imported under `tsv test`, `tsv dev`, `tsv repl` and `tsv debug`, not in a build or `tsv run`", mod, manifestFile)
					}
				}
			} else {
				pick(man.TSV.DevDependencies)
			}
		} else if mod == "" { // a peer is the root project's copy
			if pick(man.Peers()); mod != "" {
				peer = true
			}
		}
	}
	if mod == "" {
		guess := moduleGuess(spec)
		where := "tsv.package.json"
		if from.ctx.man == nil {
			where = "a tsv.package.json (there is none)"
		}
		return nil, errAt("package %q is not listed in %s; run `tsv add %s@<version>`", spec, where, guess)
	}
	if err := l.allowImport(from, mod); err != nil {
		return nil, errAt("%v", err)
	}
	dir, ver, err := l.remote.selectedTree(mod)
	if err != nil {
		if peer {
			return nil, errAt("peer dependency %s of %s is not installed by the project; run `tsv add %s@<version>`", mod, from.ctx.remote, mod)
		}
		return nil, errAt("%v", err)
	}
	n := node{mod, ver}
	ctx, err := l.packageOf(n, dir)
	if err != nil {
		return nil, err
	}
	abs := filepath.Join(dir, filepath.FromSlash(rest))
	if !within(dir, abs) {
		return nil, errAt("import %q leaves the root of %s", spec, mod)
	}
	if m, ok := l.mods[abs]; ok {
		return m, nil
	}
	src, found, cands, err := l.find(abs, rest == "" || isDirSpec(rest))
	if cands == nil && err != nil {
		return nil, errAt("%v", err)
	}
	if err != nil {
		return nil, errAt("cannot find module %q (tried %s)", spec, l.names(ctx, cands))
	}
	if m, ok := l.mods[found]; ok {
		return m, nil
	}
	return l.parse(found, l.nameOf(ctx, found), string(src), ctx)
}

// packageOf is the context of the remote package n: its own aliases and its
// own manifest, whose dependencies its imports resolve against.
func (l *loader) packageOf(n node, dir string) (*pkgCtx, error) {
	if c, ok := l.pkgs[n]; ok {
		return c, nil
	}
	c := &pkgCtx{root: dir, remote: &n}
	var err error
	if c.man, err = l.remote.manifest(n); err != nil {
		return nil, err
	}
	if path := filepath.Join(dir, configFile); fileExists(path) {
		if c.cfg, err = loadConfig(path, n.String()+"/"+configFile); err != nil {
			return nil, err
		}
	}
	l.pkgs[n] = c
	return c, nil
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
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
	return l.parse(key, key, src, nil)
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
	m, err := l.parse(key, key, source, nil)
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
		if v, ok := s.(*VarDecl); ok && !isHidden(v.Name) {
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
			e.internal = m.Pkg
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
func BuildFile(path string, opts ...BuildOptions) (*vm.Program, error) {
	p, _, err := buildFileWith(path, osRead, firstOpts(opts))
	return p, err
}

// buildFileWith is BuildFile reading through read; it also returns the
// modules the program linked.
func buildFileWith(path string, read ReadFunc, opts BuildOptions) (*vm.Program, []*Module, error) {
	t0 := time.Now()
	mods, err := LoadProgram(path, read, opts)
	if err != nil {
		return nil, nil, err
	}
	tm := opts.Timings
	if tm == nil {
		p, err := buildModules(mods)
		return p, mods, err
	}
	tm.Load = time.Since(t0)
	t0 = time.Now()
	info, err := checkModules(mods)
	if err != nil {
		return nil, nil, err
	}
	tm.Check = time.Since(t0)
	t0 = time.Now()
	p, err := Compile(mods[len(mods)-1].File, info)
	tm.Codegen = time.Since(t0)
	return p, mods, err
}

// BuildSource compiles an entry whose text is in hand. Its imports resolve as
// if the text were the file at path, which need not exist: `tsv test` builds
// each test file's runner this way.
func BuildSource(path, source string) (*vm.Program, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	mods, err := loadFrom(abs, source, osRead)
	if err != nil {
		return nil, err
	}
	return buildModules(mods)
}

// BuildSourceUses is BuildSource for a caller that also needs to know which
// standard modules the program links (by file name without extension).
func BuildSourceUses(path, source string, opts ...BuildOptions) (*vm.Program, map[string]bool, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	mods, err := loadFrom(abs, source, osRead, opts...)
	if err != nil {
		return nil, nil, err
	}
	uses := map[string]bool{}
	for _, m := range mods {
		if name, ok := strings.CutPrefix(m.Key, "@std/"); ok {
			uses[strings.TrimSuffix(name, ".tsv")] = true
		}
	}
	p, err := buildModules(mods)
	return p, uses, err
}

// buildModules checks and generates the program of linked modules.
func buildModules(mods []*Module) (*vm.Program, error) {
	info, err := checkModules(mods)
	if err != nil {
		return nil, err
	}
	return Compile(mods[len(mods)-1].File, info)
}

// noNamespaces rejects `import * as` and `export * from`: the language has
// neither (spec/decisions.md, 2026-12-17); `tsv fix` rewrites them.
func noNamespaces(f *File, name string) error {
	for _, d := range f.Imports {
		if d.Namespace == "" {
			continue
		}
		hint := "import the names you use: import { a, b } from " + strQuote(d.Ref.Path)
		if _, ok, _ := stdSpec(d.Ref.Path); ok {
			hint = "use the default import of the module: import " + d.Namespace + " from " + strQuote(d.Ref.Path)
		}
		return newError(name, d.Pos.Line, d.Pos.Col, "'import * as' does not exist in this language; %s (`tsv fix` rewrites it)", hint)
	}
	for _, r := range f.Stars {
		return newError(name, r.Pos.Line, r.Pos.Col, "'export * from' does not exist in this language; list the names: export { a, b } from %s (`tsv fix` rewrites it)", strQuote(r.Path))
	}
	return nil
}

// ExportNames lists the named exports (not `default`) of the module a
// relative specifier names from the file `from`, sorted; `tsv fix` expands
// `export * from` with it.
func ExportNames(from, spec string) ([]string, error) {
	if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
		return nil, nil
	}
	abs, err := filepath.Abs(filepath.Join(filepath.Dir(from), filepath.FromSlash(spec)))
	if err != nil {
		return nil, err
	}
	l := &loader{read: osRead}
	src, found, tried, err := l.find(abs, isDirSpec(spec))
	_ = src
	if err != nil {
		if tried == nil {
			return nil, err
		}
		return nil, fmt.Errorf("cannot find module %q", spec)
	}
	if strings.HasSuffix(found, LibSuffix) {
		return nil, nil
	}
	mods, err := LoadProgram(found, osRead)
	if err != nil {
		return nil, err
	}
	var out []string
	for n := range mods[len(mods)-1].exports {
		if n != "default" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	if out == nil {
		out = []string{}
	}
	return out, nil
}

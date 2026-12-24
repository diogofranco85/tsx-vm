package compiler

import (
	"path/filepath"
	"sort"
	"strings"
)

// Workspaces (stage 59c): a manifest of "type": "workspace" has no code and
// lists "members": globs of folders with their own tsv.package.json. The
// members share the workspace root's tsv.sum and ./vendor, are resolved as one
// requirement graph (MVS, so the highest version any member asks for is the
// one all of them build against) and import each other by their "name".

func (m *Manifest) checkMembers(file, src string) error {
	switch {
	case m.Type != TypeWorkspace && len(m.Members) > 0:
		return keyErr(file, src, "members", `"members" only applies to "type": "workspace"`)
	case m.Type != TypeWorkspace:
		return nil
	case len(m.Members) == 0:
		return keyErr(file, src, "type", `"type": "workspace" needs "members": ["packages/*", ...]`)
	case len(m.TSV.Dependencies)+len(m.TSV.DevDependencies)+len(m.TSV.PeerDependencies) > 0:
		return keyErr(file, src, "type", "a workspace has no dependencies of its own; list them in the members that use them")
	}
	for _, p := range m.Members {
		if filepath.IsAbs(p) || !within(m.Dir, filepath.Join(m.Dir, filepath.FromSlash(p))) {
			return keyErr(file, src, p, "members: %q must be a relative pattern inside the workspace", p)
		}
		if _, err := filepath.Match(p, ""); err != nil {
			return keyErr(file, src, p, "members: %q: %v", p, err)
		}
	}
	return nil
}

// workspaceRoot is the workspace m is, or belongs to; nil for a plain project.
func (m *Manifest) workspaceRoot() *Manifest {
	switch {
	case m == nil:
		return nil
	case m.Type == TypeWorkspace:
		return m
	}
	return m.Workspace
}

// sharedDir holds the tsv.sum and ./vendor of the project.
func (m *Manifest) sharedDir() string {
	if ws := m.workspaceRoot(); ws != nil {
		return ws.Dir
	}
	return m.Dir
}

// MemberDirs are the folders the "members" globs match that hold a
// tsv.package.json, sorted. The patterns use filepath.Match syntax (no "**").
func (m *Manifest) MemberDirs() []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range m.Members {
		hits, _ := filepath.Glob(filepath.Join(m.Dir, filepath.FromSlash(p)))
		for _, h := range hits {
			h = filepath.Clean(h)
			if h != filepath.Clean(m.Dir) && !seen[h] && fileExists(filepath.Join(h, manifestFile)) {
				seen[h] = true
				out = append(out, h)
			}
		}
	}
	sort.Strings(out)
	return out
}

// MemberManifests loads the members' manifests (once). A member must not be a
// workspace, and two members must not share a name.
func (m *Manifest) MemberManifests() ([]*Manifest, error) {
	if m.members != nil || m.Type != TypeWorkspace {
		return m.members, nil
	}
	names := map[string]string{}
	var out []*Manifest
	for _, dir := range m.MemberDirs() {
		mm, err := loadManifest(filepath.Join(dir, manifestFile), shown(filepath.Join(dir, manifestFile), m.Dir))
		if err != nil {
			return nil, err
		}
		if mm.Type == TypeWorkspace {
			return nil, errorf("%s: a workspace cannot be a member of another workspace", mm.File)
		}
		if mm.Name != "" {
			if other, dup := names[mm.Name]; dup {
				return nil, errorf("%s and %s are both named %q; member names must be unique", other, mm.File, mm.Name)
			}
			names[mm.Name] = mm.File
		}
		mm.Workspace = m
		out = append(out, mm)
	}
	if out == nil {
		out = []*Manifest{}
	}
	m.members = out
	return out, nil
}

// attachWorkspace links a member to the workspace above it: the nearest
// manifest above, if it is a workspace that lists this folder.
func attachWorkspace(m *Manifest) error {
	if m.Type == TypeWorkspace {
		return nil
	}
	path, err := findUp(filepath.Dir(m.Dir), manifestFile)
	if err != nil || path == "" {
		return nil // an unreadable parent manifest is not this project's problem
	}
	ws, err := loadManifest(path, shown(path, m.Dir))
	if err != nil || ws.Type != TypeWorkspace {
		return nil
	}
	for _, d := range ws.MemberDirs() {
		if d == filepath.Clean(m.Dir) {
			m.Workspace = ws
			return nil
		}
	}
	return nil
}

// memberFor is the member an import specifier names: its name, or the name
// followed by a path inside the member.
func (m *Manifest) memberFor(spec string) (member *Manifest, rest string, err error) {
	ws := m.workspaceRoot()
	if ws == nil {
		return nil, "", nil
	}
	list, err := ws.MemberManifests()
	if err != nil {
		return nil, "", err
	}
	for _, mm := range list {
		if mm.Name != "" && (spec == mm.Name || strings.HasPrefix(spec, mm.Name+"/")) && (member == nil || len(mm.Name) > len(member.Name)) {
			member, rest = mm, strings.TrimPrefix(strings.TrimPrefix(spec, mm.Name), "/")
		}
	}
	return member, rest, nil
}

// rootDeps are the dependencies the project asks for: its own, or for a
// workspace member (or the workspace) the union of every member's, each module
// at the highest version any member names (what MVS would pick). The second
// result lists the devDependencies.
func (r *remoteSet) rootDeps() (deps, dev Deps, err error) {
	ws := r.root.workspaceRoot()
	if ws == nil {
		return r.root.TSV.Dependencies, r.root.TSV.DevDependencies, nil
	}
	list, err := ws.MemberManifests()
	if err != nil {
		return nil, nil, err
	}
	deps, dev = Deps{}, Deps{}
	for _, mm := range list {
		if mm.Dir == r.root.Dir {
			mm = r.root // the copy `tsv add` is editing, not the one on disk
		}
		for mod, v := range mm.TSV.Dependencies {
			deps[mod] = maxVersion(deps[mod], v)
		}
		for mod, v := range mm.TSV.DevDependencies {
			dev[mod] = maxVersion(dev[mod], v)
		}
	}
	return deps, dev, nil
}

// maxVersion keeps the higher of two semver tags (b when they cannot be
// compared; the graph reports the conflict later).
func maxVersion(a, b string) string {
	if a == "" || semverRe.MatchString(a) && semverRe.MatchString(b) && cmpVersion(b, a) > 0 {
		return b
	}
	return a
}

// viaMember resolves spec to a member of the workspace, loading the file.
func (l *loader) viaMember(from *Module, member *Manifest, rest string, spec string, errAt func(string, ...any) error) (*Module, error) {
	ctx, ok := l.members[member.Dir]
	if !ok {
		ctx = &pkgCtx{man: member, root: member.Dir}
		if path := filepath.Join(member.Dir, configFile); fileExists(path) {
			cfg, err := loadConfig(path, shown(path, l.entry))
			if err != nil {
				return nil, err
			}
			ctx.cfg = cfg
		}
		if l.members == nil {
			l.members = map[string]*pkgCtx{}
		}
		l.members[member.Dir] = ctx
	}
	abs := filepath.Join(member.Dir, filepath.FromSlash(rest))
	dir := rest == "" || isDirSpec(rest)
	if rest == "" && member.Main != "" {
		abs, dir = filepath.Join(member.Dir, filepath.FromSlash(member.Main)), false
	}
	if !within(member.Dir, abs) {
		return nil, errAt("import %q leaves the root of %s", spec, member.Name)
	}
	if m, ok := l.mods[abs]; ok {
		return m, nil
	}
	src, found, cands, err := l.find(abs, dir)
	if cands == nil && err != nil {
		return nil, errAt("%v", err)
	}
	if err != nil {
		return nil, errAt("cannot find module %q in the workspace member %s (tried %s)", spec, member.Name, l.names(ctx, cands))
	}
	if m, ok := l.mods[found]; ok {
		return m, nil
	}
	return l.parse(found, l.nameOf(ctx, found), string(src), ctx)
}

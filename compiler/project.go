package compiler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Project files (stage 17): tsv.config.json holds the compiler options and
// the path aliases, tsv.package.json the manifest. Both are found by walking
// up from the entry file's directory; neither is required.

const (
	configFile   = "tsv.config.json"
	manifestFile = "tsv.package.json"
)

// aliasRule is one entry of compilerOptions.paths.
type aliasRule struct {
	pattern, prefix, suffix string
	wild                    bool
	targets                 []string // absolute, with the same single `*` as the pattern
}

// Config is a parsed tsv.config.json.
type Config struct {
	File string // as shown in diagnostics
	Dir  string // the project root: aliases may not point outside it
	// rules are sorted by pattern, so ties are reported deterministically.
	rules []aliasRule
}

// Manifest is a parsed tsv.package.json (strict JSON: `tsv add` and
// `tsv prune` rewrite it, which would drop comments).
type Manifest struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	// Publishing metadata (`tsv publish`, manifest_pub.go).
	Description string          `json:"description,omitempty"`
	Homepage    string          `json:"homepage,omitempty"`
	Author      json.RawMessage `json:"author,omitempty"` // "Name <email>" or {name,email,url}
	Repository  string          `json:"repository,omitempty"`
	Main        string          `json:"main,omitempty"`
	// Type is the project type (projecttype.go); empty means application.
	Type string `json:"type,omitempty"`
	// Entrypoint is the program `tsv build|run|dev|debug` use when no file is
	// given (projecttype.go).
	Entrypoint string `json:"entrypoint,omitempty"`
	// Bin is the "bin" of a tool (tool.go): a file, or {command: file}.
	Bin  json.RawMessage `json:"bin,omitempty"`
	Bins []ToolBin       `json:"-"`
	// Members are the globs of a workspace (workspace.go).
	Members   []string    `json:"members,omitempty"`
	Workspace *Manifest   `json:"-"` // the workspace this project is a member of
	members   []*Manifest // loaded members of a workspace
	TSV       struct {
		Dependencies Deps `json:"dependencies,omitempty"`
		// DevDependencies are used only under test/dev/repl/debug; of a
		// dependency they are ignored. PeerDependencies are npm-style ranges
		// the root project must satisfy with its own dependencies.
		DevDependencies      Deps                `json:"devDependencies,omitempty"`
		PeerDependencies     Deps                `json:"peerDependencies,omitempty"`
		PeerDependenciesMeta map[string]PeerMeta `json:"peerDependenciesMeta,omitempty"`
		EnvFiles             []string            `json:"envFiles,omitempty"`
		// Permissions is kept raw so `tsv add` and `prune` rewrite it intact;
		// Perms is its parsed form (stage 26a).
		Permissions json.RawMessage `json:"permissions,omitempty"`
		// AutoImport is kept raw like Permissions; Auto is its parsed form
		// (stage 35), only for the root project.
		AutoImport json.RawMessage `json:"autoImport,omitempty"`
		// TrustedKeys and RequireSigned: signatures of compiled libraries
		// (stage 39c). Only the root project's count.
		TrustedKeys   []string `json:"trustedKeys,omitempty"`
		RequireSigned bool     `json:"requireSigned,omitempty"`
		// OutDir is where `tsv build` writes, relative to the manifest.
		OutDir string `json:"outDir,omitempty"`
	} `json:"tsv"`
	// Names maps a dependency name to its module path (depnames.go).
	Names map[string]string `json:"-"`
	Perms *ManifestPerms    `json:"-"`
	Auto  *AutoImport       `json:"-"`
	File  string            `json:"-"` // as shown in diagnostics
	Dir   string            `json:"-"` // the package root
}

// Peers is peerDependencies plus, as npm does, every optional
// peerDependenciesMeta entry missing there, with the range "*".
func (m *Manifest) Peers() map[string]string {
	t := &m.TSV
	out := make(map[string]string, len(t.PeerDependencies))
	for mod, rng := range t.PeerDependencies {
		out[mod] = rng
	}
	for mod, meta := range t.PeerDependenciesMeta {
		if _, ok := out[mod]; !ok && meta.Optional {
			out[mod] = "*"
		}
	}
	return out
}

// PeerMeta is one entry of peerDependenciesMeta.
type PeerMeta struct {
	Optional bool `json:"optional,omitempty"`
}

// Project is what the nearest tsv.config.json and tsv.package.json describe.
type Project struct {
	Config   *Config
	Manifest *Manifest
}

// FindProject loads the configuration and the manifest that govern files in
// dir; either may be nil. Diagnostics name the files relative to dir.
func FindProject(dir string) (*Project, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	p := &Project{}
	path, err := findUp(dir, configFile)
	if err != nil {
		return nil, err
	}
	if path != "" {
		if p.Config, err = loadConfig(path, shown(path, dir)); err != nil {
			return nil, err
		}
	}
	path, err = findUp(dir, manifestFile)
	if err != nil {
		return nil, err
	}
	if path != "" {
		if p.Manifest, err = loadManifest(path, shown(path, dir)); err != nil {
			return nil, err
		}
		if err := attachWorkspace(p.Manifest); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// findUp returns the path of the first file called name in dir or above. The
// search is bounded: it stops at the first directory that holds a .git (a
// repository root) or at $HOME, whichever comes first, so a file planted in a
// parent such as /tmp never governs a project below it. A file it finds that
// is not trustworthy (see untrusted) is an error, not silently ignored.
func findUp(dir, name string) (string, error) {
	home := homeDir()
	for {
		path := filepath.Join(dir, name)
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
			if why := untrusted(dir, path); why != "" {
				return "", errorf("%s: refusing to use it: %s", path, why)
			}
			return path, nil
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return "", nil
		}
		if home != "" && dir == home {
			return "", nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", nil
		}
		dir = up
	}
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return ""
	}
	return filepath.Clean(h)
}

// untrusted says why a project file (and the directory holding it) may not
// govern a program: the filesystem root, the temp directory, anything
// writable by everyone, or (on Unix) anything the current user does not own.
func untrusted(dir, path string) string {
	if filepath.Dir(dir) == dir {
		return "it is in the filesystem root"
	}
	if t := filepath.Clean(os.TempDir()); dir == t {
		return "it is in the shared temporary directory " + t
	}
	for _, p := range []string{dir, path} {
		if st, err := os.Stat(p); err == nil {
			if st.Mode().Perm()&0o002 != 0 {
				return p + " is writable by everyone"
			}
			if !ownedByMe(st) {
				return p + " is not owned by the current user"
			}
		}
	}
	return ""
}

func shown(path, from string) string {
	if rel, err := filepath.Rel(from, path); err == nil {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(path)
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// loadConfig reads the file at path; name is how diagnostics call it.
func loadConfig(path, name string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	file, src := name, string(data)
	var top map[string]json.RawMessage
	if err := decodeJSON(file, src, true, &top); err != nil {
		return nil, err
	}
	if err := rejectUnknownKeys(file, src, top, []string{"compilerOptions"}, "top-level"); err != nil {
		return nil, err
	}
	var opts map[string]json.RawMessage
	if raw, ok := top["compilerOptions"]; ok {
		if err := json.Unmarshal(raw, &opts); err != nil {
			return nil, keyErr(file, src, "compilerOptions", "\"compilerOptions\" must be an object")
		}
	}
	if err := rejectUnknownKeys(file, src, opts, []string{"baseUrl", "paths"}, "compilerOptions"); err != nil {
		return nil, err
	}
	var typed struct {
		CompilerOptions struct {
			BaseURL string              `json:"baseUrl"`
			Paths   map[string][]string `json:"paths"`
		} `json:"compilerOptions"`
	}
	if err := decodeJSON(file, src, true, &typed); err != nil {
		return nil, err
	}
	cfg := &Config{File: file, Dir: filepath.Dir(path)}
	base := cfg.Dir
	if b := typed.CompilerOptions.BaseURL; b != "" {
		base = filepath.Join(cfg.Dir, filepath.FromSlash(b))
		if !within(cfg.Dir, base) {
			return nil, keyErr(file, src, "baseUrl", "baseUrl %q is outside the project root", b)
		}
	}
	for pat, targets := range typed.CompilerOptions.Paths {
		r, err := newAliasRule(pat, targets, base, cfg.Dir)
		if err != nil {
			return nil, keyErr(file, src, pat, "%s", err)
		}
		cfg.rules = append(cfg.rules, r)
	}
	sort.Slice(cfg.rules, func(i, j int) bool { return cfg.rules[i].pattern < cfg.rules[j].pattern })
	return cfg, nil
}

func newAliasRule(pattern string, targets []string, base, root string) (aliasRule, error) {
	r := aliasRule{pattern: pattern}
	if strings.HasPrefix(pattern, "tsv:") || strings.HasPrefix(pattern, "node:") {
		return r, errorf("alias %q: \"tsv:\" and \"node:\" specifiers belong to the standard library and cannot be aliased", pattern)
	}
	switch strings.Count(pattern, "*") {
	case 0:
	case 1:
		r.wild = true
		r.prefix, r.suffix, _ = strings.Cut(pattern, "*")
	default:
		return r, errorf("alias %q has more than one '*'", pattern)
	}
	if len(targets) == 0 {
		return r, errorf("alias %q has no targets", pattern)
	}
	for _, t := range targets {
		if strings.Count(t, "*") != strings.Count(pattern, "*") {
			return r, errorf("alias %q and its target %q must have the same number of '*'", pattern, t)
		}
		abs := filepath.Join(base, filepath.FromSlash(t))
		if !within(root, abs) {
			return r, errorf("alias %q: target %q is outside the project root", pattern, t)
		}
		r.targets = append(r.targets, abs)
	}
	return r, nil
}

// aliasMatch finds the alias rule for spec: an exact pattern beats any
// wildcard, then the longest prefix wins, and two wildcard patterns with the
// same prefix length are ambiguous. star is what the `*` matched.
func (c *Config) aliasMatch(spec string) (rule *aliasRule, star string, err error) {
	best := -1
	var tie *aliasRule
	for i := range c.rules {
		r := &c.rules[i]
		var s string
		var spec2 int
		switch {
		case !r.wild && r.pattern == spec:
			spec2 = 1 << 30
		case r.wild && len(spec) >= len(r.prefix)+len(r.suffix) && strings.HasPrefix(spec, r.prefix) && strings.HasSuffix(spec, r.suffix):
			s = spec[len(r.prefix) : len(spec)-len(r.suffix)]
			spec2 = len(r.prefix)
		default:
			continue
		}
		switch {
		case spec2 > best:
			rule, star, best, tie = r, s, spec2, nil
		case spec2 == best:
			tie = r
		}
	}
	if tie != nil {
		return nil, "", errorf("import %q is ambiguous: aliases %q and %q match it equally well", spec, rule.pattern, tie.pattern)
	}
	return rule, star, nil
}

func loadManifest(path, name string) (*Manifest, error) { return loadManifestWith(path, name, true) }

// loadManifestWith is loadManifest; perms false skips the "permissions"
// and "autoImport" sections, as for a dependency, whose are ignored.
func loadManifestWith(path, name string, perms bool) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	file, src := name, string(data)
	var top map[string]json.RawMessage
	if err := decodeJSON(file, src, false, &top); err != nil {
		return nil, err
	}
	if err := rejectUnknownKeys(file, src, top, []string{"name", "version", "description", "homepage", "author", "repository", "main", "type", "entrypoint", "bin", "members", "tsv"}, "top-level"); err != nil {
		return nil, err
	}
	var sect map[string]json.RawMessage
	if raw, ok := top["tsv"]; ok {
		if err := json.Unmarshal(raw, &sect); err != nil {
			return nil, keyErr(file, src, "tsv", "\"tsv\" must be an object")
		}
	}
	if err := rejectUnknownKeys(file, src, sect, []string{"dependencies", "devDependencies", "peerDependencies", "peerDependenciesMeta", "envFiles", "permissions", "autoImport", "trustedKeys", "requireSigned", "outDir"}, "\"tsv\""); err != nil {
		return nil, err
	}
	m := &Manifest{File: file, Dir: filepath.Dir(path)}
	if err := decodeJSON(file, src, false, m); err != nil {
		return nil, err
	}
	if err := m.checkType(file, src); err != nil {
		return nil, err
	}
	if err := m.checkEntrypoint(file, src); err != nil {
		return nil, err
	}
	if err := m.checkBin(file, src); err != nil {
		return nil, err
	}
	if err := m.checkMembers(file, src); err != nil {
		return nil, err
	}
	if err := m.checkPublishKeys(file, src); err != nil {
		return nil, err
	}
	if m.Names, err = parseNames(file, src, sect); err != nil {
		return nil, err
	}
	for mod, ver := range m.TSV.Dependencies {
		if err := validModule(mod); err != nil {
			return nil, keyErr(file, src, mod, "%s", err)
		}
		if !validVersion(ver) {
			return nil, keyErr(file, src, mod, "version %q of %s must be an exact semver tag (v1.2.3) or a commit hash", ver, mod)
		}
	}
	for mod, ver := range m.TSV.DevDependencies {
		if err := validModule(mod); err != nil {
			return nil, keyErr(file, src, mod, "%s", err)
		}
		if !validVersion(ver) {
			return nil, keyErr(file, src, mod, "version %q of %s must be an exact semver tag (v1.2.3) or a commit hash", ver, mod)
		}
		if _, both := m.TSV.Dependencies[mod]; both {
			return nil, keyErr(file, src, mod, "%s is in both dependencies and devDependencies; keep it in one", mod)
		}
	}
	for mod, rng := range m.TSV.PeerDependencies {
		if err := validModule(mod); err != nil {
			return nil, keyErr(file, src, mod, "peerDependencies: %s", err)
		}
		if _, err := ParseSemRange(rng); err != nil {
			return nil, keyErr(file, src, mod, "peerDependencies: %s: %v", mod, err)
		}
	}
	var rawMeta map[string]map[string]json.RawMessage
	if raw, ok := sect["peerDependenciesMeta"]; ok {
		json.Unmarshal(raw, &rawMeta) // the typed decode above already vetted the shape
	}
	for k, meta := range m.TSV.PeerDependenciesMeta { // a key may be a dependency name
		if mod, ok := m.Names[k]; ok {
			delete(m.TSV.PeerDependenciesMeta, k)
			m.TSV.PeerDependenciesMeta[mod] = meta
			rawMeta[mod] = rawMeta[k]
		}
	}
	for mod := range m.TSV.PeerDependenciesMeta {
		if err := validModule(mod); err != nil {
			return nil, keyErr(file, src, mod, "peerDependenciesMeta: %s", err)
		}
		if err := rejectUnknownKeys(file, src, rawMeta[mod], []string{"optional"}, "peerDependenciesMeta."+mod); err != nil {
			return nil, err
		}
	}
	for _, k := range m.TSV.TrustedKeys {
		if _, err := parsePublicKey(k); err != nil {
			return nil, keyErr(file, src, k, "trustedKeys: %s", err)
		}
	}
	if perms && len(m.TSV.Permissions) > 0 {
		if m.Perms, err = parsePerms(file, src, m.Dir, m.TSV.Permissions); err != nil {
			return nil, err
		}
	}
	if perms && len(m.TSV.AutoImport) > 0 {
		if m.Auto, err = parseAutoImport(file, src, m.TSV.AutoImport); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// ProjectFiles lists the tsv.config.json and tsv.package.json that govern
// files in dir, the ones that exist. `tsv dev` watches them.
func ProjectFiles(dir string) []string {
	var out []string
	for _, name := range []string{configFile, manifestFile} {
		if path, _ := findUp(dir, name); path != "" {
			out = append(out, path)
		}
	}
	return out
}

// EnvFilePaths are the "envFiles" of the manifest as absolute paths. They are
// confined to the manifest's directory: an absolute path, or one that leaves
// it (also through symlinks), is an error at its position in tsv.package.json,
// since reading it would bypass --allow-read.
func (m *Manifest) EnvFilePaths() ([]string, error) {
	src := ""
	if data, err := os.ReadFile(filepath.Join(m.Dir, manifestFile)); err == nil {
		src = string(data)
	}
	root, err := filepath.EvalSymlinks(m.Dir)
	if err != nil {
		root = m.Dir
	}
	var out []string
	for _, f := range m.TSV.EnvFiles {
		fail := func(why string) error {
			line, col := lineCol(src, keyOffset(src, f))
			return newError(m.File, line, col, "envFiles: %q %s; env files must stay inside the project directory", f, why)
		}
		if filepath.IsAbs(f) || filepath.VolumeName(f) != "" {
			return nil, fail("is an absolute path")
		}
		p := filepath.Join(m.Dir, filepath.FromSlash(f))
		if !within(m.Dir, p) {
			return nil, fail("leaves the project directory")
		}
		// The real path of the file, or of its nearest existing parent.
		real, probe := "", p
		for {
			if r, err := filepath.EvalSymlinks(probe); err == nil {
				real = filepath.Join(r, strings.TrimPrefix(p, probe))
				break
			}
			up := filepath.Dir(probe)
			if up == probe {
				break
			}
			probe = up
		}
		if real != "" && !within(root, real) {
			return nil, fail("resolves through a symlink outside the project directory")
		}
		out = append(out, p)
	}
	return out, nil
}

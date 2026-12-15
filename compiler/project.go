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

// Manifest is a parsed tsv.package.json (strict JSON: `tsv get` and
// `tsv tidy` rewrite it, which would drop comments).
type Manifest struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	TSV     struct {
		Dependencies map[string]string `json:"dependencies,omitempty"`
		EnvFiles     []string          `json:"envFiles,omitempty"`
		// Permissions is kept raw so `tsv get` and `tidy` rewrite it intact;
		// Perms is its parsed form (stage 26a).
		Permissions json.RawMessage `json:"permissions,omitempty"`
		// AutoImport is kept raw like Permissions; Auto is its parsed form
		// (stage 35), only for the root project.
		AutoImport json.RawMessage `json:"autoImport,omitempty"`
	} `json:"tsv"`
	Perms *ManifestPerms `json:"-"`
	Auto  *AutoImport    `json:"-"`
	File  string         `json:"-"` // as shown in diagnostics
	Dir   string         `json:"-"` // the package root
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
	if path := findUp(dir, configFile); path != "" {
		if p.Config, err = loadConfig(path, shown(path, dir)); err != nil {
			return nil, err
		}
	}
	if path := findUp(dir, manifestFile); path != "" {
		if p.Manifest, err = loadManifest(path, shown(path, dir)); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// findUp returns the path of the first file called name in dir or above.
func findUp(dir, name string) string {
	for {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && st.Mode().IsRegular() {
			return filepath.Join(dir, name)
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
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
	if err := rejectUnknownKeys(file, src, top, []string{"name", "version", "tsv"}, "top-level"); err != nil {
		return nil, err
	}
	var sect map[string]json.RawMessage
	if raw, ok := top["tsv"]; ok {
		if err := json.Unmarshal(raw, &sect); err != nil {
			return nil, keyErr(file, src, "tsv", "\"tsv\" must be an object")
		}
	}
	if err := rejectUnknownKeys(file, src, sect, []string{"dependencies", "envFiles", "permissions", "autoImport"}, "\"tsv\""); err != nil {
		return nil, err
	}
	m := &Manifest{File: file, Dir: filepath.Dir(path)}
	if err := decodeJSON(file, src, false, m); err != nil {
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
		if path := findUp(dir, name); path != "" {
			out = append(out, path)
		}
	}
	return out
}

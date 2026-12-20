package compiler

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Named dependencies: `"owner/pkg": { "github.com/owner/pkg": "v1.0.0" }`
// (spec/decisions.md "Named dependencies and package defaults"). The maps
// keep module -> version; Manifest.Names keeps name -> module.

// Deps is a dependency section. Both entry forms decode to module -> value;
// the names are read (and validated, with positions) by parseNames.
type Deps map[string]string

func (d *Deps) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*d = Deps{}
	for k, v := range raw {
		if strings.HasPrefix(strings.TrimSpace(string(v)), "{") {
			var inner map[string]string
			if err := json.Unmarshal(v, &inner); err != nil {
				return err
			}
			for mod, val := range inner {
				if len(inner) == 1 {
					(*d)[mod] = val
				}
			}
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return err
		}
		(*d)[k] = s
	}
	return nil
}

var nameSegRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// checkName is the rules of a dependency name.
func checkName(name string) error {
	for _, bad := range []string{".", "/", "@", "tsv:", "node:"} {
		if strings.HasPrefix(name, bad) {
			return errorf("dependency name %q must not start with %q", name, bad)
		}
	}
	segs := strings.Split(name, "/")
	if len(segs) > 2 {
		return errorf("dependency name %q must be \"name\" or \"owner/name\"", name)
	}
	for _, s := range segs {
		if !nameSegRe.MatchString(s) {
			return errorf("dependency name %q: %q must be lowercase letters, digits, '.', '_' or '-', starting with a letter or digit", name, s)
		}
	}
	if strings.Contains(segs[0], ".") {
		return errorf("dependency name %q: the first segment must not contain a dot (it would look like a host)", name)
	}
	if _, ok := stdSpecifiers[name]; ok {
		return errorf("dependency name %q is a standard module", name)
	}
	return nil
}

// parseNames reads the named entries of the three sections of sect and
// checks the rules; names are per manifest.
func parseNames(file, src string, sect map[string]json.RawMessage) (map[string]string, error) {
	names := map[string]string{}
	byMod := map[string]string{}
	for _, sec := range []string{"dependencies", "devDependencies", "peerDependencies"} {
		var raw map[string]json.RawMessage
		if json.Unmarshal(sect[sec], &raw) != nil {
			continue
		}
		keys := make([]string, 0, len(raw))
		for k := range raw {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !strings.HasPrefix(strings.TrimSpace(string(raw[k])), "{") {
				continue
			}
			var inner map[string]json.RawMessage
			if json.Unmarshal(raw[k], &inner) != nil || len(inner) != 1 {
				return nil, keyErr(file, src, k, "%s: the entry %q must hold exactly one { module: version }", sec, k)
			}
			for mod := range inner {
				if err := checkName(k); err != nil {
					return nil, keyErr(file, src, k, "%s: %s", sec, err)
				}
				if prev, dup := names[k]; dup && prev != mod {
					return nil, keyErr(file, src, k, "%s: the name %q is used for both %s and %s", sec, k, prev, mod)
				}
				if prev, ok := byMod[mod]; ok && prev != k {
					return nil, keyErr(file, src, k, "%s: %s is named both %q and %q", sec, mod, prev, k)
				}
				names[k], byMod[mod] = mod, k
			}
		}
	}
	return names, nil
}

// expandName rewrites an import specifier that starts with a dependency name
// (the longest one) into the module path.
func (m *Manifest) expandName(spec string) (string, bool) {
	best := ""
	for n := range m.Names {
		if (spec == n || strings.HasPrefix(spec, n+"/")) && len(n) > len(best) {
			best = n
		}
	}
	if best == "" {
		return spec, false
	}
	return m.Names[best] + strings.TrimPrefix(spec, best), true
}

// nameOfModule is the name mod is recorded under, "" when plain.
func (m *Manifest) nameOfModule(mod string) string {
	for n, mm := range m.Names {
		if mm == mod {
			return n
		}
	}
	return ""
}

// resolveDep maps a command argument (a name or a module path) to the module.
func (m *Manifest) resolveDep(arg string) string {
	if mod, ok := m.Names[arg]; ok {
		return mod
	}
	return arg
}

// dropName forgets the name of mod when no section holds it any more.
func (m *Manifest) dropName(mod string) {
	t := &m.TSV
	if _, ok := t.Dependencies[mod]; ok {
		return
	}
	if _, ok := t.DevDependencies[mod]; ok {
		return
	}
	if _, ok := t.PeerDependencies[mod]; ok {
		return
	}
	for n, mm := range m.Names {
		if mm == mod {
			delete(m.Names, n)
		}
	}
}

func (m *Manifest) render(d Deps) map[string]json.RawMessage {
	if len(d) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(d))
	for mod, v := range d {
		val, _ := json.Marshal(v)
		if n := m.nameOfModule(mod); n != "" {
			inner, _ := json.Marshal(map[string]string{mod: v})
			out[n] = inner
			continue
		}
		out[mod] = val
	}
	return out
}

// MarshalJSON writes named entries in their object form.
func (m *Manifest) MarshalJSON() ([]byte, error) {
	t := &m.TSV
	type tsvOut struct {
		Dependencies         map[string]json.RawMessage `json:"dependencies,omitempty"`
		DevDependencies      map[string]json.RawMessage `json:"devDependencies,omitempty"`
		PeerDependencies     map[string]json.RawMessage `json:"peerDependencies,omitempty"`
		PeerDependenciesMeta map[string]PeerMeta        `json:"peerDependenciesMeta,omitempty"`
		EnvFiles             []string                   `json:"envFiles,omitempty"`
		Permissions          json.RawMessage            `json:"permissions,omitempty"`
		AutoImport           json.RawMessage            `json:"autoImport,omitempty"`
		TrustedKeys          []string                   `json:"trustedKeys,omitempty"`
		RequireSigned        bool                       `json:"requireSigned,omitempty"`
		OutDir               string                     `json:"outDir,omitempty"`
	}
	return json.Marshal(struct {
		Name        string          `json:"name,omitempty"`
		Version     string          `json:"version,omitempty"`
		Description string          `json:"description,omitempty"`
		Homepage    string          `json:"homepage,omitempty"`
		Author      json.RawMessage `json:"author,omitempty"`
		Repository  string          `json:"repository,omitempty"`
		Main        string          `json:"main,omitempty"`
		TSV         tsvOut          `json:"tsv"`
	}{m.Name, m.Version, m.Description, m.Homepage, m.Author, m.Repository, m.Main,
		tsvOut{m.render(t.Dependencies), m.render(t.DevDependencies), m.render(t.PeerDependencies), t.PeerDependenciesMeta,
			t.EnvFiles, t.Permissions, t.AutoImport, t.TrustedKeys, t.RequireSigned, t.OutDir}})
}

// normalizeModuleArg turns the URL forms of a repository into a module path:
// https://host/owner/repo[.git] and git@host:owner/repo.git.
func normalizeModuleArg(arg string) (mod, note string, err error) {
	rest := ""
	switch {
	case strings.HasPrefix(arg, "https://"):
		rest = strings.TrimPrefix(arg, "https://")
	case strings.HasPrefix(arg, "git@") && strings.Contains(arg, ":") && !strings.Contains(arg, "://"):
		rest = strings.Replace(strings.TrimPrefix(arg, "git@"), ":", "/", 1)
	case strings.Contains(arg, "://"):
		return "", "", errorf("%q is not a module path; expected host/owner/repo, as in github.com/user/repo (drop the https:// prefix)", arg)
	default:
		return arg, "", nil
	}
	mod = strings.TrimSuffix(strings.TrimSuffix(rest, "/"), ".git")
	return mod, "using " + mod + " from " + arg, nil
}

// chooseName decides under which name the just-added module is recorded and
// records it: --name wins, an existing name stays, else the `owner/pkg`
// name of the package's own manifest. It returns the name ("" for plain).
func (r *remoteSet) chooseName(mod string, sec Section, opt AddOptions) (string, error) {
	m := r.root
	if opt.NoName {
		return "", nil
	}
	set := func(name string) {
		for n, mm := range m.Names {
			if mm == mod {
				delete(m.Names, n)
			}
		}
		if m.Names == nil {
			m.Names = map[string]string{}
		}
		m.Names[name] = mod
	}
	if opt.Name != "" {
		set(opt.Name)
		return opt.Name, nil
	}
	if m.nameOfModule(mod) != "" || sec == SecPeer {
		return "", nil
	}
	_, ver, err := r.selectedTree(mod)
	if err != nil {
		return "", nil
	}
	pm, err := r.manifest(node{mod, ver})
	if err != nil || pm == nil || strings.Count(pm.Name, "/") != 1 || checkName(pm.Name) != nil {
		return "", nil
	}
	for _, sec := range []Deps{m.TSV.Dependencies, m.TSV.DevDependencies, m.TSV.PeerDependencies} {
		if _, clash := sec[pm.Name]; clash {
			return "", errorf("the name %q of %s is also a dependency's module path; use --name <other> or --no-name", pm.Name, mod)
		}
	}
	if other, taken := m.Names[pm.Name]; taken && other != mod {
		return "", errorf("the name %q of %s is already used for %s; use --name <other> or --no-name", pm.Name, mod, other)
	}
	set(pm.Name)
	return pm.Name, nil
}

var importSpecRe = regexp.MustCompile(`^\s*(?:import|export)\b[^"']*?(?:from\s*)?"([^"]*)$`)

// completeImportSpec lists the dependency names and module paths of the
// manifest that govern path when the cursor (the end of before) is inside the
// string of an import specifier.
func completeImportSpec(path, before string) ([]Completion, bool) {
	m := importSpecRe.FindStringSubmatch(before)
	if m == nil {
		return nil, false
	}
	typed := m[1]
	p, err := FindProject(filepath.Dir(path))
	if err != nil || p.Manifest == nil {
		return nil, true
	}
	var out []Completion
	seen := map[string]bool{}
	add := func(label, detail string) {
		if !seen[label] && strings.HasPrefix(label, typed) {
			seen[label] = true
			out = append(out, Completion{Label: label, Kind: "module", Detail: detail})
		}
	}
	for n, mod := range p.Manifest.Names {
		add(n, mod)
	}
	t := &p.Manifest.TSV
	for _, set := range []Deps{t.Dependencies, t.DevDependencies} {
		for mod := range set {
			add(mod, "dependency")
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out, true
}

package compiler

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Manifest permissions (stage 26a): the "permissions" object of the "tsv"
// section of tsv.package.json. It has the scopes of the --allow-* flags plus
// `import`, and named profiles that add to the base. See spec/permissions.md.

// Grant is one kind of permission in the manifest: absent, `true` (Whole), or
// a list of scopes. `false` and `[]` are a present but empty grant.
type Grant struct {
	Set    bool
	Whole  bool
	Scopes []string
}

// PermSpec is the permissions of the base section or of one profile.
type PermSpec struct {
	All                                     bool
	Read, Write, Env, Net, Sys, Run, Import Grant
}

// ManifestPerms is the parsed "permissions" section.
type ManifestPerms struct {
	Base     PermSpec
	Profiles map[string]PermSpec
}

// ProfileNames lists the profiles of the manifest, sorted.
func (m *Manifest) ProfileNames() []string {
	if m == nil || m.Perms == nil {
		return nil
	}
	var out []string
	for n := range m.Perms.Profiles {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Path is the manifest's file as messages show it: relative to the working
// directory when it lies below it, otherwise absolute.
func (m *Manifest) Path() string {
	abs := filepath.Join(m.Dir, manifestFile)
	if wd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(wd, abs); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return abs
}

// HasProfile reports whether the manifest declares the named profile.
func (m *Manifest) HasProfile(name string) bool {
	if m == nil || m.Perms == nil {
		return false
	}
	_, ok := m.Perms.Profiles[name]
	return ok
}

// Effective is the base permissions plus the named profile ("" for none). An
// unknown profile is an error naming the ones that exist.
func (m *Manifest) Effective(profile string) (PermSpec, error) {
	var base PermSpec
	if m != nil && m.Perms != nil {
		base = m.Perms.Base
	}
	if profile == "" {
		return base, nil
	}
	if m == nil {
		return base, fmt.Errorf("unknown permission profile %q: there is no tsv.package.json", profile)
	}
	p, ok := m.Perms.profile(profile)
	if !ok {
		have := "it declares none"
		if names := m.ProfileNames(); len(names) > 0 {
			have = "it declares: " + strings.Join(names, ", ")
		}
		return base, fmt.Errorf("unknown permission profile %q in %s; %s", profile, m.Path(), have)
	}
	return base.Add(p), nil
}

func (p *ManifestPerms) profile(name string) (PermSpec, bool) {
	if p == nil {
		return PermSpec{}, false
	}
	s, ok := p.Profiles[name]
	return s, ok
}

// Add merges b into a: grants are unions.
func (a PermSpec) Add(b PermSpec) PermSpec {
	return PermSpec{All: a.All || b.All, Read: a.Read.add(b.Read), Write: a.Write.add(b.Write),
		Env: a.Env.add(b.Env), Net: a.Net.add(b.Net), Sys: a.Sys.add(b.Sys), Run: a.Run.add(b.Run), Import: a.Import.add(b.Import)}
}

func (a Grant) add(b Grant) Grant {
	out := Grant{Set: a.Set || b.Set, Whole: a.Whole || b.Whole}
	seen := map[string]bool{}
	for _, s := range append(append([]string(nil), a.Scopes...), b.Scopes...) {
		if !seen[s] {
			seen[s] = true
			out.Scopes = append(out.Scopes, s)
		}
	}
	return out
}

// Scopes is the grant as vm scopes: nil denies, [""] grants the whole class.
func (g Grant) vmScopes() []string {
	if g.Whole {
		return []string{""}
	}
	return g.Scopes
}

// VM converts the spec to the grants the VM enforces (import is the
// compiler's, see ImportPolicy).
func (s PermSpec) VM() vm.Permissions {
	if s.All {
		return vm.AllowAll()
	}
	return vm.Permissions{Read: s.Read.vmScopes(), Write: s.Write.vmScopes(), Env: s.Env.vmScopes(), Net: s.Net.vmScopes(), Sys: s.Sys.vmScopes(), Run: s.Run.vmScopes()}
}

// ImportPolicy says which remote hosts a program may import from. The zero
// value restricts nothing; Restrict with no Hosts denies every remote import.
type ImportPolicy struct {
	Restrict bool
	Hosts    []string
}

// ImportPolicy is the import policy of the spec: no `import` key (or `true`, or
// `all`) restricts nothing, so projects written before stage 26a keep working.
func (s PermSpec) ImportPolicy() ImportPolicy {
	if s.All || !s.Import.Set || s.Import.Whole {
		return ImportPolicy{}
	}
	return ImportPolicy{Restrict: true, Hosts: s.Import.Scopes}
}

// Allows reports whether the remote module mod (host/owner/repo) may be
// imported: a scope allows a module equal to it or below it.
func (p ImportPolicy) Allows(mod string) bool {
	if !p.Restrict {
		return true
	}
	for _, h := range p.Hosts {
		if mod == h || strings.HasPrefix(mod, strings.TrimSuffix(h, "/")+"/") {
			return true
		}
	}
	return false
}

// BuildOptions tune how a program is loaded. The zero value is the default:
// the import policy comes from the base permissions of the manifest.
type BuildOptions struct {
	Import *ImportPolicy
	// Offline makes a remote package missing from the cache and vendor/ an
	// error instead of a download (the language server never uses the network).
	Offline bool
	// SkipSignatures turns the signature policy off: `tsv build --lib` links
	// its own, not yet signed, output as a probe.
	SkipSignatures bool
	// AllowDev lets the program import the project's devDependencies; set by
	// `tsv test`, `tsv dev`, `tsv repl`, `tsv debug` and the language server.
	AllowDev bool
	// Timings, when set, receives how long each phase of BuildFile took.
	Timings *Timings
	// unitDecl, when set, replaces the source of a module by the
	// declarations of its unit (stage 55b).
	unitDecl func(key string) (*vm.Library, bool)
}

// Timings are the phases of a build (`tsv build --timings`).
type Timings struct {
	Load, Check, Codegen time.Duration
	// Marshal is the serialization of the image and Cache the lookup, on a
	// cached build (Hit: the image came from the cache, nothing was compiled).
	Marshal, Cache time.Duration
	Hit            bool
	// Units is what the unit pipeline did (stage 55b), nil when it was not asked for.
	Units *UnitStats
}

func firstOpts(opts []BuildOptions) BuildOptions {
	if len(opts) > 0 {
		return opts[0]
	}
	return BuildOptions{}
}

// --- parsing ---

var permKinds = []string{"read", "write", "env", "net", "sys", "run", "import", "all"}

// keyOffsets maps the path of every object key of the strict JSON src
// ("tsv\x00permissions\x00read") to the offset of its quoted text, so a
// diagnostic points at the right key whatever else the file spells the same.
func keyOffsets(src string) map[string]int {
	out := map[string]int{}
	dec := json.NewDecoder(strings.NewReader(src))
	type frame struct {
		obj    bool
		expect bool // an object waiting for its next key
		key    string
	}
	var stack []frame
	path := func(extra string) string {
		var parts []string
		for _, f := range stack {
			if f.obj && f.key != "" {
				parts = append(parts, f.key)
			}
		}
		if extra != "" {
			parts = append(parts, extra)
		}
		return strings.Join(parts, "\x00")
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		if n := len(stack); n > 0 && stack[n-1].obj && stack[n-1].expect {
			if k, ok := tok.(string); ok {
				q, _ := json.Marshal(k)
				out[path(k)] = max(int(dec.InputOffset())-len(q), 0)
				stack[n-1].key, stack[n-1].expect = k, false
				continue
			}
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				stack = append(stack, frame{obj: v == '{', expect: v == '{'})
				continue
			default:
				stack = stack[:len(stack)-1]
			}
		}
		// a value ended: the enclosing object wants a key again
		if n := len(stack); n > 0 && stack[n-1].obj {
			stack[n-1].expect, stack[n-1].key = true, ""
		}
	}
}

func posErr(file, src string, off int, format string, args ...any) error {
	line, col := lineCol(src, off)
	return newError(file, line, col, format, args...)
}

func isNull(raw json.RawMessage) bool { return strings.TrimSpace(string(raw)) == "null" }

func parsePerms(file, src, dir string, raw json.RawMessage) (*ManifestPerms, error) {
	offs := keyOffsets(src)
	at := func(path ...string) int { return offs[strings.Join(path, "\x00")] }
	root := []string{"tsv", "permissions"}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || isNull(raw) {
		return nil, posErr(file, src, at(root...), "\"permissions\" must be an object")
	}
	if err := rejectUnknownKeys(file, src, top, append([]string{"profiles"}, permKinds...), "\"permissions\""); err != nil {
		return nil, err
	}
	out := &ManifestPerms{Profiles: map[string]PermSpec{}}
	var err error
	if out.Base, err = parseSpec(file, src, dir, offs, root, top); err != nil {
		return nil, err
	}
	if rawProfiles, ok := top["profiles"]; ok {
		pPath := append(append([]string(nil), root...), "profiles")
		var profiles map[string]json.RawMessage
		if err := json.Unmarshal(rawProfiles, &profiles); err != nil || isNull(rawProfiles) {
			return nil, posErr(file, src, at(pPath...), "\"profiles\" must be an object of named profiles")
		}
		names := make([]string, 0, len(profiles))
		for n := range profiles {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			nPath := append(append([]string(nil), pPath...), n)
			var body map[string]json.RawMessage
			if err := json.Unmarshal(profiles[n], &body); err != nil || isNull(profiles[n]) {
				return nil, posErr(file, src, at(nPath...), "profile %q must be an object", n)
			}
			if err := rejectUnknownKeys(file, src, body, permKinds, fmt.Sprintf("profile %q", n)); err != nil {
				return nil, err
			}
			if out.Profiles[n], err = parseSpec(file, src, dir, offs, nPath, body); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func parseSpec(file, src, dir string, offs map[string]int, path []string, obj map[string]json.RawMessage) (PermSpec, error) {
	var s PermSpec
	at := func(kind string) int { return offs[strings.Join(append(append([]string(nil), path...), kind), "\x00")] }
	if raw, ok := obj["all"]; ok {
		if err := json.Unmarshal(raw, &s.All); err != nil || isNull(raw) {
			return s, posErr(file, src, at("all"), "\"all\" must be true or false")
		}
	}
	for kind, dst := range map[string]*Grant{"read": &s.Read, "write": &s.Write, "env": &s.Env, "net": &s.Net, "sys": &s.Sys, "run": &s.Run, "import": &s.Import} {
		raw, ok := obj[kind]
		if !ok {
			continue
		}
		off := at(kind)
		g, err := parseGrant(raw)
		if err != nil {
			return s, posErr(file, src, off, "%q must be true, false or a list of strings", kind)
		}
		if kind == "read" || kind == "write" {
			for i, p := range g.Scopes {
				if p == "" {
					return s, posErr(file, src, off, "%q has an empty path", kind)
				}
				if !filepath.IsAbs(p) {
					g.Scopes[i] = filepath.Join(dir, filepath.FromSlash(p))
				}
			}
		}
		if kind == "run" {
			for i, p := range g.Scopes {
				if strings.Contains(p, "/") && !filepath.IsAbs(p) {
					g.Scopes[i] = filepath.Join(dir, filepath.FromSlash(p))
				}
			}
		}
		if kind == "net" {
			if err := vm.ValidateNetScopes(g.Scopes); err != nil {
				return s, posErr(file, src, off, "%s", strings.TrimPrefix(err.Error(), "--allow-net: "))
			}
		}
		if kind == "sys" {
			if err := vm.ValidateSysScopes(g.Scopes); err != nil {
				return s, posErr(file, src, off, "%s", strings.TrimPrefix(err.Error(), "--allow-sys: "))
			}
		}
		if kind != "import" && !g.Whole {
			for _, sc := range g.Scopes {
				if sc == "" {
					return s, posErr(file, src, off, "%q has an empty scope", kind)
				}
			}
		}
		*dst = g
	}
	return s, nil
}

func parseGrant(raw json.RawMessage) (Grant, error) {
	if isNull(raw) {
		return Grant{}, fmt.Errorf("null grant")
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return Grant{Set: true, Whole: b}, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil || list == nil {
		return Grant{}, fmt.Errorf("bad grant")
	}
	return Grant{Set: true, Scopes: list}, nil
}

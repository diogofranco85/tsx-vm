package compiler

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The package commands (tsv add, install, remove, update, prune, vendor, why, list). They
// share the resolver's remoteSet, so they verify and hash exactly as a build.

// openManifest loads the manifest governing dir; with create, a missing one is
// made in dir.
func openManifest(dir string, create bool) (*remoteSet, error) {
	p, err := FindProject(dir)
	if err != nil {
		return nil, err
	}
	if p.Manifest == nil {
		if !create {
			return nil, errorf("no tsv.package.json found in %s or above; run `tsv add <module>@<version>` to create one", dir)
		}
		abs, _ := filepath.Abs(dir)
		p.Manifest = &Manifest{File: manifestFile, Dir: abs}
	}
	r := newRemoteSet(p.Manifest, true)
	if p.Manifest.Perms != nil {
		r.imports = p.Manifest.Perms.Base.ImportPolicy()
	}
	return r, nil
}

func (r *remoteSet) saveManifest() error {
	data, err := json.MarshalIndent(r.root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(r.root.Dir, manifestFile), append(data, '\n'), 0o644)
}

// finish resolves the graph, drops stale tsv.sum lines and writes both files.
func (r *remoteSet) finish() error {
	r.g = nil
	g, err := r.graph()
	if err != nil {
		return err
	}
	if err := r.ensure(); err != nil {
		return err
	}
	r.retain(g)
	if err := r.writeSum(); err != nil {
		return err
	}
	return r.saveManifest()
}

// Add adds or updates the dependency mod in the manifest governing dir
// (creating one in dir when there is none), downloads it and records its
// checksum. An empty version means the latest semver tag. It returns the
// module@version that was written.
func Add(dir, mod, ver string) (string, error) {
	if err := validModule(mod); err != nil {
		return "", err
	}
	r, err := openManifest(dir, true)
	if err != nil {
		return "", err
	}
	r.vendor = "" // a new dependency comes from the cache; `tsv vendor` copies it afterwards
	if ver == "" {
		if ver, err = latestVersion(mod); err != nil {
			return "", err
		}
	}
	if !validVersion(ver) {
		return "", errorf("version %q must be an exact semver tag (v1.2.3) or a commit hash; ranges and branches are not supported", ver)
	}
	if r.root.TSV.Dependencies == nil {
		r.root.TSV.Dependencies = map[string]string{}
	}
	r.root.TSV.Dependencies[mod] = ver
	if err := r.finish(); err != nil {
		return "", err
	}
	return mod + "@" + ver, nil
}

// Install downloads every module of the graph into the cache (or checks
// vendor/ when it exists) and records what tsv.sum lacks, leaving the manifest
// alone. With frozen it changes nothing: a missing or stale tsv.sum line is an
// error. It returns the modules of the graph.
func Install(dir string, frozen bool) ([]string, error) {
	r, err := openManifest(dir, false)
	if err != nil {
		return nil, err
	}
	r.learn = !frozen
	g, err := r.graph()
	if err != nil {
		return nil, err
	}
	if err := r.ensure(); err != nil {
		return nil, err
	}
	var out []string
	keep := map[string]bool{}
	for _, n := range g.nodes {
		if _, err := r.tree(n); err != nil {
			return nil, err
		}
		keep[n.mod+" "+n.ver] = true
		out = append(out, n.String())
	}
	if frozen {
		for k := range r.sum {
			if !keep[k] {
				return nil, errorf("tsv.sum lists %s, which the project no longer requires; run `tsv install` to rewrite it", k)
			}
		}
		return out, nil
	}
	r.retain(g)
	return out, r.writeSum()
}

// Remove deletes the direct dependencies mods from the manifest and rewrites
// tsv.sum.
func Remove(dir string, mods []string) error {
	r, err := openManifest(dir, false)
	if err != nil {
		return err
	}
	r.vendor = "" // see Add
	for _, m := range mods {
		if _, ok := r.root.TSV.Dependencies[m]; !ok {
			return errorf("%s is not a dependency in %s", m, manifestFile)
		}
		delete(r.root.TSV.Dependencies, m)
	}
	return r.finish()
}

// UpdateDeps moves the direct dependencies mods (all of them when empty) to their
// latest semver tag and returns "module old -> new" lines for the ones that
// changed.
func UpdateDeps(dir string, mods []string) ([]string, error) {
	r, err := openManifest(dir, false)
	if err != nil {
		return nil, err
	}
	r.vendor = "" // see Add
	deps := r.root.TSV.Dependencies
	if len(mods) == 0 {
		for m := range deps {
			mods = append(mods, m)
		}
		sort.Strings(mods)
	}
	var out []string
	for _, m := range mods {
		old, ok := deps[m]
		if !ok {
			return nil, errorf("%s is not a dependency in %s", m, manifestFile)
		}
		ver, err := latestVersion(m)
		if err != nil {
			return nil, err
		}
		if ver != old {
			deps[m] = ver
			out = append(out, m+" "+old+" -> "+ver)
		}
	}
	return out, r.finish()
}

// importedModules lists the remote import specifiers of every .tsv file under
// the manifest's directory (vendor/ and hidden directories excluded).
func importedModules(root string) ([]string, error) {
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (d.Name() == "vendor" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".tsv") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f, err := Parse(string(src), shown(p, root))
		if err != nil {
			return err
		}
		for _, d := range f.Imports {
			seen[d.Ref.Path] = true
		}
		for _, e := range f.Exports {
			if e.From != nil {
				seen[e.From.Path] = true
			}
		}
		for _, s := range f.Stars {
			seen[s.Path] = true
		}
		return nil
	})
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out, err
}

// Prune makes the manifest list exactly the remote modules the project's files
// import (adding the latest tag of a missing one, removing unused ones) and
// rewrites tsv.sum. It returns the modules added and removed.
func Prune(dir string) (added, removed []string, err error) {
	r, err := openManifest(dir, false)
	if err != nil {
		return nil, nil, err
	}
	r.vendor = "" // see Add
	specs, err := importedModules(r.root.Dir)
	if err != nil {
		return nil, nil, err
	}
	cfg, err := FindProject(r.root.Dir)
	if err != nil {
		return nil, nil, err
	}
	deps := r.root.TSV.Dependencies
	used := map[string]bool{}
	for _, spec := range specs {
		if !remoteLike(spec) {
			continue
		}
		if cfg.Config != nil {
			if rule, _, aerr := cfg.Config.aliasMatch(spec); aerr != nil || rule != nil {
				continue // an alias, not a remote package
			}
		}
		if _, ok, _ := stdSpec(spec); ok {
			continue
		}
		mod := ""
		for dep := range deps {
			if (spec == dep || strings.HasPrefix(spec, dep+"/")) && len(dep) > len(mod) {
				mod = dep
			}
		}
		if mod == "" {
			mod = moduleGuess(spec)
			if err := validModule(mod); err != nil {
				return nil, nil, err
			}
			ver, err := latestVersion(mod)
			if err != nil {
				return nil, nil, err
			}
			if deps == nil {
				deps = map[string]string{}
				r.root.TSV.Dependencies = deps
			}
			deps[mod] = ver
			added = append(added, mod+"@"+ver)
		}
		used[mod] = true
	}
	for mod := range deps {
		if !used[mod] {
			removed = append(removed, mod+"@"+deps[mod])
			delete(deps, mod)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed, r.finish()
}

// Vendor copies every module of the graph into <root>/vendor, replacing a
// previous copy, and checks each copy against tsv.sum.
func Vendor(dir string) ([]string, error) {
	r, err := openManifest(dir, false)
	if err != nil {
		return nil, err
	}
	r.learn = false
	r.vendor = "" // copy from the cache, not from the copy being replaced
	final := filepath.Join(r.root.Dir, "vendor")
	tmp := final + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	g, err := r.graph()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range g.nodes {
		src, err := r.tree(n)
		if err != nil {
			return nil, err
		}
		dest := filepath.Join(tmp, filepath.FromSlash(n.mod)+"@"+n.ver)
		if err := copyTree(src, dest); err != nil {
			return nil, err
		}
		got, err := dirHash(n.mod, n.ver, dest)
		if err != nil {
			return nil, err
		}
		if got != r.sum[n.mod+" "+n.ver] {
			return nil, errorf("checksum mismatch for %s after copying to vendor/", n)
		}
		out = append(out, n.String())
	}
	if err := os.RemoveAll(final); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, final); err != nil {
		return nil, err
	}
	return out, nil
}

func copyTree(src, dest string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

// Why returns the chain of requirements from the project to mod:
// ["github.com/a/a@v1.0.0", "github.com/b/b@v2.0.0"] means the project
// requires a, which requires b.
func Why(dir, mod string) ([]string, error) {
	r, err := openManifest(dir, false)
	if err != nil {
		return nil, err
	}
	r.learn = false
	g, err := r.graph()
	if err != nil {
		return nil, err
	}
	prev := map[node]node{}
	queue := g.edges[node{}]
	for _, n := range queue {
		prev[n] = node{}
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if n.mod == mod && n.ver == g.selected[mod] {
			var chain []string
			for c := n; c != (node{}); c = prev[c] {
				chain = append([]string{c.String()}, chain...)
			}
			return chain, nil
		}
		for _, e := range g.edges[n] {
			if _, ok := prev[e]; !ok {
				prev[e] = n
				queue = append(queue, e)
			}
		}
	}
	return nil, errorf("%s is not required by this project", mod)
}

// Graph (tsv list) returns the requirement graph as "from to" lines; the project is
// called by its manifest name ("." when it has none).
func Graph(dir string) ([]string, error) {
	r, err := openManifest(dir, false)
	if err != nil {
		return nil, err
	}
	r.learn = false
	g, err := r.graph()
	if err != nil {
		return nil, err
	}
	name := r.root.Name
	if name == "" {
		name = "."
	}
	var out []string
	for _, from := range append([]node{{}}, g.nodes...) {
		label := name
		if from != (node{}) {
			label = from.String()
		}
		for _, to := range g.edges[from] {
			out = append(out, label+" "+to.String())
		}
	}
	return out, nil
}

package compiler

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The package commands (tsv add, install, remove, update, prune, vendor, why, list). They
// share the resolver's remoteSet, so they verify and hash exactly as a build.

// openManifest loads the manifest governing dir; with create, a missing one is
// made in dir.
func openManifest(dir string, create bool) (*remoteSet, error) {
	r, err := openProject(dir, create)
	if err == nil && r.root.Type == TypeWorkspace {
		return nil, errorf("%s is a workspace and has no dependencies of its own; run this inside a member (%s), or use tsv install at the root", r.root.Path(), strings.Join(r.root.Members, ", "))
	}
	return r, err
}

// openProject is openManifest that also accepts a workspace root.
func openProject(dir string, create bool) (*remoteSet, error) {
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
	if err := r.settle(); err != nil {
		return err
	}
	return r.saveManifest()
}

// settle is finish without writing the manifest.
func (r *remoteSet) settle() error {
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
	return r.syncVendor(g)
}

// syncVendor makes every node of g present in ./vendor (in ~/.tsv/vendor with
// --global, which touches nothing else) and drops the ./vendor entries the
// graph no longer has. Each copy is hashed against tsv.sum.
func (r *remoteSet) syncVendor(g *graph) error {
	dest := r.vendor
	if r.toHome {
		dest = r.global
	}
	if dest == "" {
		return errorf("no home directory for ~/.tsv/vendor; set TSV_HOME")
	}
	keep := map[string]bool{}
	for _, n := range g.nodes {
		rel := filepath.FromSlash(n.mod) + "@" + n.ver
		keep[rel] = true
		target := filepath.Join(dest, rel)
		if _, err := os.Stat(target); err == nil {
			continue
		}
		src, err := r.tree(n)
		if err != nil {
			return err
		}
		if err := copyVerified(r, n, src, target); err != nil {
			return err
		}
		r.progress.copied(n.String(), dest)
	}
	if r.toHome || r.omitDev {
		return nil // the shared copy is never pruned; a production install keeps dev trees
	}
	return pruneVendor(dest, keep)
}

// copyVerified copies src to target through a temporary name and checks the
// copy against tsv.sum before it takes its place.
func copyVerified(r *remoteSet, n node, src, target string) error {
	tmp := target + ".tmp-" + strconv.Itoa(os.Getpid())
	removeTree(tmp)
	defer removeTree(tmp)
	if err := copyTree(src, tmp); err != nil {
		return err
	}
	got, err := dirHash(n.mod, n.ver, tmp)
	if err != nil {
		return err
	}
	if got != r.sum[n.mod+" "+n.ver] {
		return errorf("checksum mismatch for %s after copying to %s", n, target)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// pruneVendor removes the <module>@<version> directories of dir not in keep.
func pruneVendor(dir string, keep map[string]bool) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && p == dir {
				return nil
			}
			return err
		}
		if !d.IsDir() || p == dir || !strings.Contains(d.Name(), "@") || strings.Contains(d.Name(), ".tmp-") {
			return nil
		}
		if rel, _ := filepath.Rel(dir, p); !keep[rel] {
			removeTree(p)
		}
		return filepath.SkipDir
	})
}

// Section is the manifest section a package command writes to.
type Section string

const (
	SecDeps Section = "dependencies"
	SecDev  Section = "devDependencies"
	SecPeer Section = "peerDependencies"
)

// Add adds or updates the dependency mod in the manifest governing dir
// (creating one in dir when there is none), downloads it and records its
// checksum. An empty version means the latest semver tag. It returns the
// module@version that was written.
func Add(dir, mod, ver string) (string, error) { return AddTo(dir, mod, ver, SecDeps) }

// AddTo is Add into a section. A devDependency is fetched like a dependency;
// a peerDependency takes an npm range (default ^<latest>) and is not fetched.
func AddTo(dir, mod, ver string, sec Section) (string, error) {
	got, _, err := AddWith(dir, mod, ver, sec, AddOptions{})
	return got, err
}

// AddOptions are the naming flags of `tsv add`.
type AddOptions struct {
	Name   string // --name: record the dependency under this name
	Global bool   // --global: keep the copy in ~/.tsv/vendor, none in ./vendor
	NoName bool   // --no-name: keep the plain form
}

// AddWith is AddTo with naming (depnames.go). mod may be a module path, a
// URL of the repository or the name of a dependency already in the manifest;
// note says what was normalized or which name was used.
func AddWith(dir, mod, ver string, sec Section, opt AddOptions) (got, note string, err error) {
	if mod, note, err = normalizeModuleArg(mod); err != nil {
		return "", "", err
	}
	r, err := openManifest(dir, true)
	if err != nil {
		return "", "", err
	}
	mod = r.root.resolveDep(mod)
	if err := validModule(mod); err != nil {
		return "", "", err
	}
	if opt.Name != "" {
		if opt.NoName {
			return "", "", errorf("--name and --no-name cannot be used together")
		}
		if err := checkName(opt.Name); err != nil {
			return "", "", err
		}
		if other, ok := r.root.Names[opt.Name]; ok && other != mod {
			return "", "", errorf("the name %q is already used for %s", opt.Name, other)
		}
	}
	r.toHome = opt.Global
	if ociHost(mod) && sec != SecPeer && plainVerRe.MatchString(ver) {
		ver = "v" + ver // the registry tag has no v (0.1.0); the manifest keeps vX.Y.Z
	}
	if ver == "" {
		if ver, err = latestVersion(mod); err != nil {
			return "", "", err
		}
		if sec == SecPeer {
			ver = "^" + strings.TrimPrefix(ver, "v")
		}
	}
	t := &r.root.TSV
	var target *Deps
	switch sec {
	case SecPeer:
		if _, err := ParseSemRange(ver); err != nil {
			return "", "", err
		}
		target = &t.PeerDependencies
	case SecDev:
		if _, ok := t.Dependencies[mod]; ok {
			return "", "", errorf("%s is already in dependencies; a package cannot be in both dependencies and devDependencies", mod)
		}
		target = &t.DevDependencies
	default:
		if _, ok := t.DevDependencies[mod]; ok {
			return "", "", errorf("%s is already in devDependencies; a package cannot be in both dependencies and devDependencies", mod)
		}
		target = &t.Dependencies
	}
	if sec != SecPeer && !validVersion(ver) {
		return "", "", errorf("version %q must be an exact semver tag (v1.2.3) or a commit hash; ranges and branches are not supported", ver)
	}
	if *target == nil {
		*target = Deps{}
	}
	(*target)[mod] = ver
	if err := r.settle(); err != nil {
		return "", "", err
	}
	if n, nerr := r.chooseName(mod, sec, opt); nerr != nil {
		return "", "", nerr
	} else if n != "" {
		note = strings.TrimSpace(note + " named " + n)
	}
	return mod + "@" + ver, note, r.saveManifest()
}

// Install downloads every module of the graph into the cache (or checks
// vendor/ when it exists) and records what tsv.sum lacks, leaving the manifest
// alone. With frozen it changes nothing: a missing or stale tsv.sum line is an
// error. With production the project's devDependencies are skipped (tsv.sum
// keeps their lines). It returns the modules of the graph.
func Install(dir string, frozen, production bool) ([]string, error) {
	return InstallWith(dir, frozen, production, false)
}

// InstallWith is Install; with global the copies go to ~/.tsv/vendor instead
// of ./vendor.
func InstallWith(dir string, frozen, production, global bool) ([]string, error) {
	r, err := openProject(dir, false)
	if err != nil {
		return nil, err
	}
	r.toHome = global
	r.omitDev = production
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
	if frozen && !production {
		for k := range r.sum {
			if !keep[k] {
				return nil, errorf("tsv.sum lists %s, which the project no longer requires; run `tsv install` to rewrite it", k)
			}
		}
		return out, nil
	}
	if frozen {
		return out, nil
	}
	if !production {
		r.retain(g)
	}
	if err := r.writeSum(); err != nil {
		return nil, err
	}
	return out, r.syncVendor(g)
}

// Remove deletes the direct packages mods from every section of the manifest
// that lists them (dependencies, devDependencies, peerDependencies) and
// rewrites tsv.sum.
func Remove(dir string, mods []string) error {
	r, err := openManifest(dir, false)
	if err != nil {
		return err
	}
	for _, m := range mods {
		t := &r.root.TSV
		m = r.root.resolveDep(m)
		_, d := t.Dependencies[m]
		_, v := t.DevDependencies[m]
		_, p := t.PeerDependencies[m]
		if !d && !v && !p {
			return errorf("%s is not a dependency in %s", m, manifestFile)
		}
		delete(t.Dependencies, m)
		delete(t.DevDependencies, m)
		delete(t.PeerDependencies, m)
		delete(t.PeerDependenciesMeta, m)
		r.root.dropName(m)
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
	deps, devs := r.root.TSV.Dependencies, r.root.TSV.DevDependencies
	if len(mods) == 0 {
		for m := range deps {
			mods = append(mods, m)
		}
		for m := range devs {
			mods = append(mods, m)
		}
		sort.Strings(mods)
	}
	var out []string
	for _, m := range mods {
		m = r.root.resolveDep(m)
		cur := deps
		old, ok := deps[m]
		if !ok {
			cur = devs
			old, ok = devs[m]
		}
		if !ok {
			return nil, errorf("%s is not a dependency in %s", m, manifestFile)
		}
		ver, err := latestVersion(m)
		if err != nil {
			return nil, err
		}
		if ver != old {
			cur[m] = ver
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
	specs, err := importedModules(r.root.Dir)
	if err != nil {
		return nil, nil, err
	}
	cfg, err := FindProject(r.root.Dir)
	if err != nil {
		return nil, nil, err
	}
	deps, devs := r.root.TSV.Dependencies, r.root.TSV.DevDependencies
	used := map[string]bool{}
	for _, spec := range specs {
		if _, ok, _ := stdSpec(spec); !ok {
			if full, named := r.root.expandName(spec); named {
				spec = full
			}
		}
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
		for _, set := range []map[string]string{deps, devs} {
			for dep := range set {
				if (spec == dep || strings.HasPrefix(spec, dep+"/")) && len(dep) > len(mod) {
					mod = dep
				}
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
	// importedModules reads every .tsv file, tests included, so a devDependency
	// used only by *.test.tsv stays.
	for _, set := range []map[string]string{deps, devs} {
		for mod := range set {
			if !used[mod] {
				removed = append(removed, mod+"@"+set[mod])
				delete(set, mod)
				r.root.dropName(mod)
			}
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed, r.finish()
}

// Vendor copies every module of the graph into <root>/vendor, replacing a
// previous copy, and checks each copy against tsv.sum. A dependency's own
// devDependencies are never in the graph; with production the project's are
// left out too.
func Vendor(dir string, production bool) ([]string, error) {
	r, err := openProject(dir, false)
	if err != nil {
		return nil, err
	}
	r.omitDev = production
	r.learn = false
	r.vendor = "" // copy from ~/.tsv/vendor or the cache, not from the copy being replaced
	final := filepath.Join(r.root.sharedDir(), "vendor")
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
	r, err := openProject(dir, false)
	if err != nil {
		return nil, err
	}
	r.learn = false
	mod = r.root.resolveDep(mod)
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
				label := c.String()
				if prev[c] == (node{}) && g.dev[c] {
					label += " (dev)"
				}
				chain = append([]string{label}, chain...)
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
	r, err := openProject(dir, false)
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
			l := label + " " + to.String()
			if from == (node{}) && g.dev[to] {
				l += " (dev)"
			}
			out = append(out, l)
		}
		if m := r.rootOrMan(from); m != nil {
			peers := make([]string, 0, len(m.TSV.PeerDependencies))
			for p := range m.TSV.PeerDependencies {
				peers = append(peers, p)
			}
			sort.Strings(peers)
			for _, p := range peers {
				opt := ""
				if m.TSV.PeerDependenciesMeta[p].Optional {
					opt = ", optional"
				}
				out = append(out, label+" "+p+" "+m.TSV.PeerDependencies[p]+" (peer"+opt+")")
			}
		}
	}
	return out, nil
}

// rootOrMan is the manifest of from (the project for the zero node).
func (r *remoteSet) rootOrMan(from node) *Manifest {
	if from == (node{}) {
		return r.root
	}
	return r.mans[from]
}

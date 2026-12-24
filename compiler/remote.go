package compiler

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// The remote-package set of one build (stage 17): the requirement graph,
// Minimal Version Selection, tsv.sum and the trees on disk.

// node is one module at one version; the zero node is the project itself.
type node struct{ mod, ver string }

func (n node) String() string { return n.mod + "@" + n.ver }

// graph is the requirement graph reachable from the project's manifest.
type graph struct {
	nodes    []node // in discovery order, the project excluded
	edges    map[node][]node
	selected map[string]string // module -> the version MVS chose
	dev      map[node]bool     // the project's own devDependencies
}

type remoteSet struct {
	root *Manifest // the project's manifest; nil when there is none
	// learn records the hash of a tree that tsv.sum does not list yet (tsv add
	// and tsv install); a build leaves it false and treats that as an error.
	learn bool
	// offline: never download a missing tree (the language server).
	offline bool
	// imports is the `import` permission: it gates every node of the graph
	// before anything is downloaded, not only the modules a program imports.
	imports ImportPolicy
	sum     map[string]string // "module version" -> h1:...
	loaded  bool
	dirty   bool
	// omitDev leaves the root's devDependencies out of the graph (builds and
	// runs, `tsv install --production`).
	omitDev  bool
	vendor   string // <root>/vendor: first place a tree is looked for ("" skips it)
	global   string // ~/.tsv/vendor: second place ("" skips it)
	toHome   bool   // --global: save trees in global, not in vendor
	trees    map[node]string
	mans     map[node]*Manifest
	g        *graph
	progress *Progress // nil: silent
}

func newRemoteSet(root *Manifest, learn bool) *remoteSet {
	r := &remoteSet{root: root, learn: learn, trees: map[node]string{}, mans: map[node]*Manifest{}}
	r.global = globalVendor()
	r.progress = installProgress
	if root != nil {
		r.vendor = filepath.Join(root.sharedDir(), "vendor")
	}
	return r
}

func (r *remoteSet) sumPath() string { return filepath.Join(r.root.sharedDir(), "tsv.sum") }

// ensure reads tsv.sum once.
func (r *remoteSet) ensure() error {
	if r.loaded {
		return nil
	}
	r.loaded = true
	r.sum = map[string]string{}
	f, err := os.Open(r.sumPath())
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for line := 1; sc.Scan(); line++ {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 || len(fields) > 4 || !strings.HasPrefix(fields[2], "h1:") || len(fields) == 4 && !strings.HasPrefix(fields[3], "signer:") {
			return newError("tsv.sum", line, 1, "malformed line: expected \"<module> <version> h1:<hash> [signer:<key ids>]\"")
		}
		r.sum[fields[0]+" "+fields[1]] = strings.Join(fields[2:], " ")
	}
	return sc.Err()
}

// writeSum stores tsv.sum with one sorted line per module@version.
func (r *remoteSet) writeSum() error {
	keys := make([]string, 0, len(r.sum))
	for k := range r.sum {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + " " + r.sum[k] + "\n")
	}
	if b.Len() == 0 {
		if err := os.Remove(r.sumPath()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return os.WriteFile(r.sumPath(), []byte(b.String()), 0o644)
}

// local is the copy of n in vendor/ or in ~/.tsv/vendor, in that order, or "".
func (r *remoteSet) local(n node) string {
	for _, base := range []string{r.vendor, r.global} {
		if base == "" {
			continue
		}
		d := filepath.Join(base, filepath.FromSlash(n.mod)+"@"+n.ver)
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d
		}
	}
	return ""
}

// location is where the tree of n lives: a local copy when there is one, else
// the global cache.
func (r *remoteSet) location(n node) (string, error) {
	if d := r.local(n); d != "" {
		return d, nil
	}
	c, err := cacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(c, filepath.FromSlash(n.mod)+"@"+n.ver), nil
}

// tree returns the directory of n after checking it against tsv.sum. This is
// the only door to remote code, so every build verifies what it compiles.
func (r *remoteSet) tree(n node) (string, error) {
	if d, ok := r.trees[n]; ok {
		return d, nil
	}
	if err := r.ensure(); err != nil {
		return "", err
	}
	key := n.mod + " " + n.ver
	want, listed := r.sum[key]
	if !listed && !r.learn {
		return "", errorf("%s is not in tsv.sum; run `tsv add %s` or `tsv install` to record it", n, n)
	}
	dir, err := r.location(n)
	if err != nil {
		return "", err
	}
	src := "download"
	if d := r.local(n); d != "" {
		src = "global"
		if r.vendor != "" && strings.HasPrefix(d, r.vendor+string(filepath.Separator)) {
			src = "vendor"
		}
	} else if _, serr := os.Stat(dir); serr == nil {
		src = "cache"
	}
	r.progress.begin(n.String(), src)
	ok := false
	defer func() { r.progress.end(ok) }()
	onPct := r.progress.set
	if r.progress == nil {
		onPct = nil
	}
	if !listed && r.learn && r.local(n) == "" && !r.offline {
		// First pin: whatever the cache holds under this name is not evidence,
		// so the tree is downloaded afresh, hashed there, and only then put in
		// the cache's place.
		fresh := dir + ".pin-" + strconv.Itoa(os.Getpid())
		if err := os.RemoveAll(fresh); err != nil {
			return "", err
		}
		defer removeTree(fresh)
		if err := download(n.mod, n.ver, fresh, onPct); err != nil {
			return "", err
		}
		got, err := dirHash(n.mod, n.ver, fresh)
		if err != nil {
			return "", err
		}
		if err := replaceTree(fresh, dir); err != nil {
			return "", err
		}
		r.sum[key], r.dirty = got, true
		r.trees[n] = dir
		ok = true
		return dir, nil
	}
	if _, err := os.Stat(dir); err != nil {
		if r.offline {
			return "", errorf("%s is not in the cache; run `tsv install` (the language server never downloads)", n)
		}
		if err := download(n.mod, n.ver, dir, onPct); err != nil {
			return "", err
		}
	}
	got, err := dirHash(n.mod, n.ver, dir)
	if err != nil {
		return "", err
	}
	switch {
	case !listed:
		r.sum[key], r.dirty = got, true
	case got != want:
		return "", errorf("checksum mismatch for %s\n  expected: %s\n  actual:   %s\nthe files in %s differ from what tsv.sum recorded; if the tag moved, or the cache, vendor/ or ~/.tsv/vendor is stale or was edited, delete that copy and run `tsv install` again", n, want, got, dir)
	}
	r.trees[n] = dir
	ok = true
	return dir, nil
}

// removeTree deletes a downloaded tree, which is read-only.
func removeTree(dir string) {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(p, 0o755)
		}
		return nil
	})
	os.RemoveAll(dir)
}

// replaceTree puts the tree at src in place of dst: the old one is renamed
// away first, so dst is never a mix of two trees.
func replaceTree(src, dst string) error {
	old := ""
	if _, err := os.Lstat(dst); err == nil {
		old = dst + ".old-" + strconv.Itoa(os.Getpid())
		removeTree(old)
		if err := os.Rename(dst, old); err != nil {
			return err
		}
	}
	if err := os.Rename(src, dst); err != nil {
		if old != "" {
			os.Rename(old, dst)
		}
		return err
	}
	if old != "" {
		removeTree(old)
	}
	return nil
}

// manifest is the tsv.package.json of the tree of n, nil when it has none.
func (r *remoteSet) manifest(n node) (*Manifest, error) {
	if m, ok := r.mans[n]; ok {
		return m, nil
	}
	dir, err := r.tree(n)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, manifestFile)
	var m *Manifest
	if _, serr := os.Stat(path); serr == nil {
		if m, err = loadManifestWith(path, n.mod+"/"+manifestFile, false); err != nil {
			return nil, err
		}
		m.Dir = dir
	}
	r.mans[n] = m
	return m, nil
}

// graph builds the requirement graph and runs Minimal Version Selection once.
func (r *remoteSet) graph() (*graph, error) {
	if r.g != nil {
		return r.g, nil
	}
	g := &graph{edges: map[node][]node{}, selected: map[string]string{}, dev: map[node]bool{}}
	if r.root != nil {
		if err := r.walk(g); err != nil {
			return nil, err
		}
	}
	r.g = g
	return g, nil
}

// requirements are the dependencies of m, plus its devDependencies when dev
// (only the project's own are ever read; a dependency's are ignored).
func requirements(m *Manifest, dev bool) []node {
	if m == nil {
		return nil
	}
	return requirementsOf(m.TSV.Dependencies, m.TSV.DevDependencies, dev)
}

func requirementsOf(deps, devs Deps, dev bool) []node {
	var out []node
	for mod, ver := range deps {
		out = append(out, node{mod, ver})
	}
	if dev {
		for mod, ver := range devs {
			out = append(out, node{mod, ver})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].mod < out[j].mod })
	return out
}

func (r *remoteSet) walk(g *graph) error {
	seen := map[node]bool{}
	deps, devs, err := r.rootDeps()
	if err != nil {
		return err
	}
	queue := requirementsOf(deps, devs, !r.omitDev)
	for _, n := range queue {
		g.dev[n] = devs[n.mod] == n.ver && deps[n.mod] == ""
	}
	g.edges[node{}] = queue
	versions := map[string][]string{}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if seen[n] {
			continue
		}
		seen[n] = true
		if !r.imports.Allows(n.mod) {
			host, _, _ := strings.Cut(n.mod, "/")
			return errorf("the dependency %s is not allowed by the `import` permission; run with --allow-import=%s or list %q in permissions.import of tsv.package.json", n, host, host)
		}
		g.nodes = append(g.nodes, n)
		versions[n.mod] = append(versions[n.mod], n.ver)
		m, err := r.manifest(n)
		if err != nil {
			return err
		}
		g.edges[n] = requirements(m, false)
		queue = append(queue, g.edges[n]...)
	}
	for mod, vs := range versions {
		v, err := r.pick(mod, vs)
		if err != nil {
			return err
		}
		g.selected[mod] = v
	}
	return r.checkPeers(g)
}

// checkPeers requires the root's dependencies to satisfy every peer range
// declared by a selected package of the graph (the root's own are for its
// consumers and not checked here).
func (r *remoteSet) checkPeers(g *graph) error {
	type need struct {
		by, rng string
		opt     bool
	}
	needs := map[string][]need{}
	rootDeps, _, err := r.rootDeps()
	if err != nil {
		return err
	}
	for _, n := range g.nodes {
		m := r.mans[n]
		if m == nil || g.selected[n.mod] != n.ver {
			continue
		}
		for peer, rng := range m.Peers() {
			needs[peer] = append(needs[peer], need{n.String(), rng, m.TSV.PeerDependenciesMeta[peer].Optional})
		}
	}
	peers := make([]string, 0, len(needs))
	for p := range needs {
		peers = append(peers, p)
	}
	sort.Strings(peers)
	for _, peer := range peers {
		list := needs[peer]
		sort.Slice(list, func(i, j int) bool { return list[i].by < list[j].by })
		have, ok := rootDeps[peer]
		if ok {
			have = g.selected[peer]
		}
		allOptional := true
		var lines []string
		bad := false
		for _, nd := range list {
			allOptional = allOptional && nd.opt
			rg, err := ParseSemRange(nd.rng)
			if err != nil {
				return err
			}
			opt := ""
			if nd.opt {
				opt = " (optional)"
			}
			lines = append(lines, "  "+nd.by+" requires "+peer+" "+strconv.Quote(nd.rng)+opt)
			bad = bad || ok && !rg.Satisfies(have)
		}
		switch {
		case !ok && allOptional:
		case !ok:
			return errorf("peer dependency %s is missing: the project must list it in dependencies of tsv.package.json (run `tsv add %s@<version>`)\n%s", peer, peer, strings.Join(lines, "\n"))
		case bad:
			return errorf("peer dependency %s: the project has %s, which does not satisfy every range:\n%s", peer, have, strings.Join(lines, "\n"))
		}
	}
	return nil
}

// pick is the MVS choice among the versions required of mod: the highest
// semver tag. Commit hashes cannot be ordered, so two different versions with
// a hash among them are a conflict, unless the project's own manifest names
// the module, which settles it.
func (r *remoteSet) pick(mod string, vs []string) (string, error) {
	best, hashed := vs[0], false
	for _, v := range vs {
		hashed = hashed || !semverRe.MatchString(v)
		if v != best && semverRe.MatchString(v) && semverRe.MatchString(best) && cmpVersion(v, best) > 0 {
			best = v
		}
	}
	distinct := map[string]bool{}
	for _, v := range vs {
		distinct[v] = true
	}
	if !hashed || len(distinct) == 1 {
		return best, nil
	}
	deps, devs, _ := r.rootDeps()
	if v, ok := deps[mod]; ok {
		return v, nil
	}
	if v, ok := devs[mod]; ok && !r.omitDev {
		return v, nil
	}
	sort.Strings(vs)
	return "", errorf("conflicting versions of %s (%s): a commit hash cannot be compared with another version; pin one in tsv.package.json", mod, strings.Join(vs, ", "))
}

// selectedTree is the directory of the version of mod that MVS chose.
func (r *remoteSet) selectedTree(mod string) (string, string, error) {
	g, err := r.graph()
	if err != nil {
		return "", "", err
	}
	ver, ok := g.selected[mod]
	if !ok {
		return "", "", errorf("%s is not required by tsv.package.json", mod)
	}
	dir, err := r.tree(node{mod, ver})
	return dir, ver, err
}

// retain drops from tsv.sum every line that is not a node of the graph.
func (r *remoteSet) retain(g *graph) {
	keep := map[string]string{}
	for _, n := range g.nodes {
		k := n.mod + " " + n.ver
		keep[k] = r.sum[k]
	}
	r.sum, r.dirty = keep, true
}

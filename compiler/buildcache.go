package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
)

// The whole-program build cache (stage 54): the .tsvc a build produced is
// stored in `.tsv-cache/` next to the project manifest, with the list of
// everything the build read. An entry is used only when every one of those
// still holds (spec/decisions.md, "Stage 54").

const (
	// CacheDirName is the cache folder, next to tsv.package.json (or the entry).
	CacheDirName = ".tsv-cache"
	// DefaultCacheMax caps the size of a cache folder; the least recently
	// used entries go first.
	DefaultCacheMax = 256 << 20

	cacheSuffix = ".tsvb"
	cacheTmp    = ".tmp-"
	cacheMagic  = "TSVB\x01"
)

// ErrCacheUnsupported means the cache is off for this entry because of where
// it lives (the filesystem root, the shared temp directory, another user's
// directory), not because something is wrong with an existing cache.
var ErrCacheUnsupported = errors.New("no build cache here")

// BuildCache is the cache folder of one project.
type BuildCache struct {
	Dir string
	Max int64
}

// BuildCacheDir is where the cache of the program with this entry lives: next to
// the manifest that governs it, or in the entry's directory without one. It
// refuses a location a manifest would refuse, and an existing cache folder
// that is a symlink, writable by everyone or owned by someone else.
func BuildCacheDir(entry string) (string, error) {
	abs, err := filepath.Abs(entry)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(abs)
	proj, err := FindProject(dir)
	if err != nil {
		return "", err
	}
	if proj.Manifest != nil {
		dir = proj.Manifest.Dir
	}
	if why := untrusted(dir, dir); why != "" {
		return "", fmt.Errorf("%w: %s", ErrCacheUnsupported, why)
	}
	cache := filepath.Join(dir, CacheDirName)
	if st, err := os.Lstat(cache); err == nil {
		switch {
		case !st.IsDir():
			return "", fmt.Errorf("%s: refusing to use it: not a directory", cache)
		case st.Mode().Perm()&0o002 != 0:
			return "", fmt.Errorf("%s: refusing to use it: writable by everyone", cache)
		case !ownedByMe(st):
			return "", fmt.Errorf("%s: refusing to use it: not owned by the current user", cache)
		}
	}
	return cache, nil
}

// OpenBuildCache is the cache for the program whose entry is the file at path.
func OpenBuildCache(entry string) (*BuildCache, error) {
	dir, err := BuildCacheDir(entry)
	if err != nil {
		return nil, err
	}
	return &BuildCache{Dir: dir, Max: DefaultCacheMax}, nil
}

// CachedBuild is the result of BuildCache.Build. Program is nil on a hit:
// Image is the .tsvc as `tsv build` would write it, and the caller that runs
// it unmarshals and verifies it like any loaded image.
type CachedBuild struct {
	Program *vm.Program
	Image   []byte
	Hit     bool
}

// Build is BuildFile plus Marshal (after Release when release is set), served
// from the cache when nothing it depends on changed. Entries are stored only
// for builds that succeed; a failing store never fails the build.
func (c *BuildCache) Build(entry string, release bool, opts BuildOptions) (*CachedBuild, error) {
	abs, err := filepath.Abs(entry)
	if err != nil {
		return nil, err
	}
	t0 := time.Now()
	path := filepath.Join(c.Dir, c.key(abs, release, opts)+cacheSuffix)
	if image, ok := c.lookup(path, abs); ok {
		if opts.Timings != nil {
			opts.Timings.Cache, opts.Timings.Hit = time.Since(t0), true
		}
		return &CachedBuild{Image: image, Hit: true}, nil
	}
	rec := &recorder{files: map[string]string{}}
	p, mods, err := unitsOrWhole(c, abs, opts, rec)
	if err != nil {
		return nil, err
	}
	if release {
		p = p.Release()
	}
	t0 = time.Now()
	image, err := p.Marshal()
	if err != nil {
		return nil, err
	}
	if opts.Timings != nil {
		opts.Timings.Marshal = time.Since(t0)
	}
	if meta, ok := rec.meta(abs, mods); ok {
		c.store(path, meta, image)
	}
	return &CachedBuild{Program: p, Image: image}, nil
}

// unitsOrWhole is the build of a cache miss: from units when TSV_UNIT_CACHE=on
// and the program allows it, else (or when the unit build fails for any
// reason) the whole-program build, whose result and diagnostics are the
// stage 54 ones.
func unitsOrWhole(c *BuildCache, abs string, opts BuildOptions, rec *recorder) (*vm.Program, []*Module, error) {
	if UnitCacheOn() {
		st := &UnitStats{}
		p, mods, err := c.buildUnits(abs, opts, rec, st)
		if err == nil {
			if tm := opts.Timings; tm != nil {
				tm.Load, tm.Check, tm.Codegen, tm.Units = st.Load, st.Check, st.Codegen, st
			}
			return p, mods, nil
		}
		st.Fallback = err.Error()
		if opts.Timings != nil {
			opts.Timings.Units = st
		}
	}
	return buildFileWith(abs, rec.read, opts)
}

// BuildUncached is BuildFile for `--no-cache`: from units, without reading or
// writing the cache, when TSV_UNIT_CACHE=on allows it.
func BuildUncached(abs string, opts BuildOptions) (*vm.Program, error) {
	if !UnitCacheOn() {
		return BuildFile(abs, opts)
	}
	p, _, err := unitsOrWhole(nil, abs, opts, &recorder{files: map[string]string{}})
	return p, err
}

// --- the key ---

var (
	exeOnce sync.Once
	exeID   string
)

// binaryID tells one build of the toolchain from another: a cache entry from
// a different compiler is never used. The file's size and time stand in for
// its contents so a rebuilt binary of the same commit still differs.
func binaryID() string {
	exeOnce.Do(func() {
		var b strings.Builder
		fmt.Fprintf(&b, "%s %s/%s bytecode %d", runtime.Version(), runtime.GOOS, runtime.GOARCH, vm.Version)
		if info, ok := debug.ReadBuildInfo(); ok {
			for _, s := range info.Settings {
				if strings.HasPrefix(s.Key, "vcs.") {
					fmt.Fprintf(&b, " %s=%s", s.Key, s.Value)
				}
			}
		}
		if exe, err := os.Executable(); err == nil {
			if st, err := os.Stat(exe); err == nil {
				fmt.Fprintf(&b, " %s %d %d", exe, st.Size(), st.ModTime().UnixNano())
			}
		}
		exeID = b.String()
	})
	return exeID
}

// key names the entry: the toolchain, the entry file and every option that
// changes the output. What the build read is checked separately, on lookup.
func (c *BuildCache) key(abs string, release bool, o BuildOptions) string {
	h := sha256.New()
	hosts := []string(nil)
	restrict := false
	if o.Import != nil {
		restrict, hosts = o.Import.Restrict, append(hosts, o.Import.Hosts...)
		sort.Strings(hosts)
	}
	fmt.Fprintf(h, "tsv-build-cache 1\x00%s\x00%s\x00release=%v\x00restrict=%v\x00%q\x00offline=%v sig=%v dev=%v",
		binaryID(), abs, release, restrict, hosts, o.Offline, o.SkipSignatures, o.AllowDev)
	return hex.EncodeToString(h.Sum(nil))[:40]
}

// --- what a build read ---

// cacheDep is one thing a build depended on: K is "f" (a file with the hash
// H), "n" (a path that did not exist: the negative probes of extensionless
// resolution) or "d" (a directory).
type cacheDep struct {
	P string `json:"p"`
	K string `json:"k"`
	H string `json:"h,omitempty"`
}

type cacheMeta struct {
	Config   string     `json:"config"`   // the tsv.config.json that governed, "" for none
	Manifest string     `json:"manifest"` // the tsv.package.json that governed
	AutoOn   bool       `json:"autoOn"`
	Auto     []string   `json:"auto"` // the autoImport files, in order
	Deps     []cacheDep `json:"deps"`
}

func sum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// recorder is the read function of a build that remembers what it was asked.
type recorder struct {
	files map[string]string // path -> hash; "" for a path that does not exist
	bad   bool              // something unexplained went wrong: do not cache
}

func (r *recorder) read(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		r.files[path] = sum(data)
	case missing(err):
		r.files[path] = ""
	default:
		r.bad = true
	}
	return data, err
}

// probe records a file the loader reads by itself (manifest, config, tsv.sum).
func (r *recorder) probe(path string) {
	if _, done := r.files[path]; !done {
		r.read(path)
	}
}

// meta is what the finished build depended on; false when it must not be cached.
func (r *recorder) meta(abs string, mods []*Module) (*cacheMeta, bool) {
	dir := filepath.Dir(abs)
	m := &cacheMeta{}
	var err error
	if m.Config, err = findUp(dir, configFile); err != nil {
		return nil, false
	}
	if m.Manifest, err = findUp(dir, manifestFile); err != nil {
		return nil, false
	}
	if auto, on, err := AutoImportFiles(abs); err != nil {
		return nil, false
	} else {
		m.Auto, m.AutoOn = auto, on
	}
	vendors := map[string]bool{}
	roots := map[string]bool{}
	for _, mod := range mods {
		if mod.ctx != nil {
			roots[mod.ctx.root] = true
			if mod.ctx.remote == nil && mod.ctx.man != nil {
				vendors[filepath.Join(mod.ctx.man.Dir, "vendor")] = true
				r.probe(filepath.Join(mod.ctx.man.Dir, "tsv.sum"))
			}
		}
	}
	for root := range roots {
		r.probe(filepath.Join(root, manifestFile))
		r.probe(filepath.Join(root, configFile))
	}
	for _, p := range []string{m.Config, m.Manifest} {
		if p != "" {
			r.probe(p)
		}
	}
	if r.bad {
		return nil, false
	}
	for p, h := range r.files {
		if h == "" {
			m.Deps = append(m.Deps, cacheDep{P: p, K: "n"})
		} else {
			m.Deps = append(m.Deps, cacheDep{P: p, K: "f", H: h})
		}
	}
	for v := range vendors {
		if st, err := os.Stat(v); err == nil && st.IsDir() {
			m.Deps = append(m.Deps, cacheDep{P: v, K: "d"})
		} else {
			m.Deps = append(m.Deps, cacheDep{P: v, K: "n"})
		}
	}
	sort.Slice(m.Deps, func(i, j int) bool { return m.Deps[i].P < m.Deps[j].P })
	return m, true
}

// valid reports whether everything the entry depended on still holds.
func (m *cacheMeta) valid(abs string) bool {
	_, ok := m.changes(abs, nil)
	return ok
}

// changes is valid for a build that may have edited the files in isSrc: it
// lists them (those whose contents differ) and reports false when anything
// else changed.
func (m *cacheMeta) changes(abs string, isSrc map[string]bool) (changed []string, ok bool) {
	dir := filepath.Dir(abs)
	if cfg, err := findUp(dir, configFile); err != nil || cfg != m.Config {
		return nil, false
	}
	if man, err := findUp(dir, manifestFile); err != nil || man != m.Manifest {
		return nil, false
	}
	auto, on, err := AutoImportFiles(abs)
	if err != nil || on != m.AutoOn || len(auto) != len(m.Auto) {
		return nil, false
	}
	for i := range auto {
		if auto[i] != m.Auto[i] {
			return nil, false
		}
	}
	for _, d := range m.Deps {
		switch d.K {
		case "f":
			data, err := os.ReadFile(d.P)
			if err != nil {
				return nil, false
			}
			if sum(data) != d.H {
				if !isSrc[d.P] {
					return nil, false
				}
				changed = append(changed, d.P)
			}
		case "n":
			if _, err := os.Stat(d.P); !missing(err) {
				return nil, false
			}
		case "d":
			if st, err := os.Stat(d.P); err != nil || !st.IsDir() {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return changed, true
}

// --- the entry file: magic, meta length, meta (JSON), image, SHA-256 of all before ---

func (c *BuildCache) lookup(path, abs string) ([]byte, bool) {
	data, err := os.ReadFile(path)
	if err != nil || len(data) < len(cacheMagic)+4+sha256.Size {
		return nil, false
	}
	body, tail := data[:len(data)-sha256.Size], data[len(data)-sha256.Size:]
	if s := sha256.Sum256(body); !bytes.Equal(s[:], tail) || !bytes.HasPrefix(body, []byte(cacheMagic)) {
		return nil, false // corrupt: ignored, and rebuilt over it
	}
	body = body[len(cacheMagic):]
	n := int(binary.LittleEndian.Uint32(body))
	if n < 0 || 4+n > len(body) {
		return nil, false
	}
	var meta cacheMeta
	if json.Unmarshal(body[4:4+n], &meta) != nil || !meta.valid(abs) {
		return nil, false
	}
	now := time.Now()
	os.Chtimes(path, now, now) // least recently used goes first
	return body[4+n:], true
}

// store writes the entry atomically and trims the folder to its cap.
func (c *BuildCache) store(path string, meta *cacheMeta, image []byte) {
	js, err := json.Marshal(meta)
	if err != nil {
		return
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return
	}
	if checkCacheDir(c.Dir) != nil {
		return
	}
	var buf bytes.Buffer
	buf.WriteString(cacheMagic)
	binary.Write(&buf, binary.LittleEndian, uint32(len(js)))
	buf.Write(js)
	buf.Write(image)
	s := sha256.Sum256(buf.Bytes())
	buf.Write(s[:])
	tmp, err := os.CreateTemp(c.Dir, cacheTmp+"*")
	if err != nil {
		return
	}
	_, err = tmp.Write(buf.Bytes())
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return
	}
	c.trim(path)
}

// checkCacheDir re-checks an existing cache folder: not a symlink, not
// writable by everyone, owned by the current user.
func checkCacheDir(dir string) error {
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0o002 != 0 || !ownedByMe(st) {
		return fmt.Errorf("%s: refusing to use it: not a private directory of this user", dir)
	}
	return nil
}

// trim deletes the least recently used entries until the folder fits its cap;
// keep (the entry just written) stays.
func (c *BuildCache) trim(keep string) {
	type ent struct {
		path string
		size int64
		at   time.Time
	}
	var all []ent
	var total int64
	for _, sub := range []string{"", "units", "index"} {
		des, err := os.ReadDir(filepath.Join(c.Dir, sub))
		if err != nil {
			continue
		}
		for _, d := range des {
			if d.IsDir() || strings.HasPrefix(d.Name(), cacheTmp) || (sub == "" && !strings.HasSuffix(d.Name(), cacheSuffix)) {
				continue
			}
			if info, err := d.Info(); err == nil {
				all = append(all, ent{filepath.Join(c.Dir, sub, d.Name()), info.Size(), info.ModTime()})
				total += info.Size()
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
	for _, e := range all {
		if total <= c.Max {
			break
		}
		if e.path != keep && os.Remove(e.path) == nil {
			total -= e.size
		}
	}
}

// Clean removes every entry (and leftover temporary file) of the cache and
// the folder itself when that leaves it empty; it reports the entries removed
// and their bytes.
func (c *BuildCache) Clean() (n int, bytes int64, err error) {
	for _, sub := range []string{"", "units", "index"} {
		dir := filepath.Join(c.Dir, sub)
		des, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return n, bytes, err
		}
		for _, d := range des {
			if d.IsDir() || (!strings.HasSuffix(d.Name(), cacheSuffix) && !strings.HasPrefix(d.Name(), cacheTmp) && sub == "") ||
				(sub != "" && !strings.HasSuffix(d.Name(), ".unit") && !strings.HasSuffix(d.Name(), ".json") && !strings.HasPrefix(d.Name(), cacheTmp)) {
				continue
			}
			if info, err := d.Info(); err == nil {
				bytes += info.Size()
			}
			if err := os.Remove(filepath.Join(dir, d.Name())); err != nil {
				return n, bytes, err
			}
			n++
		}
		if sub != "" {
			os.Remove(dir)
		}
	}
	os.Remove(c.Dir) // only succeeds when empty
	return n, bytes, nil
}

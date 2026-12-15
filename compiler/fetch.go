package compiler

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Remote packages (stage 17): module paths, versions, the git download, the
// global cache and the h1: tree hash. See spec/types.md section 13.

var (
	semverRe = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	hashRe   = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	segRe    = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
)

// knownHosts need no configuration: their modules are host/owner/repo.
var knownHosts = []string{"github.com", "gitlab.com", "codeberg.org"}

func validVersion(v string) bool { return semverRe.MatchString(v) || hashRe.MatchString(v) }

// validModule checks a module path: a host with a dot, then at least an owner
// and a repository; exactly those three on the known hosts.
func validModule(mod string) error {
	segs := strings.Split(mod, "/")
	ok := len(segs) >= 3 && strings.Contains(segs[0], ".")
	for _, s := range segs {
		ok = ok && s != "." && s != ".." && segRe.MatchString(s)
	}
	if !ok {
		return errorf("%q is not a module path; expected host/owner/repo, as in github.com/user/repo", mod)
	}
	if contains(knownHosts, segs[0]) && len(segs) != 3 {
		return errorf("%q is not a module path: on %s a module is host/owner/repo", mod, segs[0])
	}
	return nil
}

// moduleGuess is the module an import path of an unlisted package most
// likely belongs to: its first three segments.
func moduleGuess(spec string) string {
	segs := strings.Split(spec, "/")
	return strings.Join(segs[:min(3, len(segs))], "/")
}

// remoteLike reports whether an import specifier looks like host/owner/repo/...
func remoteLike(spec string) bool {
	host, rest, ok := strings.Cut(spec, "/")
	return ok && rest != "" && strings.Contains(host, ".") && !strings.HasSuffix(host, ".tsv")
}

// cmpVersion orders two semver tags (commit hashes are never compared).
// ponytail: pre-release identifiers compare as plain strings, not field by
// field as semver.org says; exact for the common v1.2.3-rc.1 style, upgrade
// when two pre-releases like -rc.2 and -rc.10 must be told apart.
func cmpVersion(a, b string) int {
	x, y := semverRe.FindStringSubmatch(a), semverRe.FindStringSubmatch(b)
	for i := 1; i <= 3; i++ {
		p, _ := strconv.Atoi(x[i])
		q, _ := strconv.Atoi(y[i])
		if p != q {
			return p - q
		}
	}
	switch {
	case x[4] == y[4]:
		return 0
	case x[4] == "":
		return 1
	case y[4] == "":
		return -1
	}
	return strings.Compare(x[4], y[4])
}

// cacheRoot is the global cache of downloaded packages.
func cacheRoot() (string, error) {
	if d := os.Getenv("TSV_CACHE"); d != "" {
		return d, nil
	}
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
		return filepath.Join(d, "tsv", "pkg"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".cache", "tsv", "pkg"), nil
}

// CacheDir is the global package cache, which `tsv test` never searches.
func CacheDir() (string, error) { return cacheRoot() }

// gitURL is where a module is cloned from. TSV_GIT_REWRITE=prefix=replacement
// maps a module prefix to another location (a local directory in the tests);
// it is a testing hook, not a user feature.
func gitURL(mod string) string {
	if rw := os.Getenv("TSV_GIT_REWRITE"); rw != "" {
		if prefix, repl, ok := strings.Cut(rw, "="); ok && strings.HasPrefix(mod, prefix) {
			return repl + strings.TrimPrefix(mod, prefix)
		}
	}
	return "https://" + mod + ".git"
}

func git(dir string, args ...string) (string, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return "", errorf("git is required to fetch remote packages, and it was not found in PATH")
	}
	// ponytail: pinned so the tree, and so its tsv.sum hash, does not depend on the user's git config.
	pin := []string{"-c", "core.autocrlf=false", "-c", "core.eol=lf", "-c", "core.attributesFile=/dev/null", "-c", "core.fsmonitor=false"}
	cmd := exec.Command("git", append(pin, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// download clones mod at ver into dest: a plain tree, with no .git and no
// symbolic links, read-only.
func download(mod, ver, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp) // a no-op once the tree was renamed into place
	ref := ver
	if semverRe.MatchString(ver) {
		ref = "refs/tags/" + ver
	}
	if _, err := git("", "clone", "--quiet", "--", gitURL(mod), tmp); err != nil {
		return errorf("cannot download %s@%s: %v", mod, ver, err)
	}
	if ref == ver { // a commit hash: a branch or tag named like it must not win
		full, err := git(tmp, "rev-parse", "--verify", "--quiet", ver+"^{commit}")
		if err != nil || !strings.HasPrefix(strings.TrimSpace(full), ver) {
			return errorf("cannot download %s@%s: version not found: %s is not a commit hash", mod, ver, ver)
		}
		ref = strings.TrimSpace(full)
	}
	if _, err := git(tmp, "-c", "advice.detachedHead=false", "checkout", "--quiet", ref); err != nil {
		return errorf("cannot download %s@%s: version not found: %v", mod, ver, err)
	}
	if err := os.RemoveAll(filepath.Join(tmp, ".git")); err != nil {
		return err
	}
	var dirs []string
	err = filepath.WalkDir(tmp, func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.ContainsAny(d.Name(), "\n\r") {
			// Refused before the tree reaches the cache: dirHash would refuse it
			// too, but a read-only copy left behind would have to be removed by
			// hand.
			rel, _ := filepath.Rel(tmp, p)
			return errorf("%s@%s contains a file name with a line break: %q", mod, ver, rel)
		}
		switch {
		case err != nil:
			return err
		case d.IsDir():
			dirs = append(dirs, p)
		case !d.Type().IsRegular():
			return os.Remove(p)
		default:
			return os.Chmod(p, 0o444)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- { // children first, so the parent can still be changed
		if err := os.Chmod(dirs[i], 0o555); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		if _, serr := os.Stat(dest); serr == nil {
			return nil // another process finished the same download
		}
		return err
	}
	return nil
}

// dirHash is the h1: hash of the tree under dir, as Go computes its dirhash:
// the SHA-256 of the sorted lines "<sha256 of the file>  <mod>@<ver>/<path>".
func dirHash(mod, ver, dir string) (string, error) {
	var names []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir():
			return nil
		case !d.Type().IsRegular():
			return errorf("%s@%s contains %s, which is not a regular file", mod, ver, p)
		}
		rel, _ := filepath.Rel(dir, p)
		if strings.ContainsAny(rel, "\n\r") { // would forge lines of the hashed manifest, as Go's dirhash also refuses
			return errorf("%s@%s contains a file name with a line break: %q", mod, ver, rel)
		}
		names = append(names, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(names)
	total := sha256.New()
	for _, n := range names {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(n)))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(total, "%x  %s@%s/%s\n", sha256.Sum256(data), mod, ver, n)
	}
	return "h1:" + base64.StdEncoding.EncodeToString(total.Sum(nil)), nil
}

// latestVersion is the highest semver tag of the module's repository.
func latestVersion(mod string) (string, error) {
	out, err := git("", "ls-remote", "--tags", "--refs", gitURL(mod))
	if err != nil {
		return "", errorf("cannot list the versions of %s: %v", mod, err)
	}
	best := ""
	for _, line := range strings.Split(out, "\n") {
		_, ref, _ := strings.Cut(line, "\trefs/tags/")
		if semverRe.MatchString(ref) && (best == "" || cmpVersion(ref, best) > 0) {
			best = ref
		}
	}
	if best == "" {
		return "", errorf("%s has no semver tag; pin one explicitly with tsv get %s@<version>", mod, mod)
	}
	return best, nil
}

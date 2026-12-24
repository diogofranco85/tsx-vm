package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Remote packages (stage 17): module paths, versions, the git download, the
// global cache and the h1: tree hash. See spec/types.md section 13.

var (
	semverRe = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	hashRe   = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	segRe    = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
	tldRe    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)
)

// knownHosts need no configuration: their modules are host/owner/repo.
var knownHosts = []string{"github.com", "gitlab.com", "codeberg.org", "ghcr.io"}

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
	// The host is a name, never an address: an IP literal (in any spelling the
	// system resolver accepts) or localhost would point a download at the
	// machine or its network.
	labels := strings.Split(segs[0], ".")
	local := false
	for _, l := range labels {
		local = local || strings.EqualFold(l, "localhost")
	}
	if tld := labels[len(labels)-1]; !tldRe.MatchString(tld) || local || net.ParseIP(segs[0]) != nil {
		return errorf("%q is not a module path: the host %q must be a domain name, not an address or localhost", mod, segs[0])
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

// cmpVersion orders two semver tags (commit hashes are never compared) by
// semver.org's precedence: a pre-release is lower than its release, and its
// dot-separated identifiers compare numerically when both are numbers, as text
// otherwise, a number being lower than text and a shorter list lower than a
// longer one with the same start (v1.0.0-rc.2 < v1.0.0-rc.10).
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
	xs, ys := strings.Split(x[4][1:], "."), strings.Split(y[4][1:], ".")
	for i := 0; i < len(xs) && i < len(ys); i++ {
		if c := cmpIdent(xs[i], ys[i]); c != 0 {
			return c
		}
	}
	return len(xs) - len(ys)
}

func cmpIdent(a, b string) int {
	an, bn := isDigits(a), isDigits(b)
	switch {
	case an && bn:
		a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0") // longer number is larger
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	case an:
		return -1
	case bn:
		return 1
	}
	return strings.Compare(a, b)
}

func isDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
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

// globalVendor is ~/.tsv/vendor (TSV_HOME overrides ~/.tsv): the copies
// `tsv add --global` leaves for every project; "" when there is no home.
func globalVendor() string {
	if h := tsvHome(); h != "" {
		return filepath.Join(h, "vendor")
	}
	return ""
}

// tsvHome is ~/.tsv (TSV_HOME overrides it); "" when there is no home.
func tsvHome() string {
	if d := os.Getenv("TSV_HOME"); d != "" {
		return d
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".tsv")
	}
	return ""
}

// CacheDir is the global package cache, which `tsv test` never searches.
func CacheDir() (string, error) { return cacheRoot() }

// gitRewrite is "prefix=replacement": it maps a module prefix to another
// location (a local directory). Only the tests set it; it is not read from the
// environment, so a hostile environment cannot redirect a download.
var gitRewrite string

// gitURL is where a module is cloned from.
func gitURL(mod string) string {
	if rw := gitRewrite; rw != "" {
		if prefix, repl, ok := strings.Cut(rw, "="); ok && strings.HasPrefix(mod, prefix) {
			return repl + strings.TrimPrefix(mod, prefix)
		}
	}
	return "https://" + mod + ".git"
}

func git(dir string, args ...string) (string, error) { return gitRun(dir, nil, args...) }

// gitRun is git; with onPct, "Receiving objects: NN%" lines of git's stderr
// (run it with --progress) are reported as they stream in.
func gitRun(dir string, onPct func(float64), args ...string) (string, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return "", errorf("git is required to fetch remote packages, and it was not found in PATH")
	}
	// ponytail: pinned so the tree, and so its tsv.sum hash, does not depend on the user's git config.
	pin := []string{"-c", "core.autocrlf=false", "-c", "core.eol=lf", "-c", "core.attributesFile=/dev/null", "-c", "core.fsmonitor=false"}
	cmd := exec.Command("git", append(pin, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out []byte
	var err error
	if onPct == nil {
		out, err = cmd.CombinedOutput()
	} else {
		out, err = runGitProgress(cmd, onPct)
	}
	if err != nil {
		return "", errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

var receivingRe = regexp.MustCompile(`Receiving objects:\s+(\d+)%`)

// runGitProgress runs cmd with stdout and stderr in one pipe, split at \r and
// \n, and keeps all of it for the error message.
func runGitProgress(cmd *exec.Cmd, onPct func(float64)) ([]byte, error) {
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		pr.Close()
		pw.Close()
		return nil, err
	}
	pw.Close()
	var all bytes.Buffer
	var line []byte
	buf := make([]byte, 4096)
	for {
		n, rerr := pr.Read(buf)
		all.Write(buf[:n])
		for _, c := range buf[:n] {
			if c != '\r' && c != '\n' {
				line = append(line, c)
				continue
			}
			if m := receivingRe.FindSubmatch(line); m != nil {
				v, _ := strconv.Atoi(string(m[1]))
				onPct(float64(v) / 100)
			}
			line = line[:0]
		}
		if rerr != nil {
			break
		}
	}
	pr.Close()
	return all.Bytes(), cmd.Wait()
}

// download clones mod at ver into dest: a plain tree, with no .git and no
// symbolic links, read-only.
func download(mod, ver, dest string, onPct func(float64)) error {
	if ociHost(mod) {
		return ociDownload(mod, ver, dest, onPct)
	}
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
	flag := "--quiet"
	if onPct != nil {
		flag = "--progress"
	}
	if _, err := gitRun("", onPct, "clone", flag, "--", gitURL(mod), tmp); err != nil {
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
// When the tree ships signed libraries it is followed by " signer:<ids>", the
// sorted key ids, so a change of signer shows in the tsv.sum diff.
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
	var signers []string
	for _, n := range names {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(n)))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(total, "%x  %s@%s/%s\n", sha256.Sum256(data), mod, ver, n)
		if strings.HasSuffix(n, LibSuffix) {
			// A malformed library is refused when it is imported; here it just has no signer.
			if lib, err := vm.UnmarshalLibrary(data); err == nil && lib.KeyID != "" && !slices.Contains(signers, lib.KeyID) {
				signers = append(signers, lib.KeyID)
			}
		}
	}
	h := "h1:" + base64.StdEncoding.EncodeToString(total.Sum(nil))
	if len(signers) > 0 {
		sort.Strings(signers)
		h += " signer:" + strings.Join(signers, ",")
	}
	return h, nil
}

// latestVersion is the highest semver tag of the module's repository.
func latestVersion(mod string) (string, error) {
	if ociHost(mod) {
		return ociLatest(mod)
	}
	out, err := git("", "ls-remote", "--tags", "--refs", "--", gitURL(mod))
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
		return "", errorf("%s has no semver tag; pin one explicitly with tsv add %s@<version>", mod, mod)
	}
	return best, nil
}

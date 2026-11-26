package vm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Host services (stage 13): the wall clock, the process and the permission
// gate every I/O native passes through. The VM never reaches for the real
// environment directly; a Host is given to it, so tests inject a clock and an
// environment and run without depending on either.

// Permissions are the grants of a run: what fs and process.env may touch.
// A zero value denies everything, which is the default (spec/decisions.md,
// stage 13). A grant is a set of scopes; All grants everything.
type Permissions struct {
	// Read and Write are path prefixes; Env holds variable names. A nil
	// slice denies; a slice holding "" grants the whole class.
	Read, Write, Env []string
	All              bool
}

// AllowAll grants everything, as --allow-all does.
func AllowAll() Permissions { return Permissions{All: true} }

// Host is what a program may ask of the machine it runs on.
type Host struct {
	Perms Permissions
	// Args is process.argv: the program and its arguments.
	Args []string
	// Env looks a variable up; nil means the process environment.
	Env func(name string) (string, bool)
	// Cwd is the working directory; empty means os.Getwd.
	Cwd string
	// Now is the wall clock in milliseconds since the epoch; nil is the
	// system clock. Date.now and new Date() read it, so tests inject one.
	Now func() float64
	// Exit stops the program with a code; nil exits the process.
	Exit func(code int)
	// EnvDefaults are the variables `--env-file` defines: they apply only
	// where the environment itself defines nothing, so the process
	// environment wins over files (spec/decisions.md, stage 16).
	EnvDefaults map[string]string
	// Watch is told when a signal gains its first handler (on) or loses its
	// last; nil subscribes to the real OS signal. Tests set it to a no-op so
	// no OS handler is installed.
	Watch func(signal string, on bool)
	// envSet holds what the program wrote with process.env.set and delete
	// (a nil value): the real environment of the process is never changed.
	envSet map[string]*string
}

// ExitError is how process.exit unwinds the interpreter: Run returns it, and
// the CLI turns it into the exit code, after flushing the output.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit %d", e.Code) }

// PermissionDenied is the Error class a denied operation throws. It extends
// Error (stdlib/modules/fs.tsv declares it), so `catch (e)` sees it as one.
const PermissionDenied = "PermissionDenied"

// denied builds the error of a refused operation, naming the permission and
// the exact flag that grants it.
func denied(kind, what, flag string) error {
	return &kindError{kind: PermissionDenied, plain: true, msg: fmt.Sprintf("%s access to %s denied; run with %s", kind, what, flag)}
}

func (h *Host) cwd() string {
	if h.Cwd != "" {
		return h.Cwd
	}
	d, err := os.Getwd()
	if err != nil {
		return "/"
	}
	return d
}

// resolvePath is the absolute, cleaned form of a path as the program means
// it: relative paths are relative to the working directory.
func (h *Host) resolvePath(p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(h.cwd(), p)
	}
	return filepath.Clean(p)
}

// maxLinkHops bounds how many symlinks realPath follows, like the kernel's
// ELOOP limit; a longer chain is treated as escaping the grant.
const maxLinkHops = 40

// realPath is where abs really leads, so a link inside a granted directory
// cannot reach outside it. It walks the path one component at a time and
// follows every symlink with Readlink, including a dangling one: a write
// through a link to a file that does not exist yet creates that file at the
// link's target, so the target is what must be inside the grant. Components
// that do not exist yet are kept as written. It returns "" when the chain of
// links is too long, which no grant covers.
//
// ponytail: the check and the later open are separate system calls, so a link
// swapped in between by another process is not caught; the program itself
// cannot create links. Opening the resolved path, or openat with O_NOFOLLOW,
// closes that window if outside processes enter the threat model.
func realPath(abs string) string {
	todo := strings.Split(strings.TrimPrefix(filepath.Clean(abs), string(filepath.Separator)), string(filepath.Separator))
	cur := string(filepath.Separator)
	for hops := 0; len(todo) > 0; {
		part := todo[0]
		todo = todo[1:]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		fi, err := os.Lstat(next)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		if hops++; hops > maxLinkHops {
			return ""
		}
		target, err := os.Readlink(next)
		if err != nil {
			return ""
		}
		if filepath.IsAbs(target) {
			cur = string(filepath.Separator)
			target = strings.TrimPrefix(target, string(filepath.Separator))
		}
		todo = append(strings.Split(target, string(filepath.Separator)), todo...)
	}
	return cur
}

// within reports whether abs is the scope path or inside it.
func within(abs, scope string) bool {
	return abs == scope || strings.HasPrefix(abs, strings.TrimRight(scope, string(filepath.Separator))+string(filepath.Separator))
}

// CheckPath is the one gate every file-system native passes through: it
// allows the operation when the grant covers the path after resolving it, and
// otherwise returns the PermissionDenied error that names the flag to use.
// Stage 26 extends this function with profiles, not its callers.
func (h *Host) CheckPath(write bool, path string) error {
	grants, kind, flag := h.Perms.Read, "read", "--allow-read"
	if write {
		grants, kind, flag = h.Perms.Write, "write", "--allow-write"
	}
	if h.Perms.All {
		return nil
	}
	abs := realPath(h.resolvePath(path))
	for _, g := range grants {
		if g == "" {
			return nil
		}
		if scope := realPath(h.resolvePath(g)); abs != "" && scope != "" && within(abs, scope) {
			return nil
		}
	}
	return denied(kind, fmt.Sprintf("%q", path), flag+"="+path)
}

// CheckEnv gates process.env: name is the variable read.
func (h *Host) CheckEnv(name string) error {
	if h.Perms.All {
		return nil
	}
	for _, g := range h.Perms.Env {
		if g == "" || g == name {
			return nil
		}
	}
	return denied("env", fmt.Sprintf("%q", name), "--allow-env="+name)
}

// lookupEnv reads a variable: what the program set, then the process
// environment, then the --env-file defaults.
func (h *Host) lookupEnv(name string) (string, bool) {
	if v, ok := h.envSet[name]; ok {
		if v == nil {
			return "", false
		}
		return *v, true
	}
	var v string
	var ok bool
	if h.Env != nil {
		v, ok = h.Env(name)
	} else {
		v, ok = os.LookupEnv(name)
	}
	if !ok {
		v, ok = h.EnvDefaults[name]
	}
	return v, ok
}

// writeEnv sets a variable for the program (nil deletes it).
func (h *Host) writeEnv(name string, v *string) {
	if h.envSet == nil {
		h.envSet = map[string]*string{}
	}
	h.envSet[name] = v
}

func (h *Host) now() float64 {
	if h.Now != nil {
		return h.Now()
	}
	return wallClock()
}

// ParsePermissionFlag reads one --allow-* flag: it returns the class, the
// scopes ("" when the flag has no value, which grants the whole class) and
// whether the argument was such a flag at all.
func ParsePermissionFlag(arg string) (class string, scopes []string, ok bool) {
	for _, c := range []string{"read", "write", "env"} {
		flag := "--allow-" + c
		if arg == flag {
			return c, []string{""}, true
		}
		if strings.HasPrefix(arg, flag+"=") {
			var out []string
			for _, s := range strings.Split(arg[len(flag)+1:], ",") {
				if s != "" {
					out = append(out, s)
				}
			}
			return c, out, true
		}
	}
	return "", nil, false
}

// Grant adds scopes to one class of the permissions.
func (p *Permissions) Grant(class string, scopes []string) {
	switch class {
	case "read":
		p.Read = append(p.Read, scopes...)
	case "write":
		p.Write = append(p.Write, scopes...)
	case "env":
		p.Env = append(p.Env, scopes...)
	}
}

// wallClock is the system time in milliseconds since the epoch.
func wallClock() float64 { return float64(time.Now().UnixNano()) / 1e6 }

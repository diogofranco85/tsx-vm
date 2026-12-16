package vm

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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
	// Net holds host[:port] scopes (stage 16b); see CheckNet.
	Net []string
	// Sys holds the names of the tsv:os functions granted (hostname,
	// networkInterfaces...); see CheckSys.
	Sys []string
	// Run holds the programs tsv:child_process may start, by name or absolute
	// path; see CheckRun.
	Run []string
	All bool
	// DenyWrite lists files the program may never write, whatever it was
	// granted (even All): the project's own manifest, config and tsv.sum, so
	// a program cannot widen the permissions of its next run.
	DenyWrite []string
}

// AllowAll grants everything, as --allow-all does.
func AllowAll() Permissions { return Permissions{All: true} }

// Host is what a program may ask of the machine it runs on.
type Host struct {
	Perms Permissions
	// Manifest names the tsv.package.json that governs the run, when there is
	// one; denials then also point at its "permissions" section.
	Manifest string
	// Args is process.argv: the program and its arguments.
	Args []string
	// Env looks a variable up; nil means the process environment. EnvKeys
	// lists the names Env knows, for process.env.keys(); nil lists none.
	Env     func(name string) (string, bool)
	EnvKeys func() []string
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
	// EnvExtra is the overlay of a cluster worker (fork(env)): the program sees
	// it in process.env (still behind --allow-env) and its child processes get
	// it by default. It is never put in the worker's real OS environment.
	EnvExtra map[string]string
	// Watch is told when a signal gains its first handler (on) or loses its
	// last; nil subscribes to the real OS signal. Tests set it to a no-op so
	// no OS handler is installed.
	Watch func(signal string, on bool)
	// Test is set by `tsv test`: the channel the test module reports on.
	Test *TestHost
	// Worker is set in a cluster worker process (ClusterWorkerMain): its id
	// and the channel to the primary. ClusterExe overrides the program
	// cluster.fork starts (tests); the default is this very executable.
	Worker     *WorkerLink
	ClusterExe string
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
func (h *Host) denied(kind, what, flag string) error {
	msg := fmt.Sprintf("%s access to %s denied; run with %s", kind, what, flag)
	if h.Manifest != "" {
		// Stage 26a: the manifest is the other way to grant it.
		msg += fmt.Sprintf(" or add it to permissions.%s in %s", kind, h.Manifest)
	}
	return &kindError{kind: PermissionDenied, plain: true, msg: msg}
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
	abs := realPath(h.resolvePath(path))
	if write {
		for _, d := range h.Perms.DenyWrite {
			if scope := realPath(h.resolvePath(d)); abs != "" && scope != "" && within(abs, scope) {
				return &kindError{kind: PermissionDenied, plain: true, msg: fmt.Sprintf("write access to %q denied: it is a protected project file", path)}
			}
		}
	}
	if h.Perms.All {
		return nil
	}
	for _, g := range grants {
		if g == "" {
			return nil
		}
		if scope := realPath(h.resolvePath(g)); abs != "" && scope != "" && within(abs, scope) {
			return nil
		}
	}
	return h.denied(kind, fmt.Sprintf("%q", path), flag+"="+path)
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
	return h.denied("env", fmt.Sprintf("%q", name), "--allow-env="+name)
}

// CheckSys is the gate of tsv:os: name is the function (the scope key of
// --allow-sys, as Node names it): `hostname`, `cpus`, `userInfo`...
func (h *Host) CheckSys(name string) error {
	if h.Perms.All {
		return nil
	}
	for _, g := range h.Perms.Sys {
		if g == "" || g == name {
			return nil
		}
	}
	return h.denied("sys", fmt.Sprintf("%q", name), "--allow-sys="+name)
}

// CheckRun is defined with the child-process natives (child.go): it is the
// gate of tsv:child_process, next to CheckPath, CheckEnv, CheckNet and CheckSys.

// lookupEnv reads a variable: what the program set, then the cluster overlay, then the process
// environment, then the --env-file defaults.
func (h *Host) lookupEnv(name string) (string, bool) {
	if v, ok := h.envSet[name]; ok {
		if v == nil {
			return "", false
		}
		return *v, true
	}
	if v, ok := h.EnvExtra[name]; ok {
		return v, true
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

// envNames lists the variables the program can see, sorted: the process
// environment, the --env-file defaults and what the program set, minus what it
// deleted. Only the names the env grant covers are listed, so a scoped grant
// reveals nothing about other variables.
func (h *Host) envNames() []string {
	seen := map[string]bool{}
	if h.Env != nil {
		if h.EnvKeys != nil {
			for _, k := range h.EnvKeys() {
				seen[k] = true
			}
		}
	} else {
		for _, kv := range os.Environ() {
			if k, _, ok := strings.Cut(kv, "="); ok && k != "" {
				seen[k] = true
			}
		}
	}
	for k := range h.EnvDefaults {
		seen[k] = true
	}
	for k := range h.EnvExtra {
		seen[k] = true
	}
	for k, v := range h.envSet {
		seen[k] = v != nil
	}
	var names []string
	for k, ok := range seen {
		if ok && h.CheckEnv(k) == nil {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	return names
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
	for _, c := range []string{"read", "write", "env", "net", "sys", "run"} {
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
	case "net":
		p.Net = append(p.Net, scopes...)
	case "sys":
		p.Sys = append(p.Sys, scopes...)
	case "run":
		p.Run = append(p.Run, scopes...)
	}
}

// wallClock is the system time in milliseconds since the epoch.
func wallClock() float64 { return float64(time.Now().UnixNano()) / 1e6 }

// --- network permission (stage 16b) ---

// netScope is one --allow-net grant: a host (a name or an IP) and an optional
// port. A zero value (any) is the bare flag, which grants every destination.
type netScope struct {
	any  bool
	host string
	ip   netip.Addr // valid when host is an IP literal
	port int        // -1: every port
}

// normHost lowercases a host and drops the brackets of an IPv6 literal and a
// trailing dot, so grants and destinations compare as written.
func normHost(h string) string {
	h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
	return strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
}

// ParseNetScope reads one --allow-net value: `host`, `host:port`, `[v6]` or
// `[v6]:port`. It is exported so the CLI can reject a malformed flag before
// the program runs.
func ParseNetScope(s string) (netScope, error) {
	if s == "" {
		return netScope{any: true, port: -1}, nil
	}
	host, port := s, -1
	if strings.HasPrefix(s, "[") {
		end := strings.Index(s, "]")
		if end < 0 {
			return netScope{}, fmt.Errorf("--allow-net: %q has an unclosed '['", s)
		}
		host = s[:end+1]
		if rest := s[end+1:]; rest != "" {
			if rest[0] != ':' {
				return netScope{}, fmt.Errorf("--allow-net: %q must be host, host:port, [v6] or [v6]:port", s)
			}
			p, ok := parsePort(rest[1:])
			if !ok {
				return netScope{}, fmt.Errorf("--allow-net: %q has an invalid port (use 0-65535)", s)
			}
			port = p
		}
	} else if i := strings.LastIndex(s, ":"); i >= 0 && strings.Count(s, ":") == 1 {
		p, ok := parsePort(s[i+1:])
		if !ok {
			return netScope{}, fmt.Errorf("--allow-net: %q has an invalid port (use 0-65535)", s)
		}
		host, port = s[:i], p
	}
	host = normHost(host)
	if host == "" {
		return netScope{}, fmt.Errorf("--allow-net: %q names no host", s)
	}
	sc := netScope{host: host, port: port}
	if ip, err := netip.ParseAddr(host); err == nil {
		sc.ip = ip.Unmap()
	}
	return sc, nil
}

func parsePort(s string) (int, bool) {
	p, err := strconv.Atoi(s)
	return p, err == nil && p >= 0 && p <= 65535 && s == strconv.Itoa(p)
}

// ValidateNetScopes reports the first malformed --allow-net value.
func ValidateNetScopes(scopes []string) error {
	for _, s := range scopes {
		if _, err := ParseNetScope(s); err != nil {
			return err
		}
	}
	return nil
}

// netVerdict is how CheckNet answers.
type netVerdict int

const (
	netDenied netVerdict = iota
	netAllowed
	// netNeedsIP means the destination is a DNS name that no grant names, but
	// a grant names an IP: the caller resolves the name and every address it
	// connects to must pass CheckNetIP.
	netNeedsIP
)

// CheckNet is the one gate every network native passes through (stage 16b).
// It checks the destination host and port as written: a DNS name needs a
// grant naming that name, an IP literal needs a grant naming that IP, and a
// grant without a port covers every port. listen is true for a bind address.
// When the host is a name and only IP grants could allow it, it answers
// netNeedsIP (for a connection) so the resolved addresses are checked; a bind
// address is never resolved, so there it is a denial.
func (h *Host) CheckNet(listen bool, host string, port int) (netVerdict, error) {
	if h.Perms.All {
		return netAllowed, nil
	}
	host = normHost(host)
	ip, err := netip.ParseAddr(host)
	isIP := err == nil
	ip = ip.Unmap()
	ipGrant := false
	for _, g := range h.Perms.Net {
		sc, err := ParseNetScope(g)
		if err != nil || (sc.port >= 0 && sc.port != port) {
			continue
		}
		switch {
		case sc.any:
			return netAllowed, nil
		case isIP && sc.ip.IsValid() && sc.ip == ip:
			return netAllowed, nil
		case !isIP && !sc.ip.IsValid() && sc.host == host:
			return netAllowed, nil
		case !isIP && sc.ip.IsValid():
			ipGrant = true
		}
	}
	if ipGrant && !listen {
		return netNeedsIP, nil
	}
	return netDenied, h.netDenied(listen, host, port)
}

// CheckNetIP is the second stage for a name that CheckNet could only allow
// through an IP grant: it reports whether ip, one of the name's resolved
// addresses, is granted for the port.
func (h *Host) CheckNetIP(ip netip.Addr, port int) bool {
	if h.Perms.All {
		return true
	}
	ip = ip.Unmap()
	for _, g := range h.Perms.Net {
		sc, err := ParseNetScope(g)
		if err == nil && (sc.any || sc.ip == ip) && (sc.port < 0 || sc.port == port) {
			return true
		}
	}
	return false
}

// netDenied is the PermissionDenied error for host:port, naming the flag. A
// bind to port 0 asks for a port the OS picks, so the flag it suggests is the
// host alone: the chosen port could not be named in advance.
func (h *Host) netDenied(listen bool, host string, port int) error {
	dest := net.JoinHostPort(host, strconv.Itoa(port))
	what, flag := fmt.Sprintf("%q", dest), "--allow-net="+dest
	if listen {
		what += " (listen)"
		if port == 0 {
			flag = "--allow-net=" + host
		}
	}
	return h.denied("net", what, flag)
}

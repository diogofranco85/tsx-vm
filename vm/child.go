package vm

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Child processes (tsv:child_process, stdlib/modules/child_process.tsv). The
// async natives follow the rules of net.go: a native never blocks, goroutines
// touch no VM value and post a completion, and a running child is pending work
// (Child.wait and Child.read are pending promises), so the loop neither exits
// nor reports a deadlock while one runs. Every start passes Host.CheckRun, the
// single gate, before anything is created.
//
// ponytail: the program is looked up in the VM process's own PATH (never an
// overlay or the `env` option), not in the PATH of the
// `env` option, and the check and the exec are separate steps (a PATH changed
// in between is not seen). Children are not killed when the VM exits, as in Node.

// sigTable are Linux's signal numbers by name (the target, like os.constants).
var sigTable = map[string]int{"SIGHUP": 1, "SIGINT": 2, "SIGQUIT": 3, "SIGILL": 4, "SIGTRAP": 5,
	"SIGABRT": 6, "SIGBUS": 7, "SIGFPE": 8, "SIGKILL": 9, "SIGUSR1": 10, "SIGSEGV": 11, "SIGUSR2": 12,
	"SIGPIPE": 13, "SIGALRM": 14, "SIGTERM": 15, "SIGCHLD": 17, "SIGCONT": 18, "SIGSTOP": 19,
	"SIGTSTP": 20, "SIGTTIN": 21, "SIGTTOU": 22, "SIGURG": 23, "SIGXCPU": 24, "SIGXFSZ": 25,
	"SIGVTALRM": 26, "SIGPROF": 27, "SIGWINCH": 28, "SIGIO": 29, "SIGPWR": 30, "SIGSYS": 31}

func sigName(n int) string {
	for name, v := range sigTable {
		if v == n {
			return name
		}
	}
	return "SIG" + strconv.Itoa(n)
}

// --- the gate ---

// canonDir resolves the symlinks of the directory part only: /bin/echo and
// /usr/bin/echo are the same program on a merged-usr system, but the symlinks
// of busybox (ls, rm...) must stay different names.
func canonDir(p string) string {
	dir, base := filepath.Split(p)
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	return filepath.Join(dir, base)
}

// runTarget is the absolute path file stands for: a name with a slash is taken
// relative to dir (the child's cwd), a bare name is searched in PATH. "" when
// a bare name is not found.
func (h *Host) runTarget(file, dir string) string {
	if strings.Contains(file, "/") {
		if !filepath.IsAbs(file) {
			base := h.cwd()
			if dir != "" {
				base = h.resolvePath(dir)
			}
			file = filepath.Join(base, file)
		}
		return canonDir(filepath.Clean(file))
	}
	p, err := exec.LookPath(file)
	if err != nil {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = h.resolvePath(p)
	}
	return canonDir(p)
}

// CheckRun is the gate of tsv:child_process: file is the program as the
// program wrote it and dir the child's cwd option ("" for ours). A grant is a
// bare name (the program of that name in PATH) or a path. file matches a grant
// when both name the same bare name, or when file, as written and searched in
// PATH, is the same executable path as the grant (symlinks of the directory
// are resolved, the program's own symlink is not: busybox applets stay apart).
// With `shell: true` the program checked is the shell, so granting the shell
// grants everything it can run.
func (h *Host) CheckRun(file, dir string) error {
	if h.Perms.All {
		return nil
	}
	var target string
	for _, g := range h.Perms.Run {
		if g == "" || (g == file && !strings.Contains(g, "/")) {
			return nil
		}
		if target == "" {
			target = h.runTarget(file, dir)
		}
		if target != "" && target == h.runTarget(g, "") {
			return nil
		}
	}
	return h.denied("run", strconv.Quote(file), "--allow-run="+file)
}

// --- state ---

type childProc struct {
	cmd   *exec.Cmd
	stdin *os.File
	out   [3]*os.File // read ends of stdout (1) and stderr (2)
	fwd   sync.WaitGroup
	// done is closed once Wait returned; the result is final after that.
	done  chan struct{}
	state *os.ProcessState
}

type childState struct {
	next  int
	procs map[int]*childProc
	// syncOut holds the output of the last runSync, read at once by syncOut.
	syncOut [3][]byte
}

// spawnErr maps a start failure to Node's code and errno.
func spawnErr(err error) (string, int) {
	var en syscall.Errno
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return "ENOENT", int(syscall.ENOENT)
	case errors.Is(err, fs.ErrPermission):
		return "EACCES", int(syscall.EACCES)
	case errors.As(err, &en):
		for name, v := range errnoTable() {
			if v == float64(en) {
				return name, int(en)
			}
		}
	}
	return "EIO", int(syscall.EIO)
}

// stdioOf reads the three modes of a call.
func stdioOf(v Value) [3]string {
	a := asArr(v)
	var s [3]string
	for i := range s {
		s[i] = asStr(a.At(i))
	}
	return s
}

func strList(v Value) []string {
	a := asArr(v)
	out := make([]string, a.Len())
	for i := range out {
		out[i] = asStr(a.At(i))
	}
	return out
}

// command builds the Cmd: the program is resolved here, once, so what the gate
// checked is what runs.
func (m *Machine) command(file string, args []string, cwd string, hasEnv bool, env Value) (*exec.Cmd, error) {
	path := file
	if !strings.Contains(file, "/") {
		p, err := exec.LookPath(file)
		if err != nil {
			return nil, err
		}
		path = p
	} else if cwd != "" && !filepath.IsAbs(file) {
		path = filepath.Join(m.host.resolvePath(cwd), file)
	}
	cmd := &exec.Cmd{Path: path, Args: append([]string{file}, args...)}
	if cwd != "" {
		cmd.Dir = m.host.resolvePath(cwd)
	} else if m.host.Cwd != "" {
		cmd.Dir = m.host.Cwd
	}
	if hasEnv {
		cmd.Env = strList(env)
	} else {
		cmd.Env = os.Environ()
		for k, v := range m.host.EnvExtra { // a cluster worker's fork(env); the last entry wins
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	return cmd, nil
}

// rawFile is the *os.File behind a program stream when it is one (the usual
// case of `tsv run`): an inherited stream then is the real descriptor.
func rawFile(w io.Writer) *os.File {
	f, _ := w.(*os.File)
	return f
}

func (m *Machine) flushOut() { m.out.Flush() }

func init() {
	register(map[string]NativeFunc{
		// spawn(file, args, cwd, env, stdio) is [id, pid], or ["", code, errno]
		// when the program could not be started.
		"Child.spawn": func(m *Machine, a []Value) (Value, error) {
			file, args, cwd := asStr(a[0]), strList(a[1]), asStr(a[2])
			if err := m.host.CheckRun(file, cwd); err != nil {
				return Null, err
			}
			fail := func(err error) (Value, error) {
				code, no := spawnErr(err)
				return m.strsValue([]string{"", code, strconv.Itoa(no)}), nil
			}
			cmd, err := m.command(file, args, cwd, asBool(a[3]), a[4])
			if err != nil {
				return fail(err)
			}
			p := &childProc{cmd: cmd, done: make(chan struct{})}
			var closeAfter []*os.File
			modes := stdioOf(a[5])
			m.flushOut()
			for fd, mode := range modes {
				switch {
				case mode == "ignore":
				case mode == "inherit" && fd == 0:
					cmd.Stdin = os.Stdin
				case mode == "inherit" && rawFile(m.rawWriter(fd)) != nil:
					set(cmd, fd, rawFile(m.rawWriter(fd)))
				default: // pipe, or inherit into a writer that is not a file: the VM forwards it
					r, w, err := os.Pipe()
					if err != nil {
						return fail(err)
					}
					if fd == 0 {
						set(cmd, 0, r)
						p.stdin = w
						closeAfter = append(closeAfter, r)
					} else {
						set(cmd, fd, w)
						closeAfter = append(closeAfter, w)
						if mode == "pipe" {
							p.out[fd] = r
						} else {
							p.fwd.Add(1)
							m.pendingIO++
							go m.forward(r, fd, &p.fwd)
						}
					}
				}
			}
			err = cmd.Start()
			for _, f := range closeAfter {
				f.Close()
			}
			if err != nil {
				if p.stdin != nil {
					p.stdin.Close()
				}
				for _, f := range p.out {
					if f != nil {
						f.Close()
					}
				}
				p.fwd.Wait() // pipes of forwarders closed above: they end at once
				return fail(err)
			}
			if m.child.procs == nil {
				m.child.procs = map[int]*childProc{}
			}
			m.child.next++
			id := m.child.next
			m.child.procs[id] = p
			go func() {
				st, _ := cmd.Process.Wait()
				p.fwd.Wait()
				p.state = st
				close(p.done)
			}()
			return m.strsValue([]string{strconv.Itoa(id), strconv.Itoa(cmd.Process.Pid)}), nil
		},
		"Child.read": func(m *Machine, a []Value) (Value, error) {
			p := m.child.procs[int(asNum(a[0]))]
			fd := int(asNum(a[1]))
			if p == nil || p.out[fd] == nil {
				return Ref(m.resolved(m.bytesValue([]byte{}))), nil
			}
			pr, done := m.beginAsyncWith(false)
			f := p.out[fd]
			done.run(func() {
				buf := make([]byte, readChunk)
				n, _ := f.Read(buf) // any error is the end: the pipe closed or the handle was released
				done(func(m *Machine) (Value, error) {
					if err := m.fitsErr(bytesBase + n); err != nil {
						return Null, err
					}
					return m.bytesValue(buf[:n]), nil
				})
			})
			return Ref(pr), nil
		},
		// write resolves to "" or the errno name (EPIPE...).
		"Child.write": func(m *Machine, a []Value) (Value, error) {
			p := m.child.procs[int(asNum(a[0]))]
			pr, done := m.beginAsync()
			if p == nil || p.stdin == nil {
				done.run(func() { done("EPIPE", nil) })
				return Ref(pr), nil
			}
			data := append([]byte(nil), bytesOf(a[1]).B...)
			f := p.stdin
			done.run(func() {
				if _, err := f.Write(data); err != nil {
					code, _ := spawnErr(err)
					if errors.Is(err, syscall.EPIPE) {
						code = "EPIPE"
					}
					done(code, nil)
					return
				}
				done("", nil)
			})
			return Ref(pr), nil
		},
		// wait resolves to [exit code (-1 when killed by a signal), signal number (0 for none)].
		"Child.wait": func(m *Machine, a []Value) (Value, error) {
			p := m.child.procs[int(asNum(a[0]))]
			pr, done := m.beginAsync()
			if p == nil {
				done.run(func() { done([]float64{-1, 0}, nil) })
				return Ref(pr), nil
			}
			done.run(func() {
				<-p.done
				code, sig := waitInfo(p.state)
				done([]float64{float64(code), float64(sig)}, nil)
			})
			return Ref(pr), nil
		},
		// kill reports whether the signal was delivered (false: the process is gone).
		"Child.kill": func(m *Machine, a []Value) (Value, error) {
			p := m.child.procs[int(asNum(a[0]))]
			if p == nil {
				return Bool(false), nil
			}
			return Bool(p.cmd.Process.Signal(syscall.Signal(int(asNum(a[1])))) == nil), nil
		},
		"Child.sigNum": func(m *Machine, a []Value) (Value, error) {
			if n, ok := sigTable[asStr(a[0])]; ok {
				return Num(float64(n)), nil
			}
			return Num(-1), nil
		},
		"Child.sigName": func(m *Machine, a []Value) (Value, error) { return Str(sigName(int(asNum(a[0])))), nil },
		// runSync(file, args, cwd, hasEnv, env, stdio, input, hasInput, timeoutMs, killSignal, maxBuffer)
		// blocks the VM until the child ends. It is [code, errno, pid, status, signal]
		// as text: code is "" unless it failed (ENOENT, ETIMEDOUT, ENOBUFS...), status "" when killed.
		"Child.runSync": func(m *Machine, a []Value) (Value, error) {
			file, args, cwd := asStr(a[0]), strList(a[1]), asStr(a[2])
			if err := m.host.CheckRun(file, cwd); err != nil {
				return Null, err
			}
			res := m.runSync(file, args, cwd, asBool(a[3]), a[4], stdioOf(a[5]), a[6], asBool(a[7]), asNum(a[8]), int(asNum(a[9])), clampInt(asNum(a[10])))
			return m.strsValue(res), nil
		},
		"Child.syncOut": func(m *Machine, a []Value) (Value, error) {
			fd := int(asNum(a[0]))
			b := m.child.syncOut[fd]
			m.child.syncOut[fd] = nil
			return m.bytesValue(b), nil
		},
	}, true)
	register(map[string]NativeFunc{
		"Child.endStdin": func(m *Machine, a []Value) (Value, error) {
			if p := m.child.procs[int(asNum(a[0]))]; p != nil && p.stdin != nil {
				p.stdin.Close()
				p.stdin = nil
			}
			return Null, nil
		},
		"Child.release": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			if p := m.child.procs[id]; p != nil {
				if p.stdin != nil {
					p.stdin.Close()
				}
				for _, f := range p.out {
					if f != nil {
						f.Close()
					}
				}
				delete(m.child.procs, id)
			}
			return Null, nil
		},
	}, false)
}

func set(cmd *exec.Cmd, fd int, f *os.File) {
	switch fd {
	case 0:
		cmd.Stdin = f
	case 1:
		cmd.Stdout = f
	default:
		cmd.Stderr = f
	}
}

// rawWriter is where the program's stdout (1) or stderr (2) really go.
func (m *Machine) rawWriter(fd int) io.Writer {
	if fd == 1 {
		return m.rawOut
	}
	return m.errOut
}

// forward copies an inherited stream into the program's own output, on the
// scheduler's turn, so it keeps its order with what the program prints.
func (m *Machine) forward(r *os.File, fd int, wg *sync.WaitGroup) {
	defer r.Close()
	buf := make([]byte, readChunk)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			select {
			case m.completions <- func(m *Machine) {
				if fd == 1 {
					m.out.Write(chunk)
				} else {
					m.errOut.Write(chunk)
				}
			}:
			case <-m.quit:
				return
			}
		}
		if err != nil {
			break
		}
	}
	select {
	case m.completions <- func(m *Machine) { m.pendingIO-- }:
	case <-m.quit:
	}
	wg.Done()
}

// limitWriter keeps up to max bytes and fails the write that passes it.
type limitWriter struct {
	buf  bytes.Buffer
	max  int
	over bool
	kill func()
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); len(p) > room {
		if room > 0 {
			w.buf.Write(p[:room])
		}
		if !w.over {
			w.over = true
			w.kill()
		}
		return len(p), nil // keep draining, so the child is never blocked on a full pipe
	}
	return w.buf.Write(p)
}

func (m *Machine) runSync(file string, args []string, cwd string, hasEnv bool, env Value, modes [3]string, input Value, hasInput bool, timeoutMs float64, killSig, maxBuffer int) []string {
	fail := func(err error) []string {
		code, no := spawnErr(err)
		return []string{code, strconv.Itoa(no), "0", "", ""}
	}
	cmd, err := m.command(file, args, cwd, hasEnv, env)
	if err != nil {
		return fail(err)
	}
	m.flushOut()
	var outs [3]*limitWriter
	kill := func() { cmd.Process.Signal(syscall.Signal(killSig)) }
	for fd := 1; fd <= 2; fd++ {
		switch {
		case modes[fd] == "ignore":
		case modes[fd] == "inherit" && rawFile(m.rawWriter(fd)) != nil:
			set(cmd, fd, rawFile(m.rawWriter(fd)))
		default:
			outs[fd] = &limitWriter{max: maxBuffer, kill: kill}
			if fd == 1 {
				cmd.Stdout = outs[fd]
			} else {
				cmd.Stderr = outs[fd]
			}
		}
	}
	switch {
	case modes[0] == "inherit":
		cmd.Stdin = os.Stdin
	case modes[0] == "pipe" && hasInput:
		cmd.Stdin = bytes.NewReader(append([]byte(nil), bytesOf(input).B...))
	}
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	var timedOut bool
	var mu sync.Mutex
	if timeoutMs > 0 {
		t := time.AfterFunc(msDuration(timeoutMs), func() {
			mu.Lock()
			timedOut = true
			mu.Unlock()
			kill()
		})
		defer t.Stop()
	}
	cmd.Wait()
	st := cmd.ProcessState
	code, sig := waitInfo(st)
	res := []string{"", "0", strconv.Itoa(cmd.Process.Pid), strconv.Itoa(code), ""}
	if sig != 0 {
		res[3], res[4] = "", sigName(sig)
	}
	mu.Lock()
	to := timedOut
	mu.Unlock()
	for fd := 1; fd <= 2; fd++ {
		if outs[fd] == nil {
			continue
		}
		b := outs[fd].buf.Bytes()
		if modes[fd] == "inherit" || modes[fd] == "echo" { // captured, but meant for our own stream
			if fd == 1 {
				m.out.Write(b)
			} else {
				m.errOut.Write(b)
			}
			if modes[fd] == "inherit" {
				continue
			}
		}
		m.child.syncOut[fd] = append([]byte(nil), b...)
		if outs[fd].over && res[0] == "" {
			res[0], res[1] = "ENOBUFS", strconv.Itoa(int(syscall.ENOBUFS))
		}
	}
	if to && res[0] == "" {
		res[0], res[1] = "ETIMEDOUT", strconv.Itoa(int(syscall.ETIMEDOUT))
	}
	return res
}

// clampInt converts a number from the program to an int without the
// platform-defined result of int(NaN) or int(+-Inf): NaN is 0 and the rest is
// clamped to +-2^53.
func clampInt(f float64) int {
	const lim = 1 << 53
	switch {
	case f != f:
		return 0
	case f > lim:
		return lim
	case f < -lim:
		return -lim
	}
	return int(f)
}

// msDuration is ms milliseconds as a Duration, capped at 2^31-1 ms (about 24
// days, Node's timer limit) so the product never overflows int64.
func msDuration(ms float64) time.Duration {
	if ms > math.MaxInt32 {
		ms = math.MaxInt32
	}
	return time.Duration(ms * float64(time.Millisecond))
}

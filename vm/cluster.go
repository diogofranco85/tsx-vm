package vm

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Cluster (tsv:cluster, stdlib/modules/cluster.tsv). A worker is another
// process of the `tsv` binary that runs the SAME program image with EXACTLY
// the permissions of the primary. Both travel through the IPC channel itself
// (the first frame, kind 'B'), never through argv or the environment, so
// nothing the program passes to fork() can widen them. The channel is two
// pipes (the child's fd 3 reads, fd 4 writes) carrying newline-delimited
// frames: one kind byte, the payload, "\n" (payloads are JSON text or plain
// words, so they hold no raw newline). fork is not gated by --allow-run: it
// can only start the program that is already running, with what it already has.
//
// ponytail: a worker's stdout/stderr are inherited or ignored (no `silent`
// pipes). Add worker.process.stdout when a program needs it.

// maxFrame is the longest frame a channel accepts (the bootstrap carries the image).
const maxFrame = 256 << 20

// maxQueued caps the bytes an IPC writer holds for a peer that does not read
// (send reports false past it). A frame is always accepted into an empty queue.
const maxQueued = 64 << 20

// maxWorkers is the cap of concurrently live workers of one primary.
var maxWorkers = max(runtime.NumCPU()*4, 64)

// Frame kinds. Primary to worker: 'B' bootstrap, 'm' message, 'd' disconnect.
// Worker to primary: 'o' online, 'l' listening ("host\tport\ttype"), 'm', 'd'.
const (
	frameBoot       = 'B'
	frameMsg        = 'm'
	frameDisconnect = 'd'
	frameOnline     = 'o'
	frameListening  = 'l'
)

func writeFrame(w io.Writer, kind byte, payload string) error {
	if strings.ContainsRune(payload, '\n') {
		return errors.New("an IPC frame cannot hold a newline")
	}
	_, err := w.Write(append(append([]byte{kind}, payload...), '\n'))
	return err
}

// readFrame reads one frame; io.EOF is a clean end of the channel.
func readFrame(r *bufio.Reader) (byte, string, error) {
	var line []byte
	for {
		part, prefix, err := r.ReadLine()
		if err != nil {
			return 0, "", err
		}
		line = append(line, part...)
		if len(line) > maxFrame {
			return 0, "", errors.New("IPC frame too large")
		}
		if !prefix {
			break
		}
	}
	if len(line) == 0 {
		return 0, "", errors.New("empty IPC frame")
	}
	return line[0], string(line[1:]), nil
}

// ipcChan is one end of a channel. Sends are queued and written by a goroutine
// of their own, so the VM thread never blocks on a pipe.
type ipcChan struct {
	r      *bufio.Reader
	rf, wf *os.File
	mu     sync.Mutex
	cond   *sync.Cond
	q      [][]byte
	queued int // bytes in q plus the frame being written
	closed bool
	// done is closed once the writer ended: everything queued was written.
	done chan struct{}
}

func newIPC(rf, wf *os.File) *ipcChan {
	c := &ipcChan{r: bufio.NewReaderSize(rf, 64<<10), rf: rf, wf: wf, done: make(chan struct{})}
	c.cond = sync.NewCond(&c.mu)
	go c.writer()
	return c
}

func (c *ipcChan) writer() {
	defer close(c.done)
	for {
		c.mu.Lock()
		for len(c.q) == 0 && !c.closed {
			c.cond.Wait()
		}
		if len(c.q) == 0 { // closed and drained
			c.mu.Unlock()
			c.wf.Close()
			return
		}
		b := c.q[0]
		c.q = c.q[1:]
		c.mu.Unlock()
		_, err := c.wf.Write(b)
		c.mu.Lock()
		c.queued -= len(b)
		c.mu.Unlock()
		if err != nil {
			c.mu.Lock()
			c.closed, c.q = true, nil
			c.mu.Unlock()
			c.wf.Close()
			return
		}
	}
}

// send queues a frame; false when the channel is closed or the peer lags more
// than maxQueued bytes behind.
func (c *ipcChan) send(kind byte, payload string) bool {
	if strings.ContainsRune(payload, '\n') {
		return false
	}
	if len(payload) > maxFrame {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || (c.queued > 0 && c.queued+len(payload)+2 > maxQueued) {
		return false
	}
	c.queued += len(payload) + 2
	c.q = append(c.q, append(append([]byte{kind}, payload...), '\n'))
	c.cond.Signal()
	return true
}

func (c *ipcChan) recv() (byte, string, error) { return readFrame(c.r) }

func (c *ipcChan) closeWrite() {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
}

// close ends the channel: what is queued is written first, then the write end
// closes (the peer reads EOF); the read end closes at once, ending a recv.
func (c *ipcChan) close() {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
	c.rf.Close()
}

// WorkerLink is what a cluster worker's Host holds: its id and the channel to the primary.
type WorkerLink struct {
	ID  int
	ipc *ipcChan
}

// bootstrap is the first frame a worker reads: everything it runs with.
type bootstrap struct {
	ID          int               `json:"id"`
	Image       []byte            `json:"image"`
	Perms       Permissions       `json:"perms"`
	Manifest    string            `json:"manifest"`
	Args        []string          `json:"args"`
	Cwd         string            `json:"cwd"`
	EnvDefaults map[string]string `json:"envDefaults"`
	EnvExtra    map[string]string `json:"envExtra"`
	MemoryLimit int               `json:"memoryLimit"`
}

// envOverlay parses the "NAME=value" entries fork(env) gave. They never reach
// the worker's OS environment (that is the primary's own, unchanged: PATH,
// resolver and TLS variables of the process stay out of the program's hands);
// they are what the program sees in process.env and what its child processes
// get by default (Host.EnvExtra).
func envOverlay(extra []string) (map[string]string, error) {
	out := map[string]string{}
	for _, kv := range extra {
		name, v, ok := strings.Cut(kv, "=")
		if !ok || name == "" || strings.ContainsRune(kv, 0) {
			return nil, fmt.Errorf("cluster.fork: invalid environment entry %q", kv)
		}
		out[name] = v
	}
	return out, nil
}

// workerArgs is the worker's process.argv: settings.args (when given) replace
// the arguments after the program, never the program itself.
func workerArgs(argv, args []string) []string {
	if args == nil {
		return argv
	}
	return append(append([]string{}, argv[:min(1, len(argv))]...), args...)
}

type clusterWorker struct {
	ipc   *ipcChan
	cmd   *exec.Cmd
	done  chan struct{}
	state *os.ProcessState
}

// live is the number of workers whose process has not ended.
func (c *clusterState) live() int {
	n := 0
	for _, w := range c.workers {
		select {
		case <-w.done:
		default:
			n++
		}
	}
	return n
}

type clusterState struct {
	next    int
	workers map[int]*clusterWorker
	image   []byte
}

// ipcFor is the channel of worker id (0: the one to the primary, in a worker).
func (m *Machine) ipcFor(id int) *ipcChan {
	if id == 0 {
		if m.host.Worker != nil {
			return m.host.Worker.ipc
		}
		return nil
	}
	if w := m.cluster.workers[id]; w != nil {
		return w.ipc
	}
	return nil
}

// sharePorts is true in a worker and in a primary that forked: only then do
// listeners set SO_REUSEPORT (a program that merely imports tsv:cluster keeps
// exclusive ports). A primary must fork before it listens: a socket bound
// earlier has no SO_REUSEPORT and the workers cannot join it.
func (m *Machine) sharePorts() bool { return m.reusePort || m.host.Worker != nil }

// listenTCP is net.Listen; when sharePorts it sets SO_REUSEPORT, so every
// process of the cluster listens on the same port.
func (m *Machine) listenTCP(host string, port int) (net.Listener, error) {
	var lc net.ListenConfig
	if m.sharePorts() {
		lc.Control = reusePortControl
	}
	return lc.Listen(context.Background(), "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
}

// clusterListening tells the primary this worker listens on addr.
func (m *Machine) clusterListening(addr net.Addr) {
	if m.host.Worker == nil {
		return
	}
	host, port, _ := net.SplitHostPort(addr.String())
	typ := "4"
	if strings.Contains(host, ":") {
		typ = "6"
	}
	m.host.Worker.ipc.send(frameListening, strings.Trim(host, "[]")+"\t"+port+"\t"+typ)
}

func (m *Machine) clusterFork(envList, args []string, silent bool) ([]string, error) {
	if m.host.Worker != nil {
		return nil, plainError(KindError, "cluster.fork() is only available in the primary process")
	}
	if n := m.cluster.live(); n >= maxWorkers {
		return nil, plainError(KindError, "cluster.fork: %d workers are alive, the limit is %d", n, maxWorkers)
	}
	extra, err := envOverlay(envList)
	if err != nil {
		return nil, plainError(KindError, "%v", err)
	}
	exe := m.host.ClusterExe
	if exe == "" {
		if exe, err = os.Executable(); err != nil {
			return nil, plainError(KindError, "cluster.fork: %v", err)
		}
		if strings.HasSuffix(exe, ".test") {
			// A Go test binary knows no __cluster-worker: it would run the whole suite again.
			return nil, plainError(KindError, "cluster.fork: not available inside a test binary")
		}
		exe = selfExe(exe)
	}
	if m.cluster.image == nil {
		if m.cluster.image, err = m.prog.Marshal(); err != nil {
			return nil, plainError(KindError, "cluster.fork: %v", err)
		}
	}
	p2cR, p2cW, err := os.Pipe()
	if err != nil {
		return nil, plainError(KindError, "cluster.fork: %v", err)
	}
	c2pR, c2pW, err := os.Pipe()
	if err != nil {
		p2cR.Close()
		p2cW.Close()
		return nil, plainError(KindError, "cluster.fork: %v", err)
	}
	cmd := &exec.Cmd{Path: exe, Args: []string{exe, "__cluster-worker"}, ExtraFiles: []*os.File{p2cR, c2pW}, Dir: m.host.Cwd}
	var fwd []*os.File // read ends the VM copies into its own output
	closeAfter := []*os.File{p2cR, c2pW}
	m.flushOut()
	for fd := 1; fd <= 2 && !silent; fd++ {
		if f := rawFile(m.rawWriter(fd)); f != nil {
			set(cmd, fd, f)
			continue
		}
		r, w, perr := os.Pipe()
		if perr != nil {
			continue
		}
		set(cmd, fd, w)
		closeAfter = append(closeAfter, w)
		fwd = append(fwd, r)
		m.pendingIO++
		go m.forward(r, fd, new(sync.WaitGroup))
	}
	ipc := newIPC(c2pR, p2cW)
	hostArgs := workerArgs(m.host.Args, args)
	m.cluster.next++
	id := m.cluster.next
	boot, _ := json.Marshal(bootstrap{ID: id, Image: m.cluster.image, Perms: m.host.Perms, Manifest: m.host.Manifest,
		Args: hostArgs, Cwd: m.host.Cwd, EnvDefaults: m.host.EnvDefaults, EnvExtra: extra, MemoryLimit: m.heap.limit})
	if !ipc.send(frameBoot, string(boot)) {
		ipc.close()
		for _, f := range append(closeAfter, fwd...) {
			f.Close()
		}
		return nil, plainError(KindError, "cluster.fork: the program image and its bootstrap (%d bytes) are too large for the IPC channel", len(boot))
	}
	m.reusePort = true // from now on the primary's listeners are shared with the workers
	if err := cmd.Start(); err != nil {
		ipc.close()
		for _, f := range closeAfter {
			f.Close()
		}
		for _, f := range fwd {
			f.Close()
		}
		return nil, plainError(KindError, "cluster.fork: %v", err)
	}
	for _, f := range closeAfter {
		f.Close()
	}
	w := &clusterWorker{ipc: ipc, cmd: cmd, done: make(chan struct{})}
	if m.cluster.workers == nil {
		m.cluster.workers = map[int]*clusterWorker{}
	}
	m.cluster.workers[id] = w
	go func() {
		w.state, _ = cmd.Process.Wait()
		close(w.done)
	}()
	return []string{strconv.Itoa(id), strconv.Itoa(cmd.Process.Pid)}, nil
}

func init() {
	register(map[string]NativeFunc{
		// role is 0 in the primary and the worker's id in a worker.
		"Cluster.role": func(m *Machine, a []Value) (Value, error) {
			if m.host.Worker != nil {
				return Num(float64(m.host.Worker.ID)), nil
			}
			return Num(0), nil
		},
		// fork(env "NAME=value" entries, args, hasArgs, silent) is [id, pid].
		"Cluster.fork": func(m *Machine, a []Value) (Value, error) {
			var args []string
			if asBool(a[2]) {
				args = strList(a[1])
			}
			res, err := m.clusterFork(strList(a[0]), args, asBool(a[3]))
			if err != nil {
				return Null, err
			}
			return m.strsValue(res), nil
		},
		// recv resolves to [kind, payload] for the next frame, or [] at the end of the channel.
		"Cluster.recv": func(m *Machine, a []Value) (Value, error) {
			c := m.ipcFor(int(asNum(a[0])))
			if c == nil {
				return Ref(m.resolved(m.strsValue([]string{}))), nil
			}
			pr, done := m.beginAsync()
			done.run(func() {
				kind, payload, err := c.recv()
				if err != nil {
					done([]string{}, nil)
					return
				}
				done([]string{string(kind), payload}, nil)
			})
			return Ref(pr), nil
		},
		"Cluster.pid":     func(m *Machine, a []Value) (Value, error) { return Num(float64(os.Getpid())), nil },
		"Cluster.sigName": func(m *Machine, a []Value) (Value, error) { return Str(sigName(int(asNum(a[0])))), nil },
		"Cluster.send": func(m *Machine, a []Value) (Value, error) {
			c := m.ipcFor(int(asNum(a[0])))
			k := asStr(a[1])
			return Bool(c != nil && len(k) == 1 && c.send(k[0], asStr(a[2]))), nil
		},
		"Cluster.kill": func(m *Machine, a []Value) (Value, error) {
			w := m.cluster.workers[int(asNum(a[0]))]
			n, ok := sigTable[asStr(a[1])]
			if !ok {
				return Null, typeError("unknown signal %s", asStr(a[1]))
			}
			return Bool(w != nil && w.cmd.Process.Signal(syscall.Signal(n)) == nil), nil
		},
		// wait resolves to [exit code (-1 when a signal ended it), signal number (0: none)].
		// closeListeners closes every server and TCP listener of the program and
		// resolves once the servers finished their requests (a worker's graceful disconnect).
		"Cluster.closeListeners": func(m *Machine, a []Value) (Value, error) {
			for id, l := range m.net.lns {
				delete(m.net.lns, id)
				delete(m.net.held, id)
				for _, ad := range l.addrs {
					m.net.addAddr(ad, -1)
				}
				m.net.listening--
				l.closed = true
				l.ln.Close()
			}
			var servers []*httpServer
			for id, s := range m.net.servers {
				delete(m.net.servers, id)
				delete(m.net.held, id)
				m.net.listening--
				close(s.closing)
				servers = append(servers, s)
			}
			pr, done := m.beginAsyncWith(false)
			done.run(func() {
				for _, s := range servers {
					s.srv.Shutdown(context.Background())
					s.closeH3()
				}
				done(func(*Machine) (Value, error) { return Null, nil })
			})
			return Ref(pr), nil
		},
		"Cluster.wait": func(m *Machine, a []Value) (Value, error) {
			w := m.cluster.workers[int(asNum(a[0]))]
			pr, done := m.beginAsync()
			if w == nil {
				done.run(func() { done([]float64{-1, 0}, nil) })
				return Ref(pr), nil
			}
			done.run(func() {
				<-w.done
				code, sig := waitInfo(w.state)
				done([]float64{float64(code), float64(sig)}, nil)
			})
			return Ref(pr), nil
		},
	}, true)
	register(map[string]NativeFunc{
		"Cluster.close": func(m *Machine, a []Value) (Value, error) {
			if c := m.ipcFor(int(asNum(a[0]))); c != nil {
				c.close()
			}
			return Null, nil
		},
		// closeWrite ends only what this side sends (what is queued goes first).
		"Cluster.closeWrite": func(m *Machine, a []Value) (Value, error) {
			if c := m.ipcFor(int(asNum(a[0]))); c != nil {
				c.closeWrite()
			}
			return Null, nil
		},
		"Cluster.release": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			if w := m.cluster.workers[id]; w != nil {
				w.ipc.close()
				delete(m.cluster.workers, id)
			}
			return Null, nil
		},
	}, false)
}

// ClusterWorkerMain is the `tsv __cluster-worker` command: it reads the
// bootstrap from fd 3, runs the image it carries with the permissions it
// carries, and talks to the primary on fd 4. A caller that did not set up the
// two descriptors gets an error and runs nothing.
func ClusterWorkerMain(stdout, stderr io.Writer) error {
	prepareFD(3) // non-blocking, so closing the channel ends a read in progress
	// The channel must not leak into the program's child processes: they could
	// forge frames and would keep it open after the worker ended.
	closeOnExec(3)
	closeOnExec(4)
	c := newIPC(os.NewFile(3, "cluster-in"), os.NewFile(4, "cluster-out"))
	kind, payload, err := c.recv()
	if err != nil || kind != frameBoot {
		return errors.New("__cluster-worker is started by cluster.fork only (its bootstrap on fd 3 was not received)")
	}
	var b bootstrap
	dec := json.NewDecoder(strings.NewReader(payload))
	if err := dec.Decode(&b); err != nil {
		return fmt.Errorf("cluster worker: bad bootstrap: %w", err)
	}
	p, err := Unmarshal(b.Image)
	if err != nil {
		return fmt.Errorf("cluster worker: %w", err)
	}
	if err := Verify(p); err != nil { // an image is never trusted unproven
		return fmt.Errorf("cluster worker: %w", err)
	}
	host := &Host{Perms: b.Perms, Manifest: b.Manifest, Args: b.Args, Cwd: b.Cwd, EnvDefaults: b.EnvDefaults, EnvExtra: b.EnvExtra,
		Worker: &WorkerLink{ID: b.ID, ipc: c}}
	c.send(frameOnline, "")
	return RunWith(p, stdout, stderr, Options{Host: host, MemoryLimit: b.MemoryLimit})
}

// stopCluster ends every channel of the run when it shuts down: a worker's
// last messages are written first (bounded), then a primary's workers read
// the end of their channel and exit, as in Node.
func (m *Machine) stopCluster() {
	chans := []*ipcChan{}
	if m.host.Worker != nil {
		chans = append(chans, m.host.Worker.ipc)
	}
	for _, w := range m.cluster.workers {
		chans = append(chans, w.ipc)
	}
	for _, c := range chans {
		c.close()
	}
	deadline := time.After(2 * time.Second) // one deadline for all channels
	for _, c := range chans {
		select {
		case <-c.done:
		case <-deadline:
			return
		}
	}
}

package vm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestFrames(t *testing.T) {
	var b bytes.Buffer
	for _, f := range []struct {
		k byte
		p string
	}{{'m', `{"a":[1,"x\ny"]}`}, {'o', ""}, {'l', "127.0.0.1\t80\t4"}} {
		if err := writeFrame(&b, f.k, f.p); err != nil {
			t.Fatal(err)
		}
	}
	r := bufio.NewReader(&b)
	for _, want := range []string{`{"a":[1,"x\ny"]}`, "", "127.0.0.1\t80\t4"} {
		_, p, err := readFrame(r)
		if err != nil || p != want {
			t.Fatalf("got %q %v, want %q", p, err, want)
		}
	}
	if _, _, err := readFrame(r); err != io.EOF {
		t.Errorf("end: %v", err)
	}
	if err := writeFrame(&b, 'm', "two\nlines"); err == nil {
		t.Error("a payload with a raw newline must be refused")
	}
	// a frame longer than the reader's buffer still arrives whole
	big := strings.Repeat("x", 300<<10)
	writeFrame(&b, 'm', big)
	if _, p, err := readFrame(bufio.NewReaderSize(&b, 16)); err != nil || p != big {
		t.Errorf("long frame: %d %v", len(p), err)
	}
}

func TestIPCOrderAndCloseFlushes(t *testing.T) {
	r, w, _ := os.Pipe()
	c := newIPC(os.Stdin, w) // the read end of c is unused here
	for i := 0; i < 100; i++ {
		c.send('m', strings.Repeat("a", i))
	}
	c.closeWrite()
	br := bufio.NewReader(r)
	for i := 0; i < 100; i++ {
		_, p, err := readFrame(br)
		if err != nil || len(p) != i {
			t.Fatalf("frame %d: %d %v", i, len(p), err)
		}
	}
	if _, _, err := readFrame(br); err != io.EOF {
		t.Errorf("want EOF after the queue, got %v", err)
	}
	if c.send('m', "late") {
		t.Error("send on a closed channel must report false")
	}
}

// The bootstrap carries the permissions as they are: nil still denies, a
// "" scope still grants the class, DenyWrite and All survive.
func TestBootstrapKeepsPermissions(t *testing.T) {
	in := bootstrap{ID: 2, Image: []byte{1, 2, 3}, Manifest: "m.json", Args: []string{"a.tsv", "x"},
		Perms: Permissions{Read: []string{"/data"}, Write: nil, Env: []string{""}, Net: []string{"127.0.0.1:80"},
			Sys: []string{"hostname"}, Run: nil, DenyWrite: []string{"/p/tsv.package.json"}}}
	raw, _ := json.Marshal(in)
	var out bootstrap
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Errorf("round trip:\n in %+v\nout %+v", in, out)
	}
	all, _ := json.Marshal(bootstrap{Perms: AllowAll()})
	var back bootstrap
	json.Unmarshal(all, &back)
	if !back.Perms.All {
		t.Error("All lost")
	}
}

func TestEnvOverlay(t *testing.T) {
	for _, bad := range []string{"NOEQUALS", "=v", "A=b\x00"} {
		if _, err := envOverlay([]string{bad}); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	env, err := envOverlay([]string{"PORT=80", "A=b=c", "PORT=81"})
	if err != nil || env["A"] != "b=c" || env["PORT"] != "81" {
		t.Errorf("env: %v %v", err, env)
	}
}

// fork(env) never reaches the worker's OS environment: the overlay is seen
// through process.env and the default env of children, and command() looks the
// program up in the VM process's own PATH, whatever the overlay says.
func TestEnvOverlayStaysOutOfTheOSEnvironment(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/ls", []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := &Host{EnvExtra: map[string]string{"PATH": dir, "LOCALDOMAIN": "x"}}
	m := &Machine{host: h}
	if v, _ := h.lookupEnv("LOCALDOMAIN"); v != "x" {
		t.Errorf("the program does not see the overlay: %q", v)
	}
	if _, ok := os.LookupEnv("LOCALDOMAIN"); ok {
		t.Fatal("the overlay reached the OS environment")
	}
	cmd, err := m.command("ls", nil, "", false, Null)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(cmd.Path, dir) {
		t.Errorf("ls resolved through the overlay's PATH: %s", cmd.Path)
	}
	if h.runTarget("ls", "") != canonDir(cmd.Path) {
		t.Errorf("CheckRun and command resolve differently: %q vs %q", h.runTarget("ls", ""), cmd.Path)
	}
	if !slices.Contains(cmd.Env, "LOCALDOMAIN=x") {
		t.Error("children must get the overlay by default")
	}
}

func TestIPCQueueIsCapped(t *testing.T) {
	_, w, _ := os.Pipe() // nobody reads: the writer stalls on the pipe
	c := newIPC(os.Stdin, w)
	defer c.close()
	chunk := strings.Repeat("x", 1<<20)
	ok := 0
	for i := 0; i < 200; i++ {
		if !c.send('m', chunk) {
			break
		}
		ok++
	}
	if ok == 0 || ok >= 200 || ok > maxQueued>>20+1 {
		t.Errorf("accepted %d MiB before refusing", ok)
	}
}

func TestForkIsCapped(t *testing.T) {
	old := maxWorkers
	maxWorkers = 2
	defer func() { maxWorkers = old }()
	m := &Machine{host: &Host{}}
	closed := make(chan struct{})
	close(closed)
	m.cluster.workers = map[int]*clusterWorker{1: {done: make(chan struct{})}, 2: {done: closed}}
	// one live, one dead: the dead one released its slot
	if m.cluster.live() != 1 {
		t.Fatalf("live = %d", m.cluster.live())
	}
	m.cluster.workers[3] = &clusterWorker{done: make(chan struct{})}
	_, err := m.clusterFork(nil, nil, false)
	if err == nil || !strings.Contains(err.Error(), "limit is 2") {
		t.Errorf("fork over the cap: %v", err)
	}
}

func TestWorkerArgsKeepTheProgram(t *testing.T) {
	if got := workerArgs([]string{"a.tsv", "x"}, []string{"--w"}); !slices.Equal(got, []string{"a.tsv", "--w"}) {
		t.Errorf("got %v", got)
	}
	if got := workerArgs([]string{"a.tsv", "x"}, nil); !slices.Equal(got, []string{"a.tsv", "x"}) {
		t.Errorf("got %v", got)
	}
	if got := workerArgs([]string{"a.tsv", "x"}, []string{}); !slices.Equal(got, []string{"a.tsv"}) {
		t.Errorf("got %v", got)
	}
}

// Importing tsv:cluster alone keeps ports exclusive; a primary that forked and
// a worker share. The attacker is any same-user process that binds with
// SO_REUSEPORT.
func TestPortsAreSharedOnlyByAClusterProcess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("SO_REUSEPORT")
	}
	bindsToo := func(addr string) bool {
		lc := net.ListenConfig{Control: reusePortControl}
		l, err := lc.Listen(context.Background(), "tcp", addr)
		if err == nil {
			l.Close()
		}
		return err == nil
	}
	for _, c := range []struct {
		name   string
		m      *Machine
		shared bool
	}{{"plain program", &Machine{host: &Host{}}, false},
		{"primary that forked", &Machine{host: &Host{}, reusePort: true}, true},
		{"worker", &Machine{host: &Host{Worker: &WorkerLink{ID: 1}}}, true}} {
		l, err := c.m.listenTCP("127.0.0.1", 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := bindsToo(l.Addr().String()); got != c.shared {
			t.Errorf("%s: second SO_REUSEPORT listener joined = %v, want %v", c.name, got, c.shared)
		}
		l.Close()
	}
}

// HTTP/3's UDP socket is shared the same way.
func TestUDPSharesThePort(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("SO_REUSEPORT")
	}
	lc := net.ListenConfig{Control: reusePortControl}
	a, err := lc.ListenPacket(context.Background(), "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := lc.ListenPacket(context.Background(), "udp", a.LocalAddr().String())
	if err != nil {
		t.Fatalf("second UDP socket: %v", err)
	}
	b.Close()
}

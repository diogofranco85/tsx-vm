package vm_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// Network tests (stage 16b). They only touch 127.0.0.1, on ports the OS
// chooses, and every one has a deadline: a hung program fails the test
// instead of the suite.

const netDeadline = 20 * time.Second

// runNet runs src with the given permissions and a deadline, returning stdout,
// stderr and the run error. start, if set, runs on the machine before it
// starts (tests use it to lower the GC threshold).
func runNet(t *testing.T, src string, perms vm.Permissions, opts vm.Options) (string, string, error) {
	t.Helper()
	p, err := compiler.Build(src, "n.tsv")
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var out, errOut strings.Builder
	opts.Host = &vm.Host{Perms: perms}
	done := make(chan error, 1)
	go func() { done <- vm.RunWith(p, &out, &errOut, opts) }()
	select {
	case err := <-done:
		return out.String(), errOut.String(), err
	case <-time.After(netDeadline):
		t.Fatalf("the program did not finish within %v\nstdout: %s", netDeadline, out.String())
		return "", "", nil
	}
}

func allowNet(scopes ...string) vm.Permissions {
	return vm.Permissions{Net: scopes}
}

func TestFetchAgainstGoServer(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	mux := http.NewServeMux()
	mux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.Header.Get("X-Test")+" "+r.Header.Get("User-Agent"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Add("X-Multi", "a")
		w.Header().Add("X-Multi", "b")
		w.WriteHeader(201)
		io.WriteString(w, "hello")
	})
	mux.HandleFunc("/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":7,"tags":["a","b"]}`)
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Write([]byte(r.Method + ":" + string(b)))
	})
	mux.HandleFunc("/r1", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/r2", 302) })
	mux.HandleFunc("/r2", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/hello", 302) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	src := fmt.Sprintf(`
interface Item { id: number; tags: string[] }
async function main(): Promise<void> {
  const base = %q
  const h: [string, string][] = [["X-Test", "yes"]]
  const r = await fetch(base + "/hello", { headers: h })
  console.log(r.status, r.statusText, r.ok, r.headers.get("content-type"), r.headers.get("X-Multi"), r.redirected)
  console.log(await r.text())
  const j = await (await fetch(base + "/json")).json<Item>()
  console.log(j.id, j.tags)
  const e = await fetch(base + "/echo", { method: "post", body: "payload" })
  console.log(await e.text())
  const b = await fetch(base + "/echo", { method: "PUT", body: new TextEncoder().encode("bytes") })
  console.log((await b.bytes()).length)
  const f = await fetch(base + "/r1")
  console.log(f.status, f.redirected, f.url.endsWith("/hello"))
  const m = await fetch(base + "/r1", { redirect: "manual" })
  console.log(m.status, m.headers.get("location"))
  try { await fetch(base + "/r1", { redirect: "error" }) } catch (x) { console.log(x.name, x.message) }
  const twice = await fetch(base + "/hello")
  await twice.text()
  try { await twice.text() } catch (x) { console.log(x.name, x.message) }
  const bad = await fetch(base + "/json")
  try { await bad.json<number>() } catch (x) { console.log(x.name) }
}
main()
`, srv.URL)
	out, _, err := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := `201 Created true text/plain a, b false
hello
7 [ 'a', 'b' ]
POST:payload
9
201 true true
302 /r2
TypeError fetch failed
TypeError Body is unusable: Body has already been read
TypeError
`
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 || !strings.HasPrefix(seen[0], "GET yes tsx-vm") {
		t.Errorf("server saw %q", seen)
	}
}

func TestFetchConnectionRefused(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close() // nothing listens there now
	src := fmt.Sprintf(`
async function main(): Promise<void> {
  try { await fetch("http://127.0.0.1:%d/") } catch (e) {
    console.log(e.name, e.message, e instanceof FetchError, e instanceof TypeError)
    if (e instanceof FetchError) { console.log(e.cause) }
  }
}
main()
`, port)
	out, _, rerr := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	if rerr != nil {
		t.Fatal(rerr)
	}
	want := fmt.Sprintf("TypeError fetch failed true true\nconnect ECONNREFUSED 127.0.0.1:%d\n", port)
	if out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

// safeBuilder is a strings.Builder two goroutines may use: the VM writes, the
// test reads the announced port. onLine sees each complete line.
type safeBuilder struct {
	mu     sync.Mutex
	b      strings.Builder
	onLine func(string)
}

func (s *safeBuilder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b.Write(p)
	if s.onLine != nil {
		for _, l := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
			s.onLine(l)
		}
	}
	return len(p), nil
}

func (s *safeBuilder) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// startServe runs src, which must print "PORT <n>" once it listens, and
// returns the port with a function that waits for the program to end.
func startServe(t *testing.T, src string, opts vm.Options) (port int, out, errOut *safeBuilder, wait func() error) {
	t.Helper()
	return startServeWith(t, src, opts, allowNet("127.0.0.1"))
}

// startServeWith is startServe with the permissions of the program.
func startServeWith(t *testing.T, src string, opts vm.Options, perms vm.Permissions) (port int, out, errOut *safeBuilder, wait func() error) {
	t.Helper()
	p, err := compiler.Build(src, "n.tsv")
	if err != nil {
		t.Fatal(err)
	}
	portCh := make(chan int, 1)
	out, errOut = &safeBuilder{}, &safeBuilder{}
	out.onLine = func(l string) {
		var n int
		if _, err := fmt.Sscanf(l, "PORT %d", &n); err == nil {
			portCh <- n
		}
	}
	opts.Host = &vm.Host{Perms: perms}
	done := make(chan error, 1)
	go func() { done <- vm.RunWith(p, out, errOut, opts) }()
	select {
	case port = <-portCh:
	case err := <-done:
		t.Fatalf("program ended early: %v %s", err, errOut.String())
	case <-time.After(netDeadline):
		t.Fatal("no port announced")
	}
	return port, out, errOut, func() error {
		select {
		case err := <-done:
			return err
		case <-time.After(netDeadline):
			t.Fatalf("the program did not end\nstdout: %s\nstderr: %s", out.String(), errOut.String())
			return nil
		}
	}
}

func httpGet(client *http.Client, url string) (int, string) {
	resp, err := client.Get(url)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestServeConcurrentRequestsThrowingHandlerAndGracefulClose(t *testing.T) {
	// Two /slow requests overlap (two fibers). /close waits until both are in
	// flight, then closes the server without awaiting it: the slow ones must
	// still be answered, and only then does `finished` resolve.
	src := `
let inflight = 0
let peak = 0
let closer: () => void = () => {}
function sleep(ms: number): Promise<void> {
  return new Promise<void>((resolve, reject) => { setTimeout(() => resolve(), ms) })
}
async function main(): Promise<void> {
  const s = serve({ port: 0 }, async (req: Request): Promise<Response> => {
    const u = new URL(req.url)
    if (u.pathname === "/boom") { throw new Error("secret detail") }
    if (u.pathname === "/slow") {
      inflight++
      if (inflight > peak) { peak = inflight }
      await sleep(100)
      inflight--
      return new Response("slow done")
    }
    if (u.pathname === "/close") {
      while (inflight < 2) { await sleep(2) }
      closer()
      return new Response("closing")
    }
    return new Response("fast " + req.method)
  })
  closer = () => { s.close() }
  console.log("PORT", s.port)
  await s.finished
  console.log("peak", peak)
}
main()
`
	port, out, errOut, wait := startServe(t, src, vm.Options{})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: netDeadline}
	if code, body := httpGet(client, base+"/boom"); code != 500 || body != "Internal Server Error" {
		t.Errorf("boom: %d %q", code, body)
	}
	if code, body := httpGet(client, base+"/fast"); code != 200 || body != "fast GET" {
		t.Errorf("the server did not survive a throwing handler: %d %q", code, body)
	}
	var wg sync.WaitGroup
	results := make([]string, 3)
	for i, path := range []string{"/slow", "/slow", "/close"} {
		wg.Add(1)
		go func(i int, path string) {
			defer wg.Done()
			_, results[i] = httpGet(client, base+path)
		}(i, path)
	}
	wg.Wait()
	if results[0] != "slow done" || results[1] != "slow done" || results[2] != "closing" {
		t.Errorf("in-flight requests were not finished: %q", results)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasSuffix(got, "peak 2\n") {
		t.Errorf("requests did not overlap: %q", got)
	}
	if e := errOut.String(); !strings.Contains(e, "serve: the handler threw, answering 500: Error: secret detail") || strings.Contains(e, "panic") {
		t.Errorf("stderr: %q", e)
	}
	if _, err := client.Get(base + "/fast"); err == nil {
		t.Error("the server still accepts connections after close")
	}
}

func TestServeStreamingResponseAndRequestBody(t *testing.T) {
	src := `
let n = 0
let closer: () => void = () => {}
async function main(): Promise<void> {
  const s = serve({ port: 0 }, async (req: Request): Promise<Response> => {
    const u = new URL(req.url)
    if (u.pathname === "/stream") {
      return Response.stream(async (): Promise<Uint8Array | null> => {
        n++
        return n > 3 ? null : Buffer.from("chunk" + String(n) + ";")
      })
    }
    if (u.pathname === "/up") {
      let total = 0
      while (true) {
        const c = await req.body.read()
        if (c === null) { break }
        total += c.length
      }
      return Response.json({ total: total })
    }
    closer()
    const h: [string, string][] = [["X-A", "b"]]
    return new Response("bye", { status: 202, headers: h })
  })
  closer = () => { s.close() }
  console.log("PORT", s.port)
  await s.finished
}
main()
`
	port, _, _, wait := startServe(t, src, vm.Options{})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: netDeadline}
	resp, err := client.Get(base + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "chunk1;chunk2;chunk3;" || len(resp.TransferEncoding) == 0 || resp.TransferEncoding[0] != "chunked" {
		t.Errorf("stream: %q %v", b, resp.TransferEncoding)
	}
	r2, err := client.Post(base+"/up", "text/plain", strings.NewReader(strings.Repeat("x", 200000)))
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if string(b2) != `{"total":200000}` || r2.Header.Get("Content-Type") != "application/json" {
		t.Errorf("upload: %q %v", b2, r2.Header)
	}
	r3, err := client.Get(base + "/end")
	if err != nil {
		t.Fatal(err)
	}
	b3, _ := io.ReadAll(r3.Body)
	r3.Body.Close()
	if r3.StatusCode != 202 || string(b3) != "bye" || r3.Header.Get("X-A") != "b" {
		t.Errorf("end: %d %q %v", r3.StatusCode, b3, r3.Header)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}

func TestServeAndFetchInOneProgram(t *testing.T) {
	src := `
interface Msg { n: number; who: string }
async function main(): Promise<void> {
  const s = serve({ port: 0 }, async (req: Request): Promise<Response> => {
    const m = await req.json<Msg>()
    return Response.json({ n: m.n + 1, who: m.who + "!" }, { status: 201 })
  })
  const url = "http://127.0.0.1:" + String(s.port) + "/"
  const rs = await Promise.all([1, 2, 3].map((i: number) => fetch(url, { method: "POST", body: JSON.stringify({ n: i, who: "c" + String(i) }) })))
  for (const r of rs) {
    console.log(r.status, await r.json<Msg>())
  }
  await s.close()
  console.log("closed")
}
main()
`
	out, _, err := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := "201 { n: 2, who: 'c1!' }\n201 { n: 3, who: 'c2!' }\n201 { n: 4, who: 'c3!' }\nclosed\n"
	if out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

func TestNetEchoServerAndClient(t *testing.T) {
	src := `
import { connect, listen, Socket } from "tsv:net"
async function handle(s: Socket): Promise<void> {
  while (true) {
    const d = await s.read()
    if (d === null) { break }
    await s.write(d)
  }
  s.close()
}
async function main(): Promise<void> {
  const l = listen({ port: 0 })
  async function serveAll(): Promise<void> {
    while (true) {
      const s = await l.accept()
      if (s === null) { break }
      handle(s)
    }
  }
  const loop = serveAll()
  const dec = new TextDecoder()
  const cs = await Promise.all([connect({ host: "127.0.0.1", port: l.port }), connect({ host: "127.0.0.1", port: l.port })])
  await cs[0].write("one")
  await cs[1].write("two")
  const a = await cs[0].read()
  const b = await cs[1].read()
  console.log(a === null ? "" : dec.decode(a), b === null ? "" : dec.decode(b), cs[0].remotePort === l.port)
  cs[0].close()
  cs[1].close()
  l.close()
  await loop
  console.log(await cs[0].read())
  try { await cs[0].write("x") } catch (e) { console.log(e.name, e.message) }
}
main()
`
	out, _, err := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := "one two true\nnull\nNetError ERR_SOCKET_CLOSED: socket closed, write\n"
	if out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

func TestSocketReadWithNoPeerIsADeadlockNotAHang(t *testing.T) {
	src := `
import { connect, listen } from "tsv:net"
const l = listen({ port: 0 })
const c = await connect({ host: "127.0.0.1", port: l.port })
const s = await l.accept()
l.close()
console.log("waiting")
await c.read()
console.log("unreachable", s === null)
`
	out, _, err := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	var d *vm.Deadlock
	if !asDeadlock(err, &d) || !strings.Contains(d.Report, "1 socket read(s) wait for a peer in this same program") {
		t.Fatalf("want a deadlock report, got %v (out %q)", err, out)
	}
	if out != "waiting\n" {
		t.Errorf("out %q", out)
	}
}

func asDeadlock(err error, d **vm.Deadlock) bool {
	x, ok := err.(*vm.Deadlock)
	*d = x
	return ok
}

func TestReadFromExternalPeerIsNotADeadlock(t *testing.T) {
	// The peer is outside the program (a Go goroutine), which writes after a
	// delay longer than the grace period for local peers.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		time.Sleep(400 * time.Millisecond)
		c.Write([]byte("late"))
	}()
	src := fmt.Sprintf(`
import { connect } from "tsv:net"
async function main(): Promise<void> {
  const c = await connect({ host: "127.0.0.1", port: %d })
  const d = await c.read()
  console.log(d === null ? "null" : new TextDecoder().decode(d))
}
main()
`, l.Addr().(*net.TCPAddr).Port)
	out, _, rerr := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	if rerr != nil || out != "late\n" {
		t.Fatalf("%v %q", rerr, out)
	}
}

func TestNetPermissions(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	src := fmt.Sprintf(`
import { connect, listen } from "tsv:net"
async function main(): Promise<void> {
  try { const c = await connect({ host: "127.0.0.1", port: %[1]d }); c.close(); console.log("connected") } catch (e) { console.log(e.name, e.message) }
  try { listen({ port: 0 }).close(); console.log("listening") } catch (e) { console.log(e.name, e.message) }
  try { await fetch("http://127.0.0.1:%[1]d/"); console.log("fetched") } catch (e) { console.log(e.name, e.message) }
}
main()
`, port)
	cases := []struct {
		name  string
		perms vm.Permissions
		want  []string
	}{
		{"denied by default", vm.Permissions{}, []string{
			fmt.Sprintf(`PermissionDenied net access to "127.0.0.1:%d" denied; run with --allow-net=127.0.0.1:%d`, port, port),
			`PermissionDenied net access to "127.0.0.1:0" (listen) denied; run with --allow-net=127.0.0.1`,
			fmt.Sprintf(`PermissionDenied net access to "127.0.0.1:%d" denied; run with --allow-net=127.0.0.1:%d`, port, port)}},
		{"host without port grants every port", allowNet("127.0.0.1"), []string{"connected", "listening", "TypeError fetch failed"}},
		{"scoped to the right port", allowNet(fmt.Sprintf("127.0.0.1:%d", port)), []string{"connected",
			`PermissionDenied net access to "127.0.0.1:0" (listen) denied; run with --allow-net=127.0.0.1`, "TypeError fetch failed"}},
		{"scoped to another port", allowNet(fmt.Sprintf("127.0.0.1:%d", port+1)), []string{
			fmt.Sprintf(`PermissionDenied net access to "127.0.0.1:%d" denied; run with --allow-net=127.0.0.1:%d`, port, port),
			`PermissionDenied net access to "127.0.0.1:0" (listen) denied; run with --allow-net=127.0.0.1`,
			fmt.Sprintf(`PermissionDenied net access to "127.0.0.1:%d" denied; run with --allow-net=127.0.0.1:%d`, port, port)}},
		{"a name does not grant the IP it resolves to", allowNet("localhost"), []string{
			fmt.Sprintf(`PermissionDenied net access to "127.0.0.1:%d" denied; run with --allow-net=127.0.0.1:%d`, port, port),
			`PermissionDenied net access to "127.0.0.1:0" (listen) denied; run with --allow-net=127.0.0.1`,
			fmt.Sprintf(`PermissionDenied net access to "127.0.0.1:%d" denied; run with --allow-net=127.0.0.1:%d`, port, port)}},
		{"allow-all grants the network", vm.AllowAll(), []string{"connected", "listening", "TypeError fetch failed"}},
		{"the bare flag grants every host", allowNet(""), []string{"connected", "listening", "TypeError fetch failed"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, _, err := runNet(t, src, c.perms, vm.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Split(strings.TrimRight(out, "\n"), "\n"); strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("got:\n%s\nwant:\n%s", out, strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestNetPermissionNameResolvesToGrantedIP(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	src := fmt.Sprintf(`
import { connect } from "tsv:net"
async function main(): Promise<void> {
  try { const c = await connect({ host: "localhost", port: %d }); c.close(); console.log("connected") } catch (e) { console.log(e.name) }
}
main()
`, port)
	// localhost is not granted by name, but a grant naming 127.0.0.1 covers
	// the address it resolves to.
	out, _, err := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if out != "connected\n" && out != "NetError\n" { // ::1 first on some hosts is refused
		t.Errorf("got %q", out)
	}
	out, _, _ = runNet(t, src, allowNet("10.0.0.1"), vm.Options{})
	if out != "PermissionDenied\n" {
		t.Errorf("an unrelated IP grant must deny: %q", out)
	}
}

func TestParseNetScope(t *testing.T) {
	for _, bad := range []string{"host:99999", "host:x", "[::1", "[::1]x", ":80"} {
		if err := vm.ValidateNetScopes([]string{bad}); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
	for _, ok := range []string{"", "a.com", "a.com:443", "127.0.0.1:8080", "[::1]", "[::1]:80", "::1"} {
		if err := vm.ValidateNetScopes([]string{ok}); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
}

func TestManyRequestsUnderMemoryLimit(t *testing.T) {
	src := `
async function main(): Promise<void> {
  const s = serve({ port: 0 }, async (req: Request): Promise<Response> => new Response("x".repeat(2000)))
  const url = "http://127.0.0.1:" + String(s.port) + "/"
  let total = 0
  for (let i = 0; i < 400; i++) {
    const r = await fetch(url)
    total += (await r.text()).length
  }
  await s.close()
  console.log(total)
}
main()
`
	var stats vm.GCStats
	out, _, err := runNet(t, src, allowNet("127.0.0.1"), vm.Options{MemoryLimit: 8 << 20, Stats: func(s vm.GCStats) { stats = s }})
	if err != nil || out != "800000\n" {
		t.Fatalf("%v %q", err, out)
	}
	if stats.Collections == 0 || stats.Freed < 1000 {
		t.Errorf("closed requests, responses and sockets were not collected: %+v", stats)
	}
}

func rawRequest(t *testing.T, port int, req string) string {
	t.Helper()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), netDeadline)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(netDeadline))
	io.WriteString(c, req)
	c.(*net.TCPConn).CloseWrite() // half-close: the response must still arrive
	b, _ := io.ReadAll(c)
	return string(b)
}

func TestServeMalformedHostGets400AndCloseSettles(t *testing.T) {
	src := `
const s = serve({ port: 0 }, (req: Request): Response => new Response(new URL(req.url).pathname))
console.log("PORT " + String(s.port))
setTimeout(() => { s.close().then(() => { console.log("closed") }) }, 800)
`
	port, out, _, wait := startServe(t, src, vm.Options{})
	for _, host := range []string{"a:b", "a:99999", "a]", "[::1"} {
		got := rawRequest(t, port, "GET /x HTTP/1.1\r\nHost: "+host+"\r\nConnection: close\r\n\r\n")
		if !strings.HasPrefix(got, "HTTP/1.1 400") {
			t.Errorf("Host %q: got %q, want a 400", host, got)
		}
	}
	got := rawRequest(t, port, "GET http://evil.example/y?q=1 HTTP/1.1\r\nHost: h\r\nConnection: close\r\n\r\n")
	if got := rawRequest(t, port, "GET /x HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n"); !strings.HasPrefix(got, "HTTP/1.1 200") || !strings.HasSuffix(got, "/x") {
		t.Errorf("half-closed client: got %q, want 200 with body /x", got)
	}
	if !strings.HasSuffix(got, "/y") {
		t.Errorf("absolute-form target: got %q, want path /y", got)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "closed") {
		t.Errorf("close() did not settle: %q", out.String())
	}
}

func TestUnreadFetchBodiesDoNotLeakDescriptors(t *testing.T) {
	src := `
async function main(): Promise<void> {
  const s = serve({ port: 0 }, (req: Request): Response => new Response("y"))
  for (let i = 0; i < 1300; i++) {
    await fetch("http://127.0.0.1:" + String(s.port) + "/")
  }
  await s.close()
  console.log("done")
}
main()
`
	out, _, err := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	if err != nil || out != "done\n" {
		t.Fatalf("out %q err %v", out, err)
	}
}

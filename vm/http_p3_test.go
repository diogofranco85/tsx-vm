package vm_test

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Security P3: the HTTP and remote surface (h2c Upgrade, FIFO under a static
// root, absolute-form targets, %2F in catch-alls, shutdown and connection
// caps, bad JSON, huge timeouts).

const p3Router = `import { http } from "tsv:http"
const refs: Server[] = []
http.get("/h", (c) => c.text(c.url.protocol + "|" + c.req.url))
http.get("/n/:name", (c) => c.text("n=" + c.params.name))
http.get("/f/*path", (c) => c.text("f=" + c.params.path))
http.post("/j", async (c) => c.text("j=" + String(await c.req.json<number>())))
http.post("/slow", async (c) => c.text("len=" + String((await c.req.text()).length)))
http.get("/quit", (c) => { refs[0].close(); return c.text("bye") })
const s = http.listen({ port: 0, h2c: true, maxBodySize: 100, idleTimeout: 300, headersTimeout: Infinity, bodyTimeout: 1e300, maxConnections: 3 })
refs.push(s)
console.log("PORT", s.port)
await s.finished
`

func TestRouterP3(t *testing.T) {
	src := strings.Replace(p3Router, `import { http } from "tsv:http"`, `import { http } from "tsv:http"
import { Server } from "tsv:http/core"`, 1)
	port, _, errOut, wait := startServe(t, src, vm.Options{})
	get := func(target string) string {
		return rawRequest(t, port, "GET "+target+" HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	}
	// Item 3: the scheme comes from the transport, never from the target.
	for _, tg := range []string{"https://evil.com/h?q=1", "ftp://u:pw@evil.com/h?q=1"} {
		got := get(tg)
		if !strings.HasSuffix(got, "http:|http://evil.com/h?q=1") {
			t.Errorf("absolute-form %q: %q", tg, got)
		}
	}
	// Item 4: :param stays Express-like; catch-alls refuse path tricks.
	if got := get("/n/a%2Fb"); !strings.HasSuffix(got, "n=a/b") {
		t.Errorf("param: %q", got)
	}
	if got := get("/f/a/b%20c"); !strings.HasSuffix(got, "f=a/b c") {
		t.Errorf("catch-all: %q", got)
	}
	for _, tg := range []string{"/f/a%2Fb%2F..%2F..", "/f/a%5Cb", "/f/a%00b"} {
		if got := get(tg); !strings.HasPrefix(got, "HTTP/1.1 400") {
			t.Errorf("catch-all %s: %q", tg, got)
		}
	}
	// (%2e%2e as a whole segment is already collapsed by the URL parser.)
	// Item 6: a body that is not JSON is a 400 with no stack trace.
	for _, body := range []string{"{bad", `"text"`} {
		got := rawRequest(t, port, fmt.Sprintf("POST /j HTTP/1.1\r\nHost: x\r\nConnection: close\r\nContent-Length: %d\r\n\r\n%s", len(body), body))
		if !strings.HasPrefix(got, "HTTP/1.1 400") {
			t.Errorf("bad json %q: %q", body, got)
		}
	}
	if e := errOut.String(); strings.Contains(e, "\n  at ") || strings.Contains(e, " at ") && strings.Contains(e, ".tsv:") {
		t.Errorf("stack trace logged for a bad body: %q", e)
	}
	// Item 8: bodyTimeout 1e300 does not expire at once.
	c := dialRaw(t, port)
	io.WriteString(c, "POST /slow HTTP/1.1\r\nHost: x\r\nConnection: close\r\nContent-Length: 6\r\n\r\nabc")
	time.Sleep(400 * time.Millisecond)
	io.WriteString(c, "def")
	if got := readAll(c); !strings.HasSuffix(got, "len=6") {
		t.Errorf("slow body with a huge bodyTimeout: %q", got)
	}
	c.Close()
	// Item 1: an h2c Upgrade is plain HTTP/1.1, so maxBodySize applies (and
	// the server never switches protocols).
	big := fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", 5000, strings.Repeat("a", 5000))
	got := rawRequest(t, port, "POST /slow HTTP/1.1\r\nHost: x\r\nConnection: Upgrade, HTTP2-Settings\r\nUpgrade: h2c\r\nHTTP2-Settings: AAMAAABkAAQAoAAAAAIAAAAA\r\nTransfer-Encoding: chunked\r\n\r\n"+big)
	if !strings.HasPrefix(got, "HTTP/1.1 413") || strings.Contains(got, "101") {
		t.Errorf("h2c upgrade with a big body: %q", got)
	}
	// Item 5: a connection that never finishes its headers does not stall the
	// shutdown (grace = idleTimeout = 300 ms), and maxConnections holds Accept.
	hold1, hold2 := dialRaw(t, port), dialRaw(t, port)
	io.WriteString(hold1, "GET / HTTP/1.1\r\nHost: x\r\n")
	hold3 := dialRaw(t, port) // third and last slot; the quit request below needs one: free hold2
	hold2.Close()
	hold3.Close()
	start := time.Now()
	get("/quit")
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("shutdown with a stuck connection took %v", d)
	}
	hold1.Close()
}

func TestServeMaxConnectionsHoldsAccept(t *testing.T) {
	src := `import { serve, Server } from "tsv:http"
const refs: Server[] = []
const s = serve({ port: 0, maxConnections: 2, headersTimeout: Infinity }, (req: Request): Response => {
  if (new URL(req.url).pathname === "/quit") { refs[0].close() }
  return new Response("ok")
})
refs.push(s)
console.log("PORT", s.port)
await s.finished
`
	port, _, _, wait := startServe(t, src, vm.Options{})
	a, b := dialRaw(t, port), dialRaw(t, port)
	time.Sleep(100 * time.Millisecond)
	third := dialRaw(t, port) // the kernel accepts the TCP handshake; the server does not read it
	io.WriteString(third, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	third.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	if n, _ := third.Read(make([]byte, 16)); n != 0 {
		t.Error("a third connection was served above maxConnections: 2")
	}
	a.Close() // a slot frees: the held connection gets served
	third.SetReadDeadline(time.Now().Add(5 * time.Second))
	if got := readAll(third); !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Errorf("held connection after a slot freed: %q", got)
	}
	c := dialRaw(t, port)
	io.WriteString(c, "GET /quit HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	readAll(c)
	b.Close()
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}

func TestServeStaticSkipsAFIFO(t *testing.T) {
	root, _ := staticTree(t)
	must(t, syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644))
	port, _, _, _ := startServeWith(t, staticProgram(root, ""), vm.Options{}, vm.Permissions{Net: []string{"127.0.0.1"}, Read: []string{root}})
	done := make(chan string, 1)
	go func() { done <- rawGet(t, port, "/pipe") }()
	select {
	case got := <-done:
		if !strings.HasPrefix(got, "HTTP/1.1 404") {
			t.Errorf("FIFO: %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a FIFO in the static root hung the server")
	}
	if got := rawGet(t, port, "/a.txt"); !strings.HasSuffix(got, "0123456789") {
		t.Errorf("server after the FIFO: %q", got)
	}
}

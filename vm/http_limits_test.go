package vm_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Security P0-B: server limits, timeouts, HTTP/1.0 without Host, the static
// redirect and credentials on a cross-origin redirect.

const limitsSrc = `
const refs: Server[] = []
const s = serve({ port: 0, maxBodySize: 100, maxHeaderSize: 2048, headersTimeout: 300, idleTimeout: 300, bodyTimeout: 300 }, async (req: Request): Promise<Response> => {
  const p = new URL(req.url).pathname
  if (p === "/quit") { refs[0].close(); return new Response("bye") }
  if (p === "/catch") {
    try { return new Response("ok " + String((await req.text()).length)) } catch (e) { return new Response(e instanceof Error ? e.message : "?", { status: 400 }) }
  }
  if (p === "/text") { return new Response("ok " + String((await req.text()).length)) }
  return new Response("path=" + p + " host=" + new URL(req.url).host)
})
refs.push(s)
console.log("PORT " + String(s.port))
`

func dialRaw(t *testing.T, port int) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), netDeadline)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	return c
}

func readAll(c net.Conn) string { b, _ := io.ReadAll(c); return string(b) }

func TestServeLimitsAndTimeouts(t *testing.T) {
	port, _, _, wait := startServe(t, "import { serve, Server } from \"tsv:http\"\n"+limitsSrc, vm.Options{})
	post := func(path, extra, body string) string {
		return rawRequest(t, port, "POST "+path+" HTTP/1.1\r\nHost: x\r\nConnection: close\r\n"+extra+"\r\n"+body)
	}
	// Content-Length over the limit: 413 before the handler runs.
	if got := post("/text", "Content-Length: 101\r\n", strings.Repeat("a", 101)); !strings.HasPrefix(got, "HTTP/1.1 413") {
		t.Errorf("Content-Length over the limit: %q", got)
	}
	// Within the limit.
	if got := post("/text", "Content-Length: 100\r\n", strings.Repeat("a", 100)); !strings.HasPrefix(got, "HTTP/1.1 200") || !strings.HasSuffix(got, "ok 100") {
		t.Errorf("body at the limit: %q", got)
	}
	// Chunked body that grows past the limit: text() throws, the server answers 413...
	chunked := "Transfer-Encoding: chunked\r\n"
	big := fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", 200, strings.Repeat("a", 200))
	if got := post("/text", chunked, big); !strings.HasPrefix(got, "HTTP/1.1 413") {
		t.Errorf("chunked over the limit: %q", got)
	}
	// ...and the error a handler can catch says why.
	if got := post("/catch", chunked, big); !strings.Contains(got, "maxBodySize (100 bytes)") {
		t.Errorf("clear error: %q", got)
	}
	// Headers over maxHeaderSize: 431.
	if got := rawRequest(t, port, "GET /x HTTP/1.1\r\nHost: x\r\nX-A: "+strings.Repeat("a", 8000)+"\r\nConnection: close\r\n\r\n"); !strings.HasPrefix(got, "HTTP/1.1 431") {
		t.Errorf("large header: %q", got)
	}
	// An idle keep-alive connection is closed after idleTimeout.
	c := dialRaw(t, port)
	io.WriteString(c, "GET /x HTTP/1.1\r\nHost: x\r\n\r\n")
	buf := make([]byte, 4096)
	c.Read(buf)
	start := time.Now()
	if _, err := c.Read(buf); err != io.EOF || time.Since(start) > 5*time.Second {
		t.Errorf("idle connection: err %v after %v, want EOF soon", err, time.Since(start))
	}
	c.Close()
	// Headers that never finish are cut after headersTimeout.
	c = dialRaw(t, port)
	io.WriteString(c, "GET /x HTTP/1.1\r\nHost: x\r\n")
	start = time.Now()
	if _, err := c.Read(buf); time.Since(start) > 5*time.Second {
		t.Errorf("slow headers: err %v after %v", err, time.Since(start))
	}
	c.Close()
	// A body that stops progressing is cut after bodyTimeout: the handler fails.
	c = dialRaw(t, port)
	io.WriteString(c, "POST /text HTTP/1.1\r\nHost: x\r\nContent-Length: 10\r\n\r\nx")
	start = time.Now()
	got := readAll(c)
	if !strings.HasPrefix(got, "HTTP/1.1 500") || time.Since(start) > 5*time.Second {
		t.Errorf("slow-drip body: %q after %v", got, time.Since(start))
	}
	c.Close()
	rawRequest(t, port, "GET /quit HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}

func TestServeDefaultBodyLimitIs10MiB(t *testing.T) {
	src := `import { serve, Server } from "tsv:http"
const refs: Server[] = []
const s = serve({ port: 0 }, async (req: Request): Promise<Response> => {
  if (new URL(req.url).pathname === "/quit") { refs[0].close(); return new Response("bye") }
  return new Response("ok")
})
refs.push(s)
console.log("PORT " + String(s.port))
`
	port, _, _, wait := startServe(t, src, vm.Options{})
	if got := rawRequest(t, port, "POST /x HTTP/1.1\r\nHost: x\r\nContent-Length: 10485761\r\nConnection: close\r\n\r\n"); !strings.HasPrefix(got, "HTTP/1.1 413") {
		t.Errorf("11 MiB: %q", got)
	}
	rawRequest(t, port, "GET /quit HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}

// HTTP/1.0 has no Host: the path must not become the host of the URL.
func TestServeHTTP10WithoutHostKeepsThePath(t *testing.T) {
	port, _, _, wait := startServe(t, "import { serve, Server } from \"tsv:http\"\n"+limitsSrc, vm.Options{})
	got := rawRequest(t, port, "GET /admin/secret HTTP/1.0\r\n\r\n")
	if !strings.HasSuffix(got, fmt.Sprintf("path=/admin/secret host=127.0.0.1:%d", port)) {
		t.Errorf("HTTP/1.0 without Host: %q", got)
	}
	for _, host := range []string{"evil/admin", "a?b", "a#b", "user@host", "a b", "a\\b"} {
		got := rawRequest(t, port, "GET /admin/secret HTTP/1.1\r\nHost: "+host+"\r\nConnection: close\r\n\r\n")
		if strings.Contains(got, "path=") && !strings.Contains(got, "path=/admin/secret") {
			t.Errorf("Host %q shifted the path: %q", host, got)
		}
		if !strings.HasPrefix(got, "HTTP/1.1 400") {
			t.Errorf("Host %q: %q, want 400", host, got)
		}
	}
	rawRequest(t, port, "GET /quit HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}

func TestServeStaticSlashRedirectNeverGoesOffsite(t *testing.T) {
	root, _ := staticTree(t)
	port, _, _, _ := startServeWith(t, staticProgram(root, ""), vm.Options{}, vm.Permissions{Net: []string{"127.0.0.1"}, Read: []string{root}})
	for target, want := range map[string]string{"/sub": "Location: /sub/\r\n", "//sub": "Location: /sub/\r\n", "///sub?a=1": "Location: /sub/?a=1\r\n", "/x/..//sub": "Location: /sub/\r\n"} {
		got := rawGet(t, port, target)
		if !strings.HasPrefix(got, "HTTP/1.1 301") || !strings.Contains(got, want) {
			t.Errorf("%s: want 301 with %q, got %q", target, want, got)
		}
	}
}

// Credentials follow the origin: a redirect to another port of the same host
// must drop them (Fetch spec); the same origin keeps them.
func TestFetchRedirectDropsCredentialsOnOtherPort(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "auth=%q cookie=%q proxy=%q", r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.Header.Get("Proxy-Authorization"))
	}))
	defer other.Close()
	var self *httptest.Server
	self = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, "/echo", http.StatusFound)
		case "/echo":
			fmt.Fprintf(w, "auth=%q", r.Header.Get("Authorization"))
		default:
			http.Redirect(w, r, other.URL+"/", http.StatusFound)
		}
	}))
	defer self.Close()
	src := fmt.Sprintf(`const h: [string, string][] = [["Authorization", "Bearer t"], ["Cookie", "s=1"], ["Proxy-Authorization", "p"]]
console.log(await (await fetch(%q, { headers: h })).text())
console.log(await (await fetch(%q, { headers: h })).text())
`, self.URL+"/x", self.URL+"/same")
	out, errOut, err := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	if err != nil {
		t.Fatalf("%v %s", err, errOut)
	}
	if want := "auth=\"\" cookie=\"\" proxy=\"\"\nauth=\"Bearer t\"\n"; out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

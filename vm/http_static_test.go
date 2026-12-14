package vm_test

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
)

func staticProgram(root, opts string) string {
	return fmt.Sprintf(`import { serve, serveStatic } from "tsv:http"
const files = serveStatic(%q%s)
const s = serve({ port: 0 }, async (req: Request): Promise<Response> => (await files(req)) ?? new Response("nf", { status: 404 }))
console.log("PORT", s.port)
await s.finished
`, root, opts)
}

func staticTree(t *testing.T) (root, outside string) {
	t.Helper()
	base := t.TempDir()
	root, outside = filepath.Join(base, "root"), filepath.Join(base, "outside")
	must(t, os.MkdirAll(filepath.Join(root, "sub", "empty"), 0o755))
	must(t, os.MkdirAll(outside, 0o755))
	w := func(p, s string) { must(t, os.WriteFile(p, []byte(s), 0o644)) }
	w(filepath.Join(root, "a.txt"), "0123456789")
	w(filepath.Join(root, "page.html"), "<h1>x</h1>")
	w(filepath.Join(root, "sub", "index.html"), "sub index")
	w(filepath.Join(root, "sub", "file.unknown"), "bin")
	w(filepath.Join(root, ".secret"), "dot")
	w(filepath.Join(root, "back\\slash.txt"), "bs")
	w(filepath.Join(outside, "secret.txt"), "TOP SECRET")
	must(t, os.Symlink(outside, filepath.Join(root, "link")))
	must(t, os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "leak.txt")))
	must(t, os.Symlink(filepath.Join(root, "a.txt"), filepath.Join(root, "inner.txt")))
	for ext, n := range map[string]string{"css": "c", "js": "j", "mjs": "m", "json": "{}", "svg": "<svg/>", "png": "p", "jpg": "j", "gif": "g", "webp": "w", "ico": "i", "woff2": "f", "wasm": "w", "pdf": "d", "xml": "<x/>"} {
		w(filepath.Join(root, "f."+ext), n)
	}
	return root, outside
}

func rawGet(t *testing.T, port int, target string) string {
	t.Helper()
	return rawRequest(t, port, "GET "+target+" HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
}

func TestServeStaticBehaviour(t *testing.T) {
	root, _ := staticTree(t)
	port, _, _, _ := startServeWith(t, staticProgram(root, ""), vm.Options{}, vm.Permissions{Net: []string{"127.0.0.1"}, Read: []string{root}})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	c := &http.Client{Timeout: netDeadline, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	do := func(method, path string, hdr ...string) (*http.Response, string) {
		req, _ := http.NewRequest(method, base+path, nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}

	// MIME table.
	for ext, want := range map[string]string{"css": "text/css; charset=utf-8", "js": "text/javascript; charset=utf-8", "mjs": "text/javascript; charset=utf-8",
		"json": "application/json; charset=utf-8", "svg": "image/svg+xml; charset=utf-8", "png": "image/png", "jpg": "image/jpeg", "gif": "image/gif",
		"webp": "image/webp", "ico": "image/x-icon", "woff2": "font/woff2", "wasm": "application/wasm", "pdf": "application/pdf", "xml": "application/xml; charset=utf-8"} {
		if r, _ := do("GET", "/f."+ext); r.StatusCode != 200 || r.Header.Get("Content-Type") != want {
			t.Errorf("%s: %d %q want %q", ext, r.StatusCode, r.Header.Get("Content-Type"), want)
		}
	}
	if r, b := do("GET", "/page.html"); r.Header.Get("Content-Type") != "text/html; charset=utf-8" || b != "<h1>x</h1>" {
		t.Errorf("html: %v %q", r.Header, b)
	}
	if r, b := do("GET", "/a.txt"); r.Header.Get("Content-Type") != "text/plain; charset=utf-8" || b != "0123456789" || r.Header.Get("Accept-Ranges") != "bytes" || r.Header.Get("Content-Length") != "10" {
		t.Errorf("txt: %v %q", r.Header, b)
	}
	if r, _ := do("GET", "/sub/file.unknown"); r.Header.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("fallback: %q", r.Header.Get("Content-Type"))
	}

	// Index, redirect, no listing, dotfiles.
	if r, b := do("GET", "/sub/"); r.StatusCode != 200 || b != "sub index" {
		t.Errorf("index: %d %q", r.StatusCode, b)
	}
	if r, _ := do("GET", "/sub"); r.StatusCode != 301 || r.Header.Get("Location") != "/sub/" {
		t.Errorf("dir without slash: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	if r, _ := do("GET", "/sub/empty/"); r.StatusCode != 404 {
		t.Errorf("dir without index must not list: %d", r.StatusCode)
	}
	if r, _ := do("GET", "/"); r.StatusCode != 404 {
		t.Errorf("root without index.html: %d", r.StatusCode)
	}
	if r, _ := do("GET", "/.secret"); r.StatusCode != 404 {
		t.Errorf("dotfile: %d", r.StatusCode)
	}
	if r, b := do("GET", "/inner.txt"); r.StatusCode != 200 || b != "0123456789" {
		t.Errorf("symlink inside root: %d %q", r.StatusCode, b)
	}

	// Methods: others fall through (the handler's 404 here).
	if r, b := do("POST", "/a.txt"); r.StatusCode != 404 || b != "nf" {
		t.Errorf("POST: %d %q", r.StatusCode, b)
	}
	if r, b := do("HEAD", "/a.txt"); r.StatusCode != 200 || b != "" || r.Header.Get("Content-Length") != "10" {
		t.Errorf("HEAD: %d %q %v", r.StatusCode, b, r.Header)
	}

	// Validators.
	r, _ := do("GET", "/a.txt")
	etag, lm := r.Header.Get("ETag"), r.Header.Get("Last-Modified")
	// Security P2: the validator is a hash, not the raw size and mtime; nosniff is set.
	if len(etag) != len(`W/""`)+16 || strings.Contains(etag, "10-") || lm == "" || r.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("etag %q lm %q nosniff %q", etag, lm, r.Header.Get("X-Content-Type-Options"))
	}
	if r, b := do("GET", "/a.txt", "If-None-Match", etag); r.StatusCode != 304 || b != "" || r.Header.Get("ETag") != etag {
		t.Errorf("304 etag: %d %q", r.StatusCode, b)
	}
	if r, _ := do("GET", "/a.txt", "If-None-Match", `"zzz", `+etag); r.StatusCode != 304 {
		t.Errorf("304 list: %d", r.StatusCode)
	}
	if r, _ := do("GET", "/a.txt", "If-None-Match", `W/"other"`); r.StatusCode != 200 {
		t.Errorf("etag mismatch: %d", r.StatusCode)
	}
	if r, _ := do("GET", "/a.txt", "If-Modified-Since", lm); r.StatusCode != 304 {
		t.Errorf("304 date: %d", r.StatusCode)
	}
	old := time.Now().Add(-100 * 365 * 24 * time.Hour).UTC().Format(http.TimeFormat)
	if r, _ := do("GET", "/a.txt", "If-Modified-Since", old); r.StatusCode != 200 {
		t.Errorf("old date: %d", r.StatusCode)
	}
	if r, _ := do("GET", "/a.txt", "If-None-Match", `W/"nope"`, "If-Modified-Since", lm); r.StatusCode != 200 {
		t.Errorf("If-None-Match wins over If-Modified-Since: %d", r.StatusCode)
	}

	// Ranges.
	for _, tc := range []struct {
		rng, want, cr string
		code          int
	}{
		{"bytes=2-4", "234", "bytes 2-4/10", 206},
		{"bytes=7-", "789", "bytes 7-9/10", 206},
		{"bytes=-3", "789", "bytes 7-9/10", 206},
		{"bytes=5-100", "56789", "bytes 5-9/10", 206},
		{"bytes=0-0", "0", "bytes 0-0/10", 206},
		{"bytes=10-", "", "bytes */10", 416},
		{"bytes=-0", "", "bytes */10", 416},
		{"bytes=0-1,3-4", "0123456789", "", 200},
		{"bytes=a-b", "0123456789", "", 200},
		{"lines=1-2", "0123456789", "", 200},
	} {
		r, b := do("GET", "/a.txt", "Range", tc.rng)
		if r.StatusCode != tc.code || b != tc.want || r.Header.Get("Content-Range") != tc.cr {
			t.Errorf("Range %s: %d %q %q", tc.rng, r.StatusCode, b, r.Header.Get("Content-Range"))
		}
	}
	if r, b := do("GET", "/a.txt", "Range", "bytes=2-4", "If-Range", `W/"stale"`); r.StatusCode != 200 || b != "0123456789" {
		t.Errorf("If-Range stale: %d %q", r.StatusCode, b)
	}
	if r, b := do("GET", "/a.txt", "Range", "bytes=2-4", "If-Range", etag); r.StatusCode != 206 || b != "234" {
		t.Errorf("If-Range fresh: %d %q", r.StatusCode, b)
	}
	if r, b := do("HEAD", "/a.txt", "Range", "bytes=2-4"); r.StatusCode != 206 || b != "" || r.Header.Get("Content-Length") != "3" {
		t.Errorf("HEAD range: %d %v", r.StatusCode, r.Header)
	}
}

func TestServeStaticPathTraversalIsImpossible(t *testing.T) {
	root, _ := staticTree(t)
	port, _, _, _ := startServeWith(t, staticProgram(root, ""), vm.Options{}, vm.Permissions{Net: []string{"127.0.0.1"}, Read: []string{filepath.Dir(root)}})
	for _, target := range []string{
		"/../outside/secret.txt", "/%2e%2e/outside/secret.txt", "/%2E%2E/outside/secret.txt", "/.%2e/outside/secret.txt",
		"/sub/../../outside/secret.txt", "/sub/%2e%2e/%2e%2e/outside/secret.txt", "/..%2foutside%2fsecret.txt", "/%2e%2e%2foutside%2fsecret.txt",
		"/..\\outside\\secret.txt", "/%5c..%5coutside%5csecret.txt", "/a.txt%00.png", "/%00", "/a.txt\x00",
		"//outside/secret.txt", "/" + filepath.Join(filepath.Dir(root), "outside", "secret.txt"), "//" + filepath.Join(filepath.Dir(root), "outside", "secret.txt"),
		"/link/secret.txt", "/leak.txt", "/C:/Windows/win.ini", "/C%3A/x", "/a.txt::$DATA", "/%252e%252e/outside/secret.txt", "/%zz",
	} {
		got := rawGet(t, port, target)
		if strings.Contains(got, "TOP SECRET") || strings.Contains(got, " 200 ") {
			t.Errorf("%q leaked: %q", target, got)
		}
	}
	// A backslash is never a separator: the file really named back\slash.txt is refused too.
	if got := rawGet(t, port, "/back%5cslash.txt"); strings.Contains(got, " 200 ") {
		t.Errorf("backslash name served: %q", got)
	}
}

func TestServeStaticPermissionDeniedIsAnErrorNotA404(t *testing.T) {
	root, _ := staticTree(t)
	_, _, err := runNet(t, staticProgram(root, ""), allowNet("127.0.0.1"), vm.Options{})
	if err == nil || !strings.Contains(err.Error(), "read access to") || !strings.Contains(err.Error(), "denied; run with --allow-read=") {
		t.Errorf("root without --allow-read: %v", err)
	}
	// A grant for another directory is a denial too.
	_, _, err = runNet(t, staticProgram(root, ""), vm.Permissions{Net: []string{"127.0.0.1"}, Read: []string{t.TempDir()}}, vm.Options{})
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Errorf("wrong grant: %v", err)
	}
	// A missing root fails at serveStatic.
	_, _, err = runNet(t, staticProgram(filepath.Join(root, "nope"), ""), vm.Permissions{Net: []string{"127.0.0.1"}, Read: []string{root}}, vm.Options{})
	if err == nil || !strings.Contains(err.Error(), "cannot be served") {
		t.Errorf("missing root: %v", err)
	}
}

func TestServeStaticOptions(t *testing.T) {
	root, _ := staticTree(t)
	port, _, _, _ := startServeWith(t, staticProgram(root, `, { index: false, dotfiles: true, cacheControl: "public, max-age=60" }`), vm.Options{}, vm.Permissions{Net: []string{"127.0.0.1"}, Read: []string{root}})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	c := &http.Client{Timeout: netDeadline}
	r, err := c.Get(base + "/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.Header.Get("Cache-Control") != "public, max-age=60" {
		t.Errorf("cache-control: %q", r.Header.Get("Cache-Control"))
	}
	if code, _ := httpGet(c, base+"/sub/"); code != 404 {
		t.Errorf("index off: %d", code)
	}
	if code, body := httpGet(c, base+"/.secret"); code != 200 || body != "dot" {
		t.Errorf("dotfiles on: %d %q", code, body)
	}
}

func TestServeStaticStreamsLargeFileOverHTTP2(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	root := filepath.Join(dir, "www")
	must(t, os.MkdirAll(root, 0o755))
	big := strings.Repeat("0123456789abcdef", 1<<16) // 1 MiB
	must(t, os.WriteFile(filepath.Join(root, "big.txt"), []byte(big), 0o644))
	src := fmt.Sprintf(`import { serve, serveStatic } from "tsv:http"
const files = serveStatic(%q)
const s = serve({ port: 0, tls: { cert: { path: %q }, key: { path: %q } } }, async (req: Request): Promise<Response> => (await files(req)) ?? new Response("nf", { status: 404 }))
console.log("PORT", s.port)
await s.finished
`, root, pair.certPath, pair.keyPath)
	port, _, _, _ := startServeWith(t, src, vm.Options{MemoryLimit: 6 << 20}, permsFor(dir))
	c := tlsClient(pair)
	resp, err := c.Get(fmt.Sprintf("https://127.0.0.1:%d/big.txt", port))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.ProtoMajor != 2 || string(b) != big {
		t.Errorf("proto %d, %d bytes (want %d)", resp.ProtoMajor, len(b), len(big))
	}
}

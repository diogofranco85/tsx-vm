package vm_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
	"golang.org/x/net/http2"
)

// Transport tests (stage 36): TLS, HTTP/2, HTTP/3 and static files. The
// certificates are made here, self-signed, in temp dirs: no key is committed.

type testPair struct {
	certPEM, keyPEM []byte
	certPath        string
	keyPath         string
	pool            *x509.CertPool
}

func makePair(t *testing.T, dir string, notAfter time.Time) testPair {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: notAfter,
		DNSNames: []string{"localhost"},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	p := testPair{
		certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		keyPEM:  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}),
	}
	p.certPath, p.keyPath = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	must(t, os.WriteFile(p.certPath, p.certPEM, 0o600))
	must(t, os.WriteFile(p.keyPath, p.keyPEM, 0o600))
	p.pool = x509.NewCertPool()
	p.pool.AppendCertsFromPEM(p.certPEM)
	return p
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func permsFor(dir string) vm.Permissions {
	return vm.Permissions{Net: []string{"127.0.0.1"}, Read: []string{dir}}
}

const echoHandler = `
const s = serve({ port: 0, tls: { cert: { path: CERT }, key: { path: KEY } }, protocols: PROTOS }, async (req: Request): Promise<Response> => {
  if (new URL(req.url).pathname === "/stream") {
    let i = 0
    return Response.stream(async () => { i++; return i > 3 ? null : Buffer.from("chunk" + String(i) + ";") })
  }
  return new Response(req.httpVersion + " " + req.url.slice(0, 8) + " " + req.method)
})
console.log("PORT", s.port)
await s.finished
`

func tlsProgram(pair testPair, protos string) string {
	r := strings.NewReplacer("CERT", fmt.Sprintf("%q", pair.certPath), "KEY", fmt.Sprintf("%q", pair.keyPath), "PROTOS", protos)
	return `import { serve } from "tsv:http"
` + r.Replace(echoHandler)
}

func TestServeHTTP2OverTLSAndHTTP1Fallback(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	port, _, errOut, wait := startServeWith(t, tlsProgram(pair, `["http/1.1", "h2"]`), vm.Options{}, permsFor(dir))
	base := fmt.Sprintf("https://127.0.0.1:%d", port)

	h2 := &http.Client{Timeout: netDeadline, Transport: &http2.Transport{TLSClientConfig: &tls.Config{RootCAs: pair.pool}}}
	if code, body := httpGet(h2, base+"/x"); code != 200 || body != "2 https:// GET" {
		t.Errorf("h2: %d %q", code, body)
	}
	if code, body := httpGet(h2, base+"/stream"); code != 200 || body != "chunk1;chunk2;chunk3;" {
		t.Errorf("h2 stream: %d %q", code, body)
	}
	h1 := &http.Client{Timeout: netDeadline, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pair.pool, NextProtos: []string{"http/1.1"}}}}
	if code, body := httpGet(h1, base+"/x"); code != 200 || body != "1.1 https:// GET" {
		t.Errorf("h1 over tls: %d %q", code, body)
	}
	// Default Go client negotiates h2 by itself.
	def := &http.Client{Timeout: netDeadline, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pair.pool}, ForceAttemptHTTP2: true}}
	resp, err := def.Get(base + "/x")
	if err != nil || resp.ProtoMajor != 2 {
		t.Errorf("ALPN did not pick h2: %v %v", err, resp)
	}
	if resp != nil {
		resp.Body.Close()
	}
	_, _ = errOut, wait
}

func TestServeH2CHEADAndKeepAlive(t *testing.T) {
	src := `import { serve } from "tsv:http"
const s = serve({ port: 0, h2c: true }, (req: Request): Response => new Response(req.httpVersion + ":" + req.method))
console.log("PORT", s.port)
await s.finished
`
	port, _, _, _ := startServe(t, src, vm.Options{})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	h2c := &http.Client{Timeout: netDeadline, Transport: &http2.Transport{AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, n, a string, _ *tls.Config) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, n, a)
		}}}
	if code, body := httpGet(h2c, base+"/"); code != 200 || body != "2:GET" {
		t.Errorf("h2c: %d %q", code, body)
	}
	// HTTP/1.1 still works on the same port, and keeps its connection alive.
	conns := 0
	tr := &http.Transport{DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
		conns++
		return (&net.Dialer{}).DialContext(ctx, n, a)
	}}
	h1 := &http.Client{Timeout: netDeadline, Transport: tr}
	for i := 0; i < 3; i++ {
		if code, body := httpGet(h1, base+"/"); code != 200 || body != "1.1:GET" {
			t.Errorf("h1: %d %q", code, body)
		}
	}
	if conns != 1 {
		t.Errorf("keep-alive: %d connections for 3 requests", conns)
	}
	resp, err := h1.Head(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(b) != 0 || resp.Header.Get("Content-Length") != "8" {
		t.Errorf("HEAD: %d %q %v", resp.StatusCode, b, resp.Header)
	}
	// Chunked: a streamed response carries no length.
}

func TestServeTLSErrors(t *testing.T) {
	dir := t.TempDir()
	good := makePair(t, dir, time.Now().Add(time.Hour))
	must(t, os.MkdirAll(filepath.Join(dir, "x"), 0o755))
	must(t, os.MkdirAll(filepath.Join(dir, "o"), 0o755))
	other := makePair(t, filepath.Join(dir, "o"), time.Now().Add(time.Hour))
	expired := makePair(t, filepath.Join(dir, "x"), time.Now().Add(-time.Minute))
	bad := filepath.Join(dir, "bad.pem")
	must(t, os.WriteFile(bad, []byte("not a pem"), 0o600))
	prog := func(opts string) string {
		return `import { serve } from "tsv:http"
serve({ port: 0, ` + opts + ` }, (req: Request): Response => new Response("x"))
`
	}
	path := func(p string) string { return fmt.Sprintf("{ path: %q }", p) }
	cases := []struct{ name, opts, want string }{
		{"bad cert", "tls: { cert: " + path(bad) + ", key: " + path(good.keyPath) + " }", "invalid tls.cert / tls.key"},
		{"missing file", "tls: { cert: " + path(filepath.Join(dir, "nope.pem")) + ", key: " + path(good.keyPath) + " }", "cannot read tls.cert"},
		{"key mismatch", "tls: { cert: " + path(good.certPath) + ", key: " + path(other.keyPath) + " }", "private key does not match public key"},
		{"expired", "tls: { cert: " + path(expired.certPath) + ", key: " + path(expired.keyPath) + " }", "tls.cert expired"},
		{"h3 without tls", `protocols: ["http/1.1", "h3"]`, "HTTP/3 needs a certificate"},
		{"h2 without tls", `protocols: ["http/1.1", "h2"]`, "HTTP/2 needs tls, or h2c: true"},
		{"h3 only", "tls: { cert: " + path(good.certPath) + ", key: " + path(good.keyPath) + " }, protocols: [\"h3\"]", "protocols needs"},
		{"h2c with tls", "h2c: true, tls: { cert: " + path(good.certPath) + ", key: " + path(good.keyPath) + " }", "h2c is cleartext"},
		{"ambiguous string", `tls: { cert: ` + fmt.Sprintf("%q", good.certPath) + `, key: ` + fmt.Sprintf("%q", good.keyPath) + ` }`, "is a string that is not PEM"},
		{"min version", "tls: { cert: " + path(good.certPath) + ", key: " + path(good.keyPath) + ", minVersion: \"1.2\" }, h2c: true", "h2c is cleartext"},
	}
	for _, c := range cases {
		_, _, err := runNet(t, prog(c.opts), permsFor(dir), vm.Options{})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

func TestServeTLSPemContentsAndMinVersion(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	src := fmt.Sprintf(`import { serve } from "tsv:http"
const s = serve({ port: 0, tls: { cert: %s, key: %s, minVersion: "1.3" } }, (req: Request): Response => new Response("pem"))
console.log("PORT", s.port, s.scheme)
await s.finished
`, "`"+string(pair.certPEM)+"`", "`"+string(pair.keyPEM)+"`")
	// Only net: contents need no --allow-read.
	port, _, _, _ := startServeWith(t, src, vm.Options{}, allowNet("127.0.0.1"))
	base := fmt.Sprintf("https://127.0.0.1:%d/", port)
	c12 := &http.Client{Timeout: netDeadline, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pair.pool, MaxVersion: tls.VersionTLS12}}}
	if _, err := c12.Get(base); err == nil {
		t.Error("a TLS 1.2 client should be refused with minVersion 1.3")
	}
	c13 := &http.Client{Timeout: netDeadline, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pair.pool}}}
	if code, body := httpGet(c13, base); code != 200 || body != "pem" {
		t.Errorf("%d %q", code, body)
	}
}

func TestServeTLSPermissions(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	src := tlsProgram(pair, `["http/1.1", "h2"]`)
	_, _, err := runNet(t, src, allowNet("127.0.0.1"), vm.Options{})
	if err == nil || !strings.Contains(err.Error(), "read access to") || !strings.Contains(err.Error(), "--allow-read=") {
		t.Errorf("cert files without --allow-read: %v", err)
	}
	src3 := tlsProgram(pair, `["http/1.1", "h3"]`)
	_, _, err = runNet(t, src3, vm.Permissions{Net: []string{"127.0.0.1:0"}, Read: []string{dir}}, vm.Options{})
	if err == nil || !strings.Contains(err.Error(), "UDP for HTTP/3") {
		t.Errorf("udp denial: %v", err)
	}
}

func TestFetchTLSCAAndHTTP2(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "proto %d", r.ProtoMajor) })}
	ln := tlsLoopback(t, srv, pair)
	url := "https://127.0.0.1:" + ln
	perms := permsFor(dir)
	for name, ca := range map[string]string{"path": fmt.Sprintf("{ path: %q }", pair.certPath), "contents": "`" + string(pair.certPEM) + "`"} {
		src := fmt.Sprintf(`import { fetch } from "tsv:http"
async function main(): Promise<void> {
  const r = await fetch(%q, { tls: { ca: %s } })
  console.log(r.status, await r.text())
}
main()
`, url, ca)
		out, errOut, err := runNet(t, src, perms, vm.Options{})
		if err != nil || out != "200 proto 2\n" {
			t.Errorf("%s: %q %q %v", name, out, errOut, err)
		}
	}
	src := fmt.Sprintf(`import { fetch } from "tsv:http"
async function main(): Promise<void> {
  try { await fetch(%q); console.log("no error") } catch (e) { console.log(e instanceof Error ? e.message : "?") }
}
main()
`, url)
	out, _, err := runNet(t, src, perms, vm.Options{})
	if err != nil || out != "fetch failed\n" {
		t.Errorf("untrusted self-signed must fail: %q %v", out, err)
	}
}

func tlsLoopback(t *testing.T, srv *http.Server, pair testPair) string {
	t.Helper()
	cert, err := tls.X509KeyPair(pair.certPEM, pair.keyPEM)
	must(t, err)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2", "http/1.1"}})
	must(t, err)
	srv.TLSConfig = &tls.Config{}
	must(t, http2.ConfigureServer(srv, nil))
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	_, port, _ := splitAddr(ln.Addr().String())
	return port
}

var _ = io.EOF

func splitAddr(a string) (string, string, error) {
	i := strings.LastIndex(a, ":")
	return a[:i], a[i+1:], nil
}

func tlsClient(p testPair) *http.Client {
	return &http.Client{Timeout: netDeadline, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: p.pool}, ForceAttemptHTTP2: true}}
}

const routerProgram = `import { http } from "tsv:http"
http.get("/u/:id", (c) => c.text(c.req.httpVersion + " " + c.params.id))
http.query("/q", async (c) => c.text("query " + await c.req.text()))
const s = http.listen({ port: 0, tls: { cert: { path: CERT }, key: { path: KEY } } })
console.log("PORT", s.port)
await s.finished
`

func TestRouterOverTLSHTTP2AndQuery(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	src := strings.NewReplacer("CERT", fmt.Sprintf("%q", pair.certPath), "KEY", fmt.Sprintf("%q", pair.keyPath)).Replace(routerProgram)
	port, _, _, _ := startServeWith(t, src, vm.Options{}, permsFor(dir))
	base := fmt.Sprintf("https://127.0.0.1:%d", port)
	h2 := &http.Client{Timeout: netDeadline, Transport: &http2.Transport{TLSClientConfig: &tls.Config{RootCAs: pair.pool}}}
	if code, body := httpGet(h2, base+"/u/7"); code != 200 || body != "2 7" {
		t.Errorf("h2 route: %d %q", code, body)
	}
	h1 := &http.Client{Timeout: netDeadline, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pair.pool, NextProtos: []string{"http/1.1"}}}}
	if code, body := httpGet(h1, base+"/u/8"); code != 200 || body != "1.1 8" {
		t.Errorf("h1 route: %d %q", code, body)
	}
	for name, c := range map[string]*http.Client{"h2": h2, "h1": h1} {
		req, _ := http.NewRequest("QUERY", base+"/q", strings.NewReader("find"))
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("%s QUERY: %v", name, err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || string(b) != "query find" {
			t.Errorf("%s QUERY: %d %q", name, resp.StatusCode, b)
		}
	}
}

// CVE-2025-22871: before Go 1.23.8/1.24.2 net/http accepted a bare LF after a
// chunk extension, which lets a proxy and the server disagree about where a
// request ends (request smuggling). The server must refuse it. This catches a
// toolchain downgrade.
func TestServeRejectsBareLFChunkExtension(t *testing.T) {
	src := `import { serve } from "tsv:http"
const s = serve({ port: 0 }, async (req: Request): Promise<Response> => new Response("ok:" + (await req.text())))
console.log("PORT", s.port)
await s.finished
`
	port, _, _, _ := startServe(t, src, vm.Options{})
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), netDeadline)
	must(t, err)
	defer c.Close()
	c.SetDeadline(time.Now().Add(netDeadline))
	fmt.Fprint(c, "POST / HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n5;x\nhello\r\n0\r\n\r\n")
	got, _ := io.ReadAll(c) // a refused request gets a 400 or a closed connection
	if strings.HasPrefix(string(got), "HTTP/1.1 200") || strings.Contains(string(got), "ok:hello") {
		t.Errorf("bare-LF chunk extension accepted: %q", got)
	}
}

//go:build !noquic

package vm_test

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
	"github.com/quic-go/quic-go/http3"
)

func TestServeHTTP3AltSvcAndStreaming(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	port, _, errOut, wait := startServeWith(t, tlsProgram(pair, `["http/1.1", "h2", "h3"]`), vm.Options{}, permsFor(dir))
	base := fmt.Sprintf("https://127.0.0.1:%d", port)

	h1 := &http.Client{Timeout: netDeadline, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pair.pool}, ForceAttemptHTTP2: true}}
	resp, err := h1.Get(base + "/x")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("Alt-Svc"); got != fmt.Sprintf(`h3=":%d"; ma=2592000`, port) {
		t.Errorf("Alt-Svc = %q", got)
	}
	rt := &http3.Transport{TLSClientConfig: &tls.Config{RootCAs: pair.pool}}
	defer rt.Close()
	h3 := &http.Client{Timeout: netDeadline, Transport: rt}
	if code, body := httpGet(h3, base+"/x"); code != 200 || body != "3 https:// GET" {
		t.Errorf("h3: %d %q", code, body)
	}
	if code, body := httpGet(h3, base+"/stream"); code != 200 || body != "chunk1;chunk2;chunk3;" {
		t.Errorf("h3 stream: %d %q", code, body)
	}
	r3, err := h3.Get(base + "/x")
	if err != nil {
		t.Fatal(err)
	}
	r3.Body.Close()
	if r3.Header.Get("Alt-Svc") != "" {
		t.Errorf("an h3 response should not advertise h3: %q", r3.Header.Get("Alt-Svc"))
	}
	_, _ = errOut, wait
}

// Security P3: HTTP/3 honors headersTimeout/bodyTimeout (a stalled upload is
// cut) and a shutdown does not wait forever for it.
func TestServeHTTP3BodyStallIsCutAndShutdownEnds(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	src := fmt.Sprintf(`import { serve, Server } from "tsv:http"
const refs: Server[] = []
const s = serve({ port: 0, protocols: ["http/1.1", "h3"], bodyTimeout: 300, idleTimeout: 1000, tls: { cert: { path: %q }, key: { path: %q } } }, async (req: Request): Promise<Response> => {
  if (new URL(req.url).pathname === "/quit") { refs[0].close(); return new Response("bye") }
  try { return new Response("got " + String((await req.text()).length)) } catch (e) { return new Response("cut", { status: 408 }) }
})
refs.push(s)
console.log("PORT", s.port)
await s.finished
`, pair.certPath, pair.keyPath)
	port, _, _, wait := startServeWith(t, src, vm.Options{}, permsFor(dir))
	base := fmt.Sprintf("https://127.0.0.1:%d", port)
	rt := &http3.Transport{TLSClientConfig: &tls.Config{RootCAs: pair.pool}}
	defer rt.Close()
	h3 := &http.Client{Timeout: netDeadline, Transport: rt}
	pr, pw := io.Pipe()
	go func() { pw.Write([]byte("abc")) }() // then nothing: a stalled upload
	start := time.Now()
	req, _ := http.NewRequest("POST", base+"/up", pr)
	resp, err := h3.Do(req)
	if err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 408 || string(b) != "cut" {
			t.Errorf("stalled h3 upload: %d %q", resp.StatusCode, b)
		}
	} else if time.Since(start) > 5*time.Second {
		t.Errorf("stalled h3 upload was not cut: %v after %v", err, time.Since(start))
	}
	pw.Close()
	if code, body := httpGet(h3, base+"/quit"); code != 200 {
		t.Errorf("quit: %d %s", code, body)
	}
	st := time.Now()
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	if time.Since(st) > 5*time.Second {
		t.Errorf("shutdown took %v", time.Since(st))
	}
}

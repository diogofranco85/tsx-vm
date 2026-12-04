//go:build !noquic

package vm_test

import (
	"crypto/tls"
	"fmt"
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
	rt := &http3.RoundTripper{TLSClientConfig: &tls.Config{RootCAs: pair.pool}}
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

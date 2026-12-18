package vm_test

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
)

// TLS sockets (stage 31): connect({ tls }), startTls upgrade, certificate
// failures, servername and a TLS listener. Certificates are made per test.

// tlsEcho serves "hello" after the handshake. With upgrade, it first reads
// "SSL?" in clear and answers "S", as a Postgres server does.
func tlsEcho(t *testing.T, pair testPair, upgrade bool, sni chan<- string) string {
	t.Helper()
	cert, err := tls.X509KeyPair(pair.certPEM, pair.keyPEM)
	must(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { ln.Close() })
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2", "pg"},
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			if sni != nil {
				sni <- h.ServerName
			}
			return nil, nil
		}}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if upgrade {
					b := make([]byte, 4)
					if _, err := io.ReadFull(c, b); err != nil || string(b) != "SSL?" {
						return
					}
					c.Write([]byte("S"))
				}
				tc := tls.Server(c, cfg)
				if tc.Handshake() != nil {
					return
				}
				tc.Write([]byte("hello"))
				io.Copy(io.Discard, tc)
			}()
		}
	}()
	return ln.Addr().String()
}

func tlsRun(t *testing.T, dir, body string) (string, string, error) {
	t.Helper()
	return runNet(t, `import { connect, listen, TlsOptions, Socket, ConnectOptions } from "tsv:net"
function txt(d: Uint8Array | null): string { return d === null ? "<eof>" : new TextDecoder().decode(d) }
async function recv(s: Socket): Promise<string> { return txt(await s.read()) }
async function main(): Promise<void> {
`+body+`
}
await main()`, permsFor(dir), vm.Options{})
}

func portOf(addr string) string { return addr[strings.LastIndex(addr, ":")+1:] }

func TestNetConnectTLS(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	sni := make(chan string, 4)
	port := portOf(tlsEcho(t, pair, false, sni))
	out, errOut, err := tlsRun(t, dir, fmt.Sprintf(`
  const s = await connect({ host: "localhost", port: %s, tls: { ca: { path: %q }, alpn: ["pg"] } })
  const d = await s.read()
  console.log(txt(d), s.encrypted, s.alpnProtocol, (s.getPeerCertificate()?.subject.CN ?? "none"))
  s.close()
  // an IP: no SNI, checked against the IP SANs
  const ip = await connect({ host: "127.0.0.1", port: %s, tls: { ca: { path: %q } } })
  console.log(ip.encrypted)
  ip.close()
`, port, pair.certPath, port, pair.certPath))
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if out != "hello true pg localhost\ntrue\n" {
		t.Fatalf("out = %q", out)
	}
	if got := <-sni; got != "localhost" {
		t.Fatalf("SNI = %q", got)
	}
	if got := <-sni; got != "" {
		t.Fatalf("SNI for an IP = %q, want none", got)
	}
}

func TestNetStartTLSUpgrade(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	port := portOf(tlsEcho(t, pair, true, nil))
	out, errOut, err := tlsRun(t, dir, fmt.Sprintf(`
  const s = await connect({ host: "127.0.0.1", port: %s })
  console.log(s.encrypted)
  await s.write("SSL?")
  const r = await s.read()
  console.log(txt(r))
  await s.startTls({ ca: { path: %q }, servername: "localhost" })
  const d = await s.read()
  console.log(txt(d), s.encrypted, s.tlsVersion)
  try { await s.startTls() } catch (e) { console.log(e.name) }
  s.close()
`, port, pair.certPath))
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if !strings.HasPrefix(out, "false\nS\nhello true TLS 1.3\nNetError") {
		t.Fatalf("out = %q", out)
	}
}

func TestNetTLSErrors(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	expired := makePair(t, t.TempDir(), time.Now().Add(-time.Minute))
	other := makePair(t, t.TempDir(), time.Now().Add(time.Hour))
	good := portOf(tlsEcho(t, pair, false, nil))
	old := portOf(tlsEcho(t, expired, false, nil))
	out, errOut, err := tlsRun(t, dir, fmt.Sprintf(`
  async function code(o: ConnectOptions): Promise<string> {
    try { (await connect(o)).close(); return "ok" } catch (e) { return e instanceof NetError ? e.code : e.name }
  }
  console.log(await code({ host: "localhost", port: %[1]s, tls: true }))
  console.log(await code({ host: "localhost", port: %[1]s, tls: { ca: %[2]q } }))
  console.log(await code({ host: "localhost", port: %[1]s, tls: { ca: %[3]q } }))
  console.log(await code({ host: "localhost", port: %[1]s, tls: { ca: %[2]q, servername: "other.example" } }))
  console.log(await code({ host: "localhost", port: %[4]s, tls: { ca: %[5]q } }))
  console.log(await code({ host: "localhost", port: %[1]s, tls: { rejectUnauthorized: false } }))
`, good, string(pair.certPEM), string(other.certPEM), old, string(expired.certPEM)))
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	want := "DEPTH_ZERO_SELF_SIGNED_CERT\nok\nDEPTH_ZERO_SELF_SIGNED_CERT\nERR_TLS_CERT_ALTNAME_INVALID\nCERT_HAS_EXPIRED\nok\n"
	if out != want {
		t.Fatalf("out =\n%s\nwant\n%s", out, want)
	}
}

func TestNetTLSPermissions(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	port := portOf(tlsEcho(t, pair, false, nil))
	// no --allow-read: the CA file is refused; no --allow-net: the host is.
	_, _, err := runNet(t, fmt.Sprintf(`import { connect } from "tsv:net"
await connect({ host: "127.0.0.1", port: %s, tls: { ca: { path: %q } } })`, port, pair.certPath), vm.Permissions{Net: []string{"127.0.0.1"}}, vm.Options{})
	if err == nil || !strings.Contains(err.Error(), "read") {
		t.Fatalf("err = %v, want a read denial", err)
	}
	_, _, err = runNet(t, fmt.Sprintf(`import { connect } from "tsv:net"
await connect({ host: "127.0.0.1", port: %s, tls: true })`, port), vm.Permissions{}, vm.Options{})
	if err == nil || !strings.Contains(err.Error(), "net") {
		t.Fatalf("err = %v, want a net denial", err)
	}
}

func TestNetTLSListener(t *testing.T) {
	dir := t.TempDir()
	pair := makePair(t, dir, time.Now().Add(time.Hour))
	out, errOut, err := tlsRun(t, dir, fmt.Sprintf(`
  const l = listen({ tls: { cert: { path: %q }, key: { path: %q } } })
  async function serve(): Promise<void> {
    const c0 = await l.accept()
    if (c0 === null) { return }
    const c = c0
    const d = await c.read()
    await c.write("echo:" + txt(d))
    console.log("server", c.encrypted)
    c.close()
  }
  const p = serve()
  const s = await connect({ host: "127.0.0.1", port: l.port, tls: { ca: { path: %q } } })
  await s.write("hi")
  console.log(await recv(s), s.encrypted)
  await p
  s.close()
  l.close()
`, pair.certPath, pair.keyPath, pair.certPath))
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if out != "echo:hi true\nserver true\n" && out != "server true\necho:hi true\n" {
		t.Fatalf("out = %q", out)
	}
}

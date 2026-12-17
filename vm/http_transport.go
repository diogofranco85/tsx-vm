package vm

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

// The HTTP transports (stage 36): TLS with certificates, HTTP/2 (ALPN and
// cleartext h2c) and HTTP/3 over QUIC. All of them sit under the same
// httpServer.ServeHTTP, so a handler cannot tell which one carried a request
// except through Request.httpVersion. The build tag `noquic` replaces
// HTTP/3 by a clear error (http3.go / http3_stub.go).
//
// Certificates are read here, on the VM's turn, through Host.CheckPath: a
// native never opens a file the gate has not seen.

const (
	protoH1 = "http/1.1"
	protoH2 = "h2"
	protoH3 = "h3"
)

// serveConfig is what serve(options) asked for, validated.
type serveConfig struct {
	tls        *tls.Config // nil: cleartext
	h1, h2, h3 bool
	h2c        bool
	limits     serveLimits
}

// serveLimits are the DoS bounds of a server (security P0-B). Defaults apply
// when serve() passes 0; math.Inf(1) lifts a bound.
type serveLimits struct {
	maxBody    int64 // request body bytes; < 0: unlimited
	maxHeader  int   // request line + headers, bytes
	headersTO  time.Duration
	idleTO     time.Duration // keep-alive connections, and HTTP/2 and HTTP/3 idle
	bodyTO     time.Duration // longest wait for the next piece of a request body; 0: none
	maxStreams uint32
	maxConns   int // open TCP connections (HTTP/3: requests in flight); 0: no cap
}

const (
	defMaxBody   = 10 << 20
	defMaxHeader = 64 << 10
	defHeadersTO = 10 * time.Second
	defIdleTO    = 60 * time.Second
	defBodyTO    = 30 * time.Second
	defStreams   = 100
	defMaxConns  = 10000
)

// limitArg reads one numeric limit: 0 is "default", +Inf is "no limit",
// anything else must be a positive finite number.
func limitArg(name string, v Value, def float64) (float64, error) {
	n := asNum(v)
	switch {
	case n == 0:
		return def, nil
	case math.IsInf(n, 1):
		return -1, nil
	case n < 0 || math.IsNaN(n) || math.IsInf(n, -1):
		return 0, serveErr("%s must be a positive number or Infinity, found %v", name, n)
	}
	return n, nil
}

func parseLimits(a []Value) (serveLimits, error) {
	var l serveLimits
	vals := [4]float64{}
	for i, d := range [4]struct {
		name string
		def  float64
	}{{"maxBodySize", defMaxBody}, {"maxHeaderSize", defMaxHeader}, {"headersTimeout", float64(defHeadersTO / time.Millisecond)}, {"idleTimeout", float64(defIdleTO / time.Millisecond)}} {
		v, err := limitArg(d.name, a[i], d.def)
		if err != nil {
			return l, err
		}
		vals[i] = v
	}
	bt, err := limitArg("bodyTimeout", a[4], float64(defBodyTO/time.Millisecond))
	if err != nil {
		return l, err
	}
	l.maxBody = int64(math.Min(vals[0], 1<<62))
	if vals[0] < 0 {
		l.maxBody = -1
	}
	l.maxHeader = int(math.Min(vals[1], 1<<30))
	if vals[1] < 0 {
		l.maxHeader = 1 << 30
	}
	l.headersTO, l.idleTO, l.bodyTO = msDur(vals[2]), msDur(vals[3]), msDur(bt)
	mc, err := limitArg("maxConnections", a[5], defMaxConns)
	if err != nil {
		return l, err
	}
	if mc > 1<<30 {
		mc = 0
	}
	l.maxConns = int(max(mc, 0))
	l.maxStreams = defStreams
	return l, nil
}

// msDur converts milliseconds to a Duration; negative (no limit) is 0, which
// net/http reads as no timeout.
func msDur(ms float64) time.Duration {
	if ms < 0 {
		return 0
	}
	// Beyond ~146 years the product overflows int64 (a wrapped value would
	// expire at once); clamp.
	if ns := ms * float64(time.Millisecond); ns < 1<<62 {
		return time.Duration(ns)
	}
	return 1 << 62
}

// serveErr is the error serve() throws for a bad option.
func serveErr(format string, args ...any) error {
	return plainError(KindError, "serve: "+format, args...)
}

// readPEM is the PEM of a tls option: the text itself, or the file at path,
// read through the permission gate.
func (h *Host) readPEM(what, text, path string) ([]byte, error) {
	if text != "" {
		return []byte(text), nil
	}
	if path == "" {
		return nil, serveErr("%s is empty", what)
	}
	if err := h.CheckPath(false, path); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(h.resolvePath(path))
	if err != nil {
		return nil, serveErr("cannot read %s: %v", what, errors.Unwrap(err))
	}
	return b, nil
}

// loadPair parses a certificate and key and checks them: they must match and
// the certificate must be valid now.
func (h *Host) loadPair(certPEM, certPath, keyPEM, keyPath string) (tls.Certificate, error) {
	var zero tls.Certificate
	cert, err := h.readPEM("tls.cert", certPEM, certPath)
	if err != nil {
		return zero, err
	}
	key, err := h.readPEM("tls.key", keyPEM, keyPath)
	if err != nil {
		return zero, err
	}
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return zero, serveErr("invalid tls.cert / tls.key: %v", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return zero, serveErr("invalid tls.cert: %v", err)
	}
	now := h.timeNow()
	if now.After(leaf.NotAfter) {
		return zero, serveErr("tls.cert expired on %s", leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	if now.Before(leaf.NotBefore) {
		return zero, serveErr("tls.cert is not valid before %s", leaf.NotBefore.UTC().Format(time.RFC3339))
	}
	return pair, nil
}

func (h *Host) timeNow() time.Time { return time.Now() }

// parseServeConfig reads Http.serve's arguments after host and port:
// tlsOn, certPem, certPath, keyPem, keyPath, minVersion, protocols, h2c,
// maxBodySize, maxHeaderSize, headersTimeout, idleTimeout, bodyTimeout, maxConnections.
func (h *Host) parseServeConfig(a []Value) (serveConfig, error) {
	var c serveConfig
	tlsOn, h2c := asBool(a[0]), asBool(a[7])
	protos := stringsOf(a[6])
	c.h2c = h2c
	var err error
	if c.limits, err = parseLimits(a[8:14]); err != nil {
		return c, err
	}
	if len(protos) == 0 {
		protos = []string{protoH1}
		if tlsOn || h2c {
			protos = append(protos, protoH2)
		}
	}
	for _, p := range protos {
		switch p {
		case protoH1:
			c.h1 = true
		case protoH2:
			c.h2 = true
		case protoH3:
			c.h3 = true
		default:
			return c, serveErr("unknown protocol %q in protocols (use %q, %q or %q)", p, protoH1, protoH2, protoH3)
		}
	}
	if !c.h1 && !c.h2 {
		return c, serveErr("protocols needs %q or %q besides %q: clients find HTTP/3 through the Alt-Svc header of a TCP connection", protoH1, protoH2, protoH3)
	}
	if h2c && tlsOn {
		return c, serveErr("h2c is cleartext HTTP/2 and cannot be combined with tls")
	}
	if h2c && !c.h2 {
		return c, serveErr("h2c needs %q in protocols", protoH2)
	}
	if !tlsOn {
		if c.h3 {
			return c, serveErr("protocols includes %q but there is no tls option: HTTP/3 needs a certificate (tls: { cert, key })", protoH3)
		}
		if c.h2 && !h2c {
			return c, serveErr("protocols includes %q but there is no tls option: HTTP/2 needs tls, or h2c: true for cleartext HTTP/2", protoH2)
		}
		return c, nil
	}
	pair, err := h.loadPair(asStr(a[1]), asStr(a[2]), asStr(a[3]), asStr(a[4]))
	if err != nil {
		return c, err
	}
	min := uint16(tls.VersionTLS12)
	switch v := asStr(a[5]); v {
	case "", "1.2":
	case "1.3":
		min = tls.VersionTLS13
	default:
		return c, serveErr("tls.minVersion must be \"1.2\" or \"1.3\", found %q", v)
	}
	c.tls = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: min}
	if c.h2 {
		c.tls.NextProtos = append(c.tls.NextProtos, protoH2)
	}
	if c.h1 {
		c.tls.NextProtos = append(c.tls.NextProtos, protoH1)
	} else {
		// Without http/1.1, a client that negotiated no protocol is refused.
		c.tls.VerifyConnection = func(cs tls.ConnectionState) error {
			if cs.NegotiatedProtocol == "" {
				return errors.New("this server speaks only HTTP/2 and HTTP/3: the client must offer h2 through ALPN")
			}
			return nil
		}
	}
	return c, nil
}

// listenServe opens the TCP listener of a server and, for HTTP/3, the UDP
// socket on the same port. A port the OS picked may be taken on UDP: it tries
// again a few times.
func (m *Machine) listenServe(host string, port int, c serveConfig, s *httpServer) (net.Listener, error) {
	for attempt := 0; ; attempt++ {
		ln, err := m.listenTCP(host, port)
		if err != nil {
			return nil, netErr(err, "listen "+net.JoinHostPort(host, strconv.Itoa(port)))
		}
		if !c.h3 {
			return ln, nil
		}
		_, ps, _ := net.SplitHostPort(ln.Addr().String())
		real, _ := strconv.Atoi(ps)
		if v, _ := m.host.CheckNet(true, host, real); v != netAllowed {
			ln.Close()
			return nil, m.host.denied("net", fmt.Sprintf("%q (listen, UDP for HTTP/3)", net.JoinHostPort(host, ps)), "--allow-net="+net.JoinHostPort(host, ps)+" (it covers TCP and UDP)")
		}
		if err := startH3(s, host, real, c.tls, c.limits, m.sharePorts()); err != nil {
			ln.Close()
			if port == 0 && attempt < 8 {
				continue
			}
			return nil, netErr(err, "listen udp "+net.JoinHostPort(host, ps))
		}
		return ln, nil
	}
}

// serveTCP runs the TCP side: cleartext (with optional h2c) or TLS.
func serveTCP(s *httpServer, ln net.Listener, c serveConfig) {
	s.srv.Handler = s
	ln = capListener(ln, c.limits.maxConns)
	if c.tls == nil {
		if c.h2c {
			// Prior-knowledge h2c only (security P3): x/net's h2c.NewHandler
			// also takes "Upgrade: h2c" and reads that request's body before
			// our handler, past maxBodySize and bodyTimeout. Here an Upgrade
			// request is plain HTTP/1.1 and every limit applies.
			s.srv.HTTP2 = &http.HTTP2Config{MaxConcurrentStreams: int(c.limits.maxStreams)}
			s.srv.Protocols = new(http.Protocols)
			s.srv.Protocols.SetHTTP1(true)
			s.srv.Protocols.SetUnencryptedHTTP2(true)
		}
		go s.srv.Serve(ln)
		return
	}
	s.srv.HTTP2 = &http.HTTP2Config{MaxConcurrentStreams: int(c.limits.maxStreams)}
	if !c.h2 {
		s.srv.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){} // no HTTP/2
	}
	go s.srv.Serve(tls.NewListener(ln, c.tls))
}

// httpVersionOf names the protocol of a request: "1.1", "2" or "3".
func httpVersionOf(r *http.Request) string {
	if r.ProtoMajor >= 2 {
		return strconv.Itoa(r.ProtoMajor)
	}
	return "1.1"
}

// caPool builds the roots fetch trusts from PEM text or a file (read through
// the gate); empty text and path mean the system roots.
func (h *Host) caPool(text, path string) (*x509.CertPool, error) {
	if text == "" && path == "" {
		return nil, nil
	}
	pem, err := h.readPEM("tls.ca", text, path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, plainError(KindError, "fetch: tls.ca holds no PEM certificate")
	}
	return pool, nil
}

// altSvcFor is the Alt-Svc value that advertises HTTP/3 on port.
func altSvcFor(port int) string {
	return fmt.Sprintf(`h3=":%d"; ma=2592000`, port)
}

// capListener holds Accept while n connections are open (n <= 0: no cap), so
// a flood of idle connections cannot exhaust the file descriptors (security
// P3). The excess waits in the kernel's accept queue.
func capListener(ln net.Listener, n int) net.Listener {
	if n <= 0 {
		return ln
	}
	return &cappedListener{Listener: ln, sem: make(chan struct{}, n)}
}

type cappedListener struct {
	net.Listener
	sem chan struct{}
}

func (l *cappedListener) Accept() (net.Conn, error) {
	l.sem <- struct{}{}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.sem
		return nil, err
	}
	return &cappedConn{Conn: c, release: func() { <-l.sem }}, nil
}

type cappedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *cappedConn) Close() error {
	c.once.Do(c.release)
	return c.Conn.Close()
}

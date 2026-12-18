package vm

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Network natives (stage 16b): TCP sockets (Net.*) and the HTTP wire (Http.*,
// in http.go). Everything follows the rules of the async natives
// (spec/concurrency.md section 5): a native never blocks and never calls back
// into the interpreter; blocking work runs on a goroutine that touches no VM
// value and posts a completion, and the table of handles below is only ever
// read or written on the scheduler's turn. The VM sees a socket as a number.
//
// Every operation that reaches the network passes Host.CheckNet, the single
// gate, before any socket is created.

// localGrace is how long the loop waits, when every pending operation is a
// read from a peer inside this same program, before it calls that a
// deadlock: bytes the peer already wrote are in the kernel and arrive within
// microseconds, so this only delays reporting a real deadlock.
const localGrace = 100 * time.Millisecond

// readChunk is the most one read hands the program at a time.
const readChunk = 64 << 10

type sock struct {
	conn net.Conn
	// local is the address this end is bound to, remembered for the table of
	// local addresses (a closed conn no longer reports it).
	local string
}

type listener struct {
	ln     net.Listener
	addrs  []string
	closed bool
}

// netState is the VM's table of open network handles. Open ones are in it for
// as long as they live; a closed one is removed at once, so nothing keeps it
// (or the memory it pointed to) from being collected.
type netState struct {
	ctx    context.Context
	cancel context.CancelFunc
	nextID int
	conns  map[int]*sock
	lns    map[int]*listener
	// streams are the bodies being read (fetch responses, server requests).
	streams map[int]io.ReadCloser
	servers map[int]*httpServer
	reqs    map[int]*httpReq
	// addrs counts the addresses this program owns, to tell a read whose
	// peer is in this same program from one that waits for the outside.
	addrs map[string]int
	// held keeps the program's own object for each open handle (a Socket, a
	// Listener, a Server), so an open one is a GC root until it is closed and
	// a closed one becomes garbage.
	held map[int]Value
	// listening counts the open listeners and servers: while one is open the
	// program is not stuck, as a client may still connect.
	listening int
	// tokens are the cancellation handles of AbortSignal-aware operations
	// (Abort.token), by id; firing one cancels the context its operation runs in.
	tokens map[int]context.CancelFunc
	ctxs   map[int]context.Context
}

func newNetState() *netState {
	ctx, cancel := context.WithCancel(context.Background())
	return &netState{ctx: ctx, cancel: cancel, conns: map[int]*sock{}, lns: map[int]*listener{},
		streams: map[int]io.ReadCloser{}, servers: map[int]*httpServer{}, reqs: map[int]*httpReq{},
		addrs: map[string]int{}, held: map[int]Value{}, tokens: map[int]context.CancelFunc{}, ctxs: map[int]context.Context{}}
}

// roots visits what open handles keep alive.
func (n *netState) roots(visit func(Value)) {
	for _, v := range n.held {
		visit(v)
	}
}

func (n *netState) id() int { n.nextID++; return n.nextID }

func (n *netState) addAddr(a string, d int) {
	if n.addrs[a]+d <= 0 {
		delete(n.addrs, a)
		return
	}
	n.addrs[a] += d
}

// isLocal reports a socket whose peer is a socket or listener of this program.
func (n *netState) isLocal(s *sock) bool {
	return n.addrs[s.conn.RemoteAddr().String()] > 0
}

// onlyLocalIO reports that everything the program waits for is a read from a
// peer inside it, with no listener open and no signal handler that could
// still wake it: nothing from outside can make progress.
func (m *Machine) onlyLocalIO() bool {
	return m.pendingLocal > 0 && m.pendingIO == m.pendingLocal && m.net.listening == 0 && !m.awaitsSignal()
}

// stopNet closes every open handle when the program ends and releases the
// goroutines waiting to post a completion.
func (m *Machine) stopNet() {
	select {
	case <-m.quit:
		return
	default:
	}
	close(m.quit)
	m.net.cancel()
	for _, s := range m.net.conns {
		s.conn.Close()
	}
	for _, l := range m.net.lns {
		l.ln.Close()
	}
	for _, rc := range m.net.streams {
		rc.Close()
	}
	for _, s := range m.net.servers {
		if s.h3 != nil {
			s.h3.Close()
			s.h3udp.Close()
		}
		s.srv.Close()
	}
}

// netErr maps a Go network error to a NetError with Node's code.
func netErr(err error, call string) error {
	code, text := "EIO", err.Error()
	var ke *kindError
	switch {
	case errors.As(err, &ke):
		return ke
	case errors.Is(err, syscall.ECONNREFUSED):
		code, text = "ECONNREFUSED", "connection refused"
	case errors.Is(err, syscall.ECONNRESET):
		code, text = "ECONNRESET", "connection reset by peer"
	case errors.Is(err, syscall.EPIPE):
		code, text = "EPIPE", "broken pipe"
	case errors.Is(err, syscall.EADDRINUSE):
		code, text = "EADDRINUSE", "address already in use"
	case errors.Is(err, syscall.EACCES):
		code, text = "EACCES", "permission denied"
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		code, text = "EADDRNOTAVAIL", "address not available"
	case errors.Is(err, net.ErrClosed):
		code, text = "ERR_SOCKET_CLOSED", "socket closed"
	default:
		var dns *net.DNSError
		if errors.As(err, &dns) {
			code, text = "ENOTFOUND", "getaddrinfo ENOTFOUND "+dns.Name
		}
	}
	return &kindError{kind: "NetError", code: code, plain: true, msg: fmt.Sprintf("%s: %s, %s", code, text, call)}
}

// closedErr reports the errors of an operation on a conn closed by its owner.
func closedErr(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF)
}

// checkDest is the permission gate for a connection to host:port.
func (h *Host) checkDest(host string, port int) (netVerdict, error) {
	return h.CheckNet(false, host, port)
}

// dialChecked connects to addr ("host:port"), applying the gate to the name
// as written and, when only an IP grant could allow it, to the addresses the
// name resolves to. It runs on a goroutine, so it reads only the immutable
// grants of the host.
func dialChecked(ctx context.Context, h *Host, addr string) (net.Conn, error) {
	host, ps, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, _ := strconv.Atoi(ps)
	v, err := h.checkDest(host, port)
	var d net.Dialer
	switch v {
	case netAllowed:
		return d.DialContext(ctx, "tcp", addr)
	case netNeedsIP:
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		var last error = h.netDenied(false, host, port)
		for _, ip := range ips {
			if !h.CheckNetIP(ip, port) {
				continue
			}
			c, derr := d.DialContext(ctx, "tcp", netip.AddrPortFrom(ip, uint16(port)).String())
			if derr == nil {
				return c, nil
			}
			last = derr
		}
		return nil, last
	}
	return nil, err
}

// hostPort is the host and port of an address string a native received.
func portArg(v Value) (int, error) {
	p := asNum(v)
	if p != float64(int(p)) || p < 0 || p > 65535 {
		return 0, rangeError("port must be an integer from 0 to 65535, found %s", FormatNumber(p))
	}
	return int(p), nil
}

func init() {
	register(map[string]NativeFunc{
		// connect(host, port) resolves to [id, remoteAddress, remotePort].
		"Net.connect": func(m *Machine, a []Value) (Value, error) {
			host := asStr(a[0])
			port, err := portArg(a[1])
			if err != nil {
				return Null, err
			}
			if _, err := m.host.checkDest(host, port); err != nil {
				return Null, err
			}
			p, done := m.beginAsyncWith(false)
			h, ctx, addr := m.host, m.net.ctx, net.JoinHostPort(host, strconv.Itoa(port))
			done.run(func() {
				c, err := dialChecked(ctx, h, addr)
				done(func(m *Machine) (Value, error) {
					if err != nil {
						return Null, netErr(err, "connect "+addr)
					}
					return m.strsValue(m.net.addConn(c)), nil
				})
			})
			return Ref(p), nil
		},
		// Abort.token() makes a cancellation handle: the context an operation
		// runs in, ended by Abort.cancel (which also frees the handle).
		"Abort.token": func(m *Machine, a []Value) (Value, error) {
			ctx, cancel := context.WithCancel(m.net.ctx)
			id := m.net.id()
			m.net.tokens[id], m.net.ctxs[id] = cancel, ctx
			return Num(float64(id)), nil
		},
		// startTls(id, servername, caPem, caPath, insecure, alpn) upgrades the
		// socket in place and resolves to [alpn, version, cn, issuer, validTo,
		// fingerprint256]. The CA file is read here, through the gate.
		"Net.startTls": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			s := m.net.conns[id]
			if s == nil {
				return Null, netErr(net.ErrClosed, "startTls")
			}
			if _, isTLS := s.conn.(*tls.Conn); isTLS {
				return Null, &kindError{kind: "NetError", code: "ERR_TLS_ALREADY_CONNECTED", plain: true, msg: "ERR_TLS_ALREADY_CONNECTED: the socket is already encrypted, startTls"}
			}
			insecure := asBool(a[4])
			cfg := &tls.Config{ServerName: asStr(a[1]), InsecureSkipVerify: insecure, NextProtos: stringsOf(a[5])}
			if ca, cp := asStr(a[2]), asStr(a[3]); ca != "" || cp != "" {
				pem, err := m.host.readPEM("tls.ca", ca, cp)
				if err != nil {
					return Null, err
				}
				pool := x509.NewCertPool()
				if !pool.AppendCertsFromPEM(pem) {
					return Null, plainError(KindError, "tls.ca holds no PEM certificate")
				}
				cfg.RootCAs = pool
			}
			p, done := m.beginAsyncWith(false)
			raw := s.conn
			ctx := m.net.ctx
			done.run(func() {
				tc := tls.Client(raw, cfg)
				hctx, cancel := context.WithTimeout(ctx, tlsHandshakeTimeout)
				err := tc.HandshakeContext(hctx)
				cancel()
				done(func(m *Machine) (Value, error) {
					if err != nil {
						return Null, tlsErr(err)
					}
					if cur := m.net.conns[id]; cur == s {
						s.conn = tc
					} else {
						tc.Close()
						return Null, netErr(net.ErrClosed, "startTls")
					}
					return m.strsValue(tlsInfo(tc.ConnectionState())), nil
				})
			})
			return Ref(p), nil
		},
		// tlsInfo(id) is tlsInfo's list for an encrypted socket whose handshake
		// is done, else [].
		"Net.tlsInfo": func(m *Machine, a []Value) (Value, error) {
			if s := m.net.conns[int(asNum(a[0]))]; s != nil {
				if tc, ok := s.conn.(*tls.Conn); ok {
					if cs := tc.ConnectionState(); cs.HandshakeComplete {
						return m.strsValue(tlsInfo(cs)), nil
					}
					return m.strsValue([]string{"", "", "", "", "", ""}), nil // server side, handshake pending
				}
			}
			return m.strsValue([]string{}), nil
		},
		"Net.read": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			s := m.net.conns[id]
			if s == nil {
				return Ref(m.resolved(m.bytesValue([]byte{}))), nil // closed: end of stream
			}
			p, done := m.beginAsyncWith(m.net.isLocal(s))
			conn := s.conn
			conn.SetReadDeadline(time.Time{}) // a read interrupted before gave the socket a past deadline
			done.run(func() {
				buf := make([]byte, readChunk)
				n, err := conn.Read(buf)
				done(func(m *Machine) (Value, error) {
					var ne net.Error
					if n == 0 && errors.As(err, &ne) && ne.Timeout() {
						return m.bytesValue([]byte{}), nil // interrupted by Net.interrupt: nobody awaits it
					}
					if n == 0 && (err == nil || closedErr(err)) {
						return m.bytesValue([]byte{}), nil
					}
					if n == 0 {
						return Null, netErr(err, "read")
					}
					if err := m.fitsErr(bytesBase + n); err != nil {
						return Null, err
					}
					return m.bytesValue(buf[:n]), nil
				})
			})
			return Ref(p), nil
		},
		"Net.write": func(m *Machine, a []Value) (Value, error) {
			s := m.net.conns[int(asNum(a[0]))]
			if s == nil {
				return Null, netErr(net.ErrClosed, "write")
			}
			data := append([]byte(nil), bytesOf(a[1]).B...)
			p, done := m.beginAsyncWith(false)
			conn := s.conn
			done.run(func() {
				_, err := conn.Write(data)
				done(func(*Machine) (Value, error) {
					if err != nil {
						return Null, netErr(err, "write")
					}
					return Null, nil
				})
			})
			return Ref(p), nil
		},
		// listen(host, port) is [id, port, hostname].
		"Net.listen": func(m *Machine, a []Value) (Value, error) {
			host := asStr(a[0])
			var cfg *tls.Config
			if asStr(a[2]) != "" || asStr(a[3]) != "" {
				pair, err := m.host.loadPair(asStr(a[2]), asStr(a[3]), asStr(a[4]), asStr(a[5]))
				if err != nil {
					return Null, err
				}
				cfg = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
			}
			port, err := portArg(a[1])
			if err != nil {
				return Null, err
			}
			if v, err := m.host.CheckNet(true, host, port); v != netAllowed {
				return Null, err
			}
			ln, err := m.listenTCP(host, port)
			if err != nil {
				return Null, netErr(err, "listen "+net.JoinHostPort(host, strconv.Itoa(port)))
			}
			m.clusterListening(ln.Addr())
			info := m.net.addListener(ln)
			if cfg != nil {
				// The handshake runs on the first read of each accepted conn.
				m.net.lns[atoiID(info[0])].ln = tls.NewListener(ln, cfg)
			}
			return m.strsValue(info), nil
		},
		// accept(id) resolves to [id, remoteAddress, remotePort], or [] once
		// the listener is closed.
		"Net.accept": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			l := m.net.lns[id]
			if l == nil {
				return Ref(m.resolved(m.strsValue([]string{}))), nil
			}
			p, done := m.beginAsyncWith(false)
			done.run(func() {
				c, err := l.ln.Accept()
				done(func(m *Machine) (Value, error) {
					switch {
					case err == nil && l.closed:
						c.Close()
						return m.strsValue([]string{}), nil
					case err == nil:
						return m.strsValue(m.net.addConn(c)), nil
					case l.closed || errors.Is(err, net.ErrClosed):
						return m.strsValue([]string{}), nil
					}
					return Null, netErr(err, "accept")
				})
			})
			return Ref(p), nil
		},
	}, true)
	register(map[string]NativeFunc{
		// hold(id, owner) makes the object that wraps an open handle a root
		// until the handle is closed.
		"Net.hold": func(m *Machine, a []Value) (Value, error) {
			m.net.held[int(asNum(a[0]))] = a[1]
			return Null, nil
		},
		"Http.hold": func(m *Machine, a []Value) (Value, error) {
			m.net.held[int(asNum(a[0]))] = a[1]
			return Null, nil
		},
		// interrupt(id) cuts short the read in flight on a socket, for an
		// aborted signal: the read gives a past deadline and ends.
		"Net.interrupt": func(m *Machine, a []Value) (Value, error) {
			if s := m.net.conns[int(asNum(a[0]))]; s != nil {
				s.conn.SetReadDeadline(time.Unix(1, 0))
			}
			return Null, nil
		},
		"Abort.cancel": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			if cancel := m.net.tokens[id]; cancel != nil {
				cancel()
				delete(m.net.tokens, id)
				delete(m.net.ctxs, id)
			}
			return Null, nil
		},
		"Net.close": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			if s := m.net.conns[id]; s != nil {
				delete(m.net.conns, id)
				delete(m.net.held, id)
				m.net.addAddr(s.local, -1)
				s.conn.Close()
			}
			return Null, nil
		},
		"Net.closeListener": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			if l := m.net.lns[id]; l != nil {
				delete(m.net.lns, id)
				delete(m.net.held, id)
				for _, ad := range l.addrs {
					m.net.addAddr(ad, -1)
				}
				m.net.listening--
				l.closed = true
				l.ln.Close()
			}
			return Null, nil
		},
	}, false)
}

// resolved is an already fulfilled promise, for a native that has its answer
// at once but is declared to return a Promise.
func (m *Machine) resolved(v Value) *Promise {
	p := m.newPromise()
	m.resolve(p, v)
	return p
}

// addConn registers an open connection and describes it for the program:
// [id, remoteAddress, remotePort].
func (n *netState) addConn(c net.Conn) []string {
	id := n.id()
	s := &sock{conn: c, local: c.LocalAddr().String()}
	n.conns[id] = s
	n.addAddr(s.local, 1)
	host, port, _ := net.SplitHostPort(c.RemoteAddr().String())
	return []string{strconv.Itoa(id), host, port}
}

// addListener registers a listener: [id, port, hostname]. A listener bound
// to every interface also owns the loopback addresses clients reach it by.
func (n *netState) addListener(ln net.Listener) []string {
	id := n.id()
	addr := ln.Addr().String()
	host, port, _ := net.SplitHostPort(addr)
	addrs := []string{addr}
	if ip, err := netip.ParseAddr(host); err == nil && ip.IsUnspecified() {
		addrs = append(addrs, net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("::1", port))
	}
	n.lns[id] = &listener{ln: ln, addrs: addrs}
	for _, ad := range addrs {
		n.addAddr(ad, 1)
	}
	n.listening++
	return []string{strconv.Itoa(id), port, strings.Trim(host, "[]")}
}

const tlsHandshakeTimeout = 30 * time.Second

func atoiID(s string) int { n, _ := strconv.Atoi(s); return n }

// tlsErr maps a handshake error to a NetError with the code Node gives:
// UNABLE_TO_VERIFY_LEAF_SIGNATURE, DEPTH_ZERO_SELF_SIGNED_CERT,
// CERT_HAS_EXPIRED, ERR_TLS_CERT_ALTNAME_INVALID, or ERR_SSL_HANDSHAKE_FAILURE.
func tlsErr(err error) error {
	code := "ERR_SSL_HANDSHAKE_FAILURE"
	var ua x509.UnknownAuthorityError
	var hn x509.HostnameError
	var ci x509.CertificateInvalidError
	switch {
	case errors.As(err, &ua):
		code = "UNABLE_TO_VERIFY_LEAF_SIGNATURE"
		if c := ua.Cert; c != nil && string(c.RawIssuer) == string(c.RawSubject) {
			code = "DEPTH_ZERO_SELF_SIGNED_CERT"
		}
	case errors.As(err, &hn):
		code = "ERR_TLS_CERT_ALTNAME_INVALID"
	case errors.As(err, &ci) && ci.Reason == x509.Expired:
		code = "CERT_HAS_EXPIRED"
	case errors.Is(err, context.DeadlineExceeded):
		code = "ETIMEDOUT"
	case errors.Is(err, io.EOF), errors.Is(err, syscall.ECONNRESET), errors.Is(err, net.ErrClosed):
		return netErr(err, "startTls")
	}
	return &kindError{kind: "NetError", code: code, plain: true, msg: fmt.Sprintf("%s: %v, startTls", code, err)}
}

// tlsInfo is [alpn, version, subject CN, issuer CN, validTo, fingerprint256]
// of the peer's certificate (empty strings when it sent none).
func tlsInfo(cs tls.ConnectionState) []string {
	out := []string{cs.NegotiatedProtocol, tls.VersionName(cs.Version), "", "", "", ""}
	if len(cs.PeerCertificates) > 0 {
		c := cs.PeerCertificates[0]
		sum := sha256.Sum256(c.Raw)
		var fp []string
		for _, b := range sum {
			fp = append(fp, strings.ToUpper(hex.EncodeToString([]byte{b})))
		}
		out[2], out[3], out[4], out[5] = c.Subject.CommonName, c.Issuer.CommonName, c.NotAfter.UTC().Format(time.RFC1123), strings.Join(fp, ":")
	}
	return out
}

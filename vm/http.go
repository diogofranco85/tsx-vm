package vm

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The HTTP wire (stage 16b): Http.fetch for the client, Http.serve and its
// companions for the server, on Go's net/http. Request, Response, Headers and
// the bodies are TSX-VM classes (stdlib/modules/http.tsv); these natives move
// strings and bytes only. Like every native here they never block the VM and
// never call back into the interpreter: net/http runs on its own goroutines,
// which hand work to the scheduler through the completion queue.
//
// Every connection, a redirect's included, is dialed through dialChecked, so
// the permission gate sees each destination. The transport has no proxy: the
// environment's proxy settings would otherwise route around the gate.

// userAgent is sent when the program sets no User-Agent.
const userAgent = "tsx-vm"

// maxRedirects is the Web's limit.
const maxRedirects = 20

// pairs turns a flat [name, value, name, value...] list into a header map.
func addPairs(h http.Header, flat []string) {
	for i := 0; i+1 < len(flat); i += 2 {
		h.Add(flat[i], flat[i+1])
	}
}

// flatten lists a header map as [name, value, ...], lowercased names in
// sorted order so the result never depends on map order.
func flatten(h http.Header) []string {
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	sort.Strings(names)
	var out []string
	for _, k := range names {
		for _, v := range h[k] {
			out = append(out, strings.ToLower(k), v)
		}
	}
	return out
}

func stringsOf(v Value) []string {
	elems := asArr(v).Slots()
	out := make([]string, len(elems))
	for i, e := range elems {
		out[i] = asStr(e)
	}
	return out
}

// fetchError is the NetError a failed request rejects with. stdlib fetch.tsv
// turns it into the Web's `TypeError: fetch failed`, whose cause is this
// message (`connect ECONNREFUSED 127.0.0.1:1`, as undici reports it). A denied
// permission passes through unchanged.
func fetchError(err error) error {
	var ke *kindError
	if errors.As(err, &ke) {
		return ke
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var oe *net.OpError
	if errors.As(err, &oe) {
		if ne, ok := netErr(oe.Err, "").(*kindError); ok && ne.code != "EIO" {
			op := oe.Op
			if op == "dial" {
				op = "connect"
			}
			msg := op + " " + ne.code
			if oe.Addr != nil {
				msg += " " + oe.Addr.String()
			}
			return &kindError{kind: "NetError", code: ne.code, plain: true, msg: msg}
		}
	}
	return &kindError{kind: "NetError", code: "EIO", plain: true, msg: err.Error()}
}

// smallBody is the largest declared body fetch reads at once, so a program that
// never reads a small body does not keep its connection (a file descriptor).
const smallBody = 64 << 10

// slurpSmall reads a body whose declared length is small and closes its
// connection; any other body is returned as it is.
// ponytail: a body of unknown or large length stays open until read or closed;
// add a finalizer-driven close when the VM can tell a Body is garbage.
func slurpSmall(resp *http.Response) io.ReadCloser {
	if resp.ContentLength < 0 || resp.ContentLength > smallBody {
		return resp.Body
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, smallBody))
	if err != nil {
		return struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(data), errReader{err}), resp.Body}
	}
	resp.Body.Close()
	return io.NopCloser(bytes.NewReader(data))
}

// errReader fails every read with err.
type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// readSome reads at least one byte unless the stream ended or failed.
func readSome(r io.Reader, buf []byte) (int, error) {
	for {
		n, err := r.Read(buf)
		if n > 0 || err != nil {
			return n, err
		}
	}
}

// checkURL is the gate check for the first destination of a fetch, made on
// the VM's turn so a denial is thrown at the call. Redirects are checked as
// they are dialed. The library has already parsed the URL and its scheme.
func (h *Host) checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return typeError("invalid URL %q", raw)
	}
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if ps := u.Port(); ps != "" {
		if p, perr := strconv.Atoi(ps); perr == nil {
			port = p
		}
	}
	_, err = h.checkDest(u.Hostname(), port)
	return err
}

// httpOp is one step of a response, executed on the request's own goroutine
// because net/http forbids writing after the handler returned.
type httpOp struct {
	status  int
	headers []string
	data    []byte
	kind    byte // 'h' head, 'w' write, 'e' end, 'a' all (head, data, end), 'x' abort
	ack     chan error
}

type httpReq struct {
	r      *http.Request
	ops    chan httpOp
	bodyID int
	// gone is closed when the request's goroutine returned: the client left
	// or the response ended, and later steps fail instead of waiting.
	gone chan struct{}
	// altSvc is added to a response that did not set Alt-Svc (HTTP/1.1 and
	// HTTP/2 only: an HTTP/3 client already knows).
	altSvc string
}

type httpServer struct {
	srv  *http.Server
	ch   chan *httpReq
	quit <-chan struct{}
	// closing is closed when shutdown starts; dead when the accept loop has
	// taken its last request, after which late requests get a 503.
	closing, dead chan struct{}
	deadOnce      sync.Once
	limits        serveLimits
	// h3 is the HTTP/3 server on the UDP side, when there is one, and h3udp
	// its socket (quic-go does not close a socket it was given); altSvc is the
	// header that advertises it on the TCP side; h3active counts its requests
	// in flight, which maxConnections bounds.
	h3 interface {
		Shutdown(context.Context) error
		Close() error
	}
	h3udp    io.Closer
	altSvc   string
	h3active atomic.Int64
}

// badHost reports a Host that could shift the routed path or smuggle a
// userinfo into the URL built from it.
func badHost(h string) bool {
	return strings.ContainsAny(h, "/\\?#@ \t\r\n\x00")
}

// limitedBody is a request body with the server's bounds: at most maxBody
// bytes (MaxBytesReader) and at most idle without progress between reads.
type limitedBody struct {
	io.ReadCloser
	rc   *http.ResponseController
	idle time.Duration
	gone <-chan struct{}
}

func (b *limitedBody) deadline(t time.Time) {
	select {
	case <-b.gone: // the handler returned: w is no longer ours
	default:
		b.rc.SetReadDeadline(t) // best effort: HTTP/3 has no read deadline
	}
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.idle > 0 {
		b.deadline(time.Now().Add(b.idle))
	}
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF && b.idle > 0 {
		// The body is complete: the response may take long to compute. After
		// a timeout the expired deadline stays, so net/http does not wait
		// for the rest of the body before it answers and closes.
		b.deadline(time.Time{})
	}
	return n, err
}

func (s *httpServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if badHost(r.Host) {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	if lim := s.limits.maxBody; lim >= 0 && r.ContentLength > lim {
		w.Header().Set("Connection", "close")
		http.Error(w, "Payload Too Large", http.StatusRequestEntityTooLarge)
		return
	}
	req := &httpReq{r: r, ops: make(chan httpOp), gone: make(chan struct{}), altSvc: s.altSvc}
	defer close(req.gone)
	if lim := s.limits.maxBody; lim >= 0 {
		r.Body = http.MaxBytesReader(w, r.Body, lim)
	}
	r.Body = &limitedBody{ReadCloser: r.Body, rc: http.NewResponseController(w), idle: s.limits.bodyTO, gone: req.gone}
	if r.ProtoMajor == 3 {
		n := s.h3active.Add(1)
		defer s.h3active.Add(-1)
		if c := s.limits.maxConns; c > 0 && n > int64(c) {
			http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	select {
	case s.ch <- req:
	case <-s.dead:
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
		return
	case <-s.quit:
		return
	}
	status := 0
	// The response loop does not watch r.Context(): net/http cancels it on a client
	// half-close (EOF after a full request), which must still get its response. A
	// vanished client shows as a failed write, and Http.gone tells the program
	// early (req.signal), where a half-close counts as a disconnect too.
	for {
		select {
		case op := <-req.ops:
			err := op.run(w, &status, altSvcOf(r, s.altSvc))
			op.ack <- err
			if op.kind == 'x' {
				panic(http.ErrAbortHandler) // cut the connection: the body was incomplete
			}
			if op.kind == 'e' || op.kind == 'a' || err != nil {
				return
			}
		case <-s.quit:
			return
		}
	}
}

// run performs one step. status is the status the head step set, which the
// later write steps need to know whether the response may carry a body.
func (op httpOp) run(w http.ResponseWriter, status *int, altSvc string) error {
	if op.kind == 'h' || op.kind == 'a' {
		*status = op.status
		hdr := w.Header()
		addPairs(hdr, op.headers)
		if _, ok := hdr["Alt-Svc"]; !ok && altSvc != "" {
			hdr.Set("Alt-Svc", altSvc)
		}
		if _, ok := hdr["Content-Type"]; !ok {
			hdr["Content-Type"] = nil // no sniffing: a program's bytes keep the type it gave
		}
		if op.kind == 'a' && hdr.Get("Content-Length") == "" && bodyAllowed(op.status) {
			hdr.Set("Content-Length", strconv.Itoa(len(op.data)))
		}
		w.WriteHeader(op.status)
	}
	if (op.kind == 'w' || op.kind == 'a') && len(op.data) > 0 && bodyAllowed(*status) {
		if _, err := w.Write(op.data); err != nil {
			return err
		}
		if f, ok := w.(http.Flusher); ok && op.kind == 'w' {
			f.Flush()
		}
	}
	return nil
}

// altSvcOf is the Alt-Svc to send on r: only over TCP (HTTP/1.1 and HTTP/2).
func altSvcOf(r *http.Request, v string) string {
	if r.ProtoMajor == 3 {
		return ""
	}
	return v
}

// bodyAllowed reports a status that may carry a body.
func bodyAllowed(status int) bool {
	return status >= 200 && status != 204 && status != 205 && status != 304
}

// next is the accept loop's wait for one request: it takes from ch until
// shutdown starts, then drains what already arrived and closes the door.
func (s *httpServer) next() *httpReq {
	select {
	case req := <-s.ch:
		return req
	case <-s.closing:
	case <-s.quit:
	}
	defer s.deadOnce.Do(func() { close(s.dead) })
	select {
	case req := <-s.ch:
		return req
	default:
		return nil
	}
}

// sendOp hands one step to the request's goroutine and waits for its result.
func (r *httpReq) sendOp(op httpOp, quit <-chan struct{}) error {
	op.ack = make(chan error, 1)
	select {
	case r.ops <- op:
	case <-r.gone:
		return net.ErrClosed
	case <-quit:
		return net.ErrClosed
	}
	select {
	case err := <-op.ack:
		return err
	case <-quit:
		return net.ErrClosed
	}
}

func init() {
	register(map[string]NativeFunc{
		// fetch(method, url, headers, body, redirect) resolves to
		// [status, statusText, finalUrl, bodyId, redirected, name, value...].
		"Http.fetch": func(m *Machine, a []Value) (Value, error) {
			method, raw, redirect := asStr(a[0]), asStr(a[1]), asStr(a[4])
			token := int(asNum(a[5]))
			if err := m.host.checkURL(raw); err != nil {
				return Null, err
			}
			roots, err := m.host.caPool(asStr(a[6]), asStr(a[7]))
			if err != nil {
				return Null, err
			}
			headers := stringsOf(a[2])
			var body []byte
			if !isNull(a[3]) {
				body = bytes.Clone(bytesOf(a[3]).B)
			}
			p, done := m.beginAsyncWith(false)
			h, ctx := m.host, m.net.ctx
			if c := m.net.ctxs[token]; c != nil {
				ctx = c // an AbortSignal's token: aborting it cancels the request and its body
			}
			done.run(func() {
				resp, redirected, err := doFetch(ctx, h, method, raw, headers, body, redirect, roots)
				if err == nil {
					resp.Body = slurpSmall(resp)
				}
				done(func(m *Machine) (Value, error) {
					if err != nil {
						return Null, fetchError(err)
					}
					id := m.net.id()
					m.net.streams[id] = resp.Body
					text := strings.TrimPrefix(strings.TrimPrefix(resp.Status, strconv.Itoa(resp.StatusCode)), " ")
					out := []string{strconv.Itoa(resp.StatusCode), text, resp.Request.URL.String(), strconv.Itoa(id), "0"}
					if redirected {
						out[4] = "1"
					}
					return m.strsValue(append(out, flatten(resp.Header)...)), nil
				})
			})
			return Ref(p), nil
		},
		// bodyRead(id) resolves to the next chunk, empty at the end.
		"Http.bodyRead": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			rc := m.net.streams[id]
			if rc == nil {
				return Ref(m.resolved(m.bytesValue([]byte{}))), nil
			}
			p, done := m.beginAsyncWith(false)
			done.run(func() {
				buf := make([]byte, readChunk)
				n, err := readSome(rc, buf)
				done(func(m *Machine) (Value, error) {
					if n == 0 {
						if err == io.EOF || closedErr(err) {
							m.closeStream(id)
							return m.bytesValue([]byte{}), nil
						}
						m.closeStream(id)
						var tooBig *http.MaxBytesError
						switch {
						case errors.As(err, &tooBig):
							return Null, &kindError{kind: "NetError", code: "EMSGSIZE", plain: true, msg: fmt.Sprintf("EMSGSIZE: the request body exceeds maxBodySize (%d bytes)", tooBig.Limit)}
						case errors.Is(err, os.ErrDeadlineExceeded):
							return Null, &kindError{kind: "NetError", code: "ETIMEDOUT", plain: true, msg: "ETIMEDOUT: the request body stalled (bodyTimeout), read"}
						}
						return Null, &kindError{kind: "NetError", code: "ECONNRESET", plain: true, msg: "ECONNRESET: the body ended early, read"}
					}
					if err := m.fitsErr(bytesBase + n); err != nil {
						return Null, err
					}
					return m.bytesValue(buf[:n]), nil
				})
			})
			return Ref(p), nil
		},
		// serve(host, port, tls, certPem, certPath, keyPem, keyPath,
		// minVersion, protocols, h2c) is [id, port, hostname, scheme].
		"Http.serve": func(m *Machine, a []Value) (Value, error) {
			host := asStr(a[0])
			port, err := portArg(a[1])
			if err != nil {
				return Null, err
			}
			if v, err := m.host.CheckNet(true, host, port); v != netAllowed {
				return Null, err
			}
			c, err := m.host.parseServeConfig(a[2:])
			if err != nil {
				return Null, err
			}
			s := &httpServer{ch: make(chan *httpReq), quit: m.quit, closing: make(chan struct{}), dead: make(chan struct{}), limits: c.limits}
			// No WriteTimeout (it would cut streaming responses); the request
			// body has its own idle deadline (limitedBody).
			s.srv = &http.Server{Handler: s, ReadHeaderTimeout: c.limits.headersTO, IdleTimeout: c.limits.idleTO, MaxHeaderBytes: c.limits.maxHeader}
			ln, err := m.listenServe(host, port, c, s)
			if err != nil {
				return Null, err
			}
			id := m.net.id()
			m.net.servers[id] = s
			m.net.listening++
			addr := ln.Addr().String()
			m.net.addAddr(addr, 1)
			serveTCP(s, ln, c)
			m.clusterListening(ln.Addr())
			h, port2, _ := net.SplitHostPort(addr)
			scheme := "http"
			if c.tls != nil {
				scheme = "https"
			}
			return m.strsValue([]string{strconv.Itoa(id), port2, strings.Trim(h, "[]"), scheme}), nil
		},
		// next(id) resolves to [reqId, bodyId, method, url,
		// httpVersion, name, value...] for the next request, or [] once the server is closed.
		"Http.next": func(m *Machine, a []Value) (Value, error) {
			s := m.net.servers[int(asNum(a[0]))]
			if s == nil {
				return Ref(m.resolved(m.strsValue([]string{}))), nil
			}
			p, done := m.beginAsyncWith(false)
			done.run(func() {
				req := s.next()
				done(func(m *Machine) (Value, error) {
					if req == nil {
						return m.strsValue([]string{}), nil
					}
					id, bodyID := m.net.id(), m.net.id()
					req.bodyID = bodyID
					m.net.reqs[id] = req
					m.net.streams[bodyID] = req.r.Body
					r := req.r
					scheme := "http://"
					if r.TLS != nil {
						scheme = "https://"
					}
					host := r.Host
					if host == "" { // HTTP/1.0 without Host: never let the path shift into the host
						host = "localhost"
						if a, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
							host = a.String()
						}
					}
					target := scheme + host + r.URL.RequestURI()
					out := []string{strconv.Itoa(id), strconv.Itoa(bodyID), r.Method, target, httpVersionOf(r)}
					return m.strsValue(append(out, flatten(r.Header)...)), nil
				})
			})
			return Ref(p), nil
		},
		// gone(reqId) resolves to true when the client went away before the
		// response ended, false once the request finished normally.
		"Http.gone": func(m *Machine, a []Value) (Value, error) {
			req := m.net.reqs[int(asNum(a[0]))]
			if req == nil {
				return Ref(m.resolved(Bool(false))), nil
			}
			p, done := m.beginAsyncWith(false)
			quit := m.quit
			done.run(func() {
				gone := false
				select {
				case <-req.r.Context().Done():
					select {
					case <-req.gone:
					default:
						gone = true
					}
				case <-req.gone:
				case <-quit:
				}
				done(func(*Machine) (Value, error) { return Bool(gone), nil })
			})
			return Ref(p), nil
		},
		// respond(id, status, headers, body) sends a whole response.
		"Http.respond": func(m *Machine, a []Value) (Value, error) {
			return Ref(m.respondOp(a, 'a')), nil
		},
		// head(id, status, headers) starts a streamed response.
		"Http.head": func(m *Machine, a []Value) (Value, error) {
			return Ref(m.respondOp([]Value{a[0], a[1], a[2], Null}, 'h')), nil
		},
		// write(id, chunk) sends one chunk of a streamed response.
		"Http.write": func(m *Machine, a []Value) (Value, error) {
			return Ref(m.respondOp([]Value{a[0], Num(0), Ref(&Array{}), a[1]}, 'w')), nil
		},
		// end(id) finishes a streamed response.
		"Http.end": func(m *Machine, a []Value) (Value, error) {
			return Ref(m.respondOp([]Value{a[0], Num(0), Ref(&Array{}), Null}, 'e')), nil
		},
		// abort(id) cuts the connection of a response that cannot be finished.
		"Http.abort": func(m *Machine, a []Value) (Value, error) {
			return Ref(m.respondOp([]Value{a[0], Num(0), Ref(&Array{}), Null}, 'x')), nil
		},
		// shutdown(id) stops accepting and resolves once every request in
		// flight has been answered.
		"Http.shutdown": func(m *Machine, a []Value) (Value, error) {
			id := int(asNum(a[0]))
			s := m.net.servers[id]
			if s == nil {
				return Ref(m.resolved(Null)), nil
			}
			delete(m.net.servers, id)
			delete(m.net.held, id)
			m.net.listening--
			close(s.closing)
			p, done := m.beginAsyncWith(false)
			done.run(func() {
				ctx, cancel := context.WithTimeout(context.Background(), s.grace())
				if s.srv.Shutdown(ctx) != nil {
					s.srv.Close() // requests still running after the grace period lose their connection
				}
				cancel()
				s.closeH3()
				done(func(*Machine) (Value, error) { return Null, nil })
			})
			return Ref(p), nil
		},
	}, true)
	register(map[string]NativeFunc{
		"Http.bodyClose": func(m *Machine, a []Value) (Value, error) {
			m.closeStream(int(asNum(a[0])))
			return Null, nil
		},
	}, false)
}

// closeStream closes and forgets a body.
func (m *Machine) closeStream(id int) {
	if rc := m.net.streams[id]; rc != nil {
		delete(m.net.streams, id)
		rc.Close()
	}
}

// respondOp runs one step of a response on the request's goroutine. An end
// step (or a whole response) also forgets the request and its body.
func (m *Machine) respondOp(a []Value, kind byte) *Promise {
	id := int(asNum(a[0]))
	req := m.net.reqs[id]
	if req == nil {
		p := m.newPromise()
		m.reject(p, m.errorFor(netErr(net.ErrClosed, "respond")))
		return p
	}
	op := httpOp{kind: kind, status: int(asNum(a[1])), headers: stringsOf(a[2])}
	if !isNull(a[3]) {
		op.data = bytes.Clone(bytesOf(a[3]).B)
	}
	if kind == 'e' || kind == 'a' || kind == 'x' {
		delete(m.net.reqs, id)
		m.closeStream(req.bodyID)
	}
	p, done := m.beginAsyncWith(false)
	quit := m.quit
	done.run(func() {
		err := req.sendOp(op, quit)
		done(func(*Machine) (Value, error) {
			if err != nil {
				return Null, netErr(err, "write")
			}
			return Null, nil
		})
	})
	return p
}

// doFetch performs one request with redirect handling. It runs on a
// goroutine and touches no VM memory.
func doFetch(ctx context.Context, h *Host, method, raw string, headers []string, body []byte, redirect string, roots *x509.CertPool) (*http.Response, bool, error) {
	req, err := http.NewRequestWithContext(ctx, method, raw, nil)
	if err != nil {
		return nil, false, err
	}
	addPairs(req.Header, headers)
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", userAgent)
	}
	if body != nil && method != http.MethodGet && method != http.MethodHead {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	}
	hops := 0
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:             nil,
			DisableKeepAlives: true,
			// A program that wants gzip sends Accept-Encoding and decodes itself:
			// transparent decoding had no bound (a 200 KB body became 200 MB).
			DisableCompression: true,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return dialChecked(ctx, h, addr)
			},
			TLSHandshakeTimeout: 30 * time.Second,
			TLSClientConfig:     &tls.Config{RootCAs: roots},
			ForceAttemptHTTP2:   true, // HTTP/2 over TLS through ALPN, as Go does by default
		},
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			hops = len(via)
			// Fetch spec: credentials leave with the origin (scheme, host and
			// port), not only with the host; once any hop left it they stay out.
			left := next.URL.Scheme != via[0].URL.Scheme || next.URL.Host != via[0].URL.Host
			for _, v := range via {
				left = left || v.URL.Scheme != via[0].URL.Scheme || v.URL.Host != via[0].URL.Host
			}
			if left {
				for _, h := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
					next.Header.Del(h)
				}
			}
			switch {
			case redirect == "manual":
				return http.ErrUseLastResponse
			case redirect == "error":
				return errors.New("unexpected redirect")
			case len(via) >= maxRedirects:
				return errors.New("too many redirects")
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	return resp, hops > 0 && redirect == "follow", nil
}

// grace is how long a graceful shutdown waits for the requests in flight
// before it cuts their connections: 10 s, or idleTimeout when that is shorter.
func (s *httpServer) grace() time.Duration {
	if d := s.limits.idleTO; d > 0 && d < 10*time.Second {
		return d
	}
	return 10 * time.Second
}

// closeH3 waits for the HTTP/3 requests in flight, then closes its socket.
func (s *httpServer) closeH3() {
	if s.h3 == nil {
		return
	}
	// GOAWAY, then wait for the requests in flight to be answered (their
	// frames flushed) or the grace period; past it the connections are closed.
	ctx, cancel := context.WithTimeout(context.Background(), s.grace())
	s.h3.Shutdown(ctx)
	cancel()
	s.h3udp.Close()
}

//go:build !noquic

package vm

import (
	"context"
	"crypto/tls"
	"net"
	"strconv"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

// startH3 binds UDP host:port and serves HTTP/3 (quic-go) on it. The
// permission check was made by the caller. share sets SO_REUSEPORT (a cluster:
// the kernel hashes datagrams by address, so a client keeps its worker, but a
// QUIC connection that migrates to a new address may land on another worker
// and be dropped).
func startH3(s *httpServer, host string, port int, cfg *tls.Config, l serveLimits, share bool) error {
	var lc net.ListenConfig
	if share {
		lc.Control = reusePortControl
	}
	udp, err := lc.ListenPacket(context.Background(), "udp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	c := cfg.Clone()
	c.NextProtos = nil // quic-go sets "h3"
	c.MinVersion = tls.VersionTLS13
	srv := &http3.Server{Handler: s, TLSConfig: c, MaxHeaderBytes: l.maxHeader, ReadHeaderTimeout: l.headersTO, IdleTimeout: l.idleTO,
		QUICConfig: &quic.Config{MaxIncomingStreams: int64(l.maxStreams), MaxIdleTimeout: idleOr(l.idleTO)}}
	s.h3, s.h3udp, s.altSvc = srv, udp, altSvcFor(port)
	go srv.Serve(udp)
	return nil
}

// idleOr is the QUIC idle timeout: quic-go reads 0 as its 30 s default, so an
// unlimited idleTimeout becomes a long one.
func idleOr(d time.Duration) time.Duration {
	if d == 0 {
		return 24 * time.Hour
	}
	return d
}

//go:build !noquic

package vm

import (
	"crypto/tls"
	"net"
	"strconv"

	"github.com/quic-go/quic-go/http3"
)

// startH3 binds UDP host:port and serves HTTP/3 (quic-go) on it. The
// permission check was made by the caller.
func startH3(s *httpServer, host string, port int, cfg *tls.Config) error {
	udp, err := net.ListenPacket("udp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	c := cfg.Clone()
	c.NextProtos = nil // quic-go sets "h3"
	c.MinVersion = tls.VersionTLS13
	srv := &http3.Server{Handler: s, TLSConfig: c}
	s.h3, s.altSvc = srv, altSvcFor(port)
	go srv.Serve(udp)
	return nil
}

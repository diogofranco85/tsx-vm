//go:build noquic

package vm

import (
	"crypto/tls"
	"errors"
)

func startH3(*httpServer, string, int, *tls.Config, serveLimits, bool) error {
	return errors.New("HTTP/3 is not available in this build (built with -tags noquic)")
}

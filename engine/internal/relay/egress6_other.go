//go:build !windows && (!linux || android)

package relay

import (
	"errors"
	"net"
)

func (s *Server) configureEgress6(string, *net.Dialer) error {
	return errors.New("IPv6 egress interface selection requires Windows or Linux")
}

//go:build !windows && !linux

package carrier

import (
	"errors"
	"net"
)

func bindInterface(*net.ListenConfig, *net.Interface) error {
	return errors.New("interface binding unavailable on this platform")
}

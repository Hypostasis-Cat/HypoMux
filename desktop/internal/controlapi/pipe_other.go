//go:build !windows

package controlapi

import (
	"net"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentpeer"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func Listen() (net.Listener, error)           { return nil, agentpeer.ErrPlatform }
func Identify(net.Conn) (control.Peer, error) { return control.Peer{}, agentpeer.ErrPlatform }

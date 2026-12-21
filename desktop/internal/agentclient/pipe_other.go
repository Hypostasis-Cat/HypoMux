//go:build !windows

package agentclient

import (
	"context"
	"net"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentpeer"
)

func LocalClient() Client {
	return Client{Dial: func(context.Context) (net.Conn, error) { return nil, agentpeer.ErrPlatform }}
}

//go:build windows

package controlapi

import (
	"net"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentpeer"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Microsoft/go-winio"
)

// Listen claims ownership before the caller opens settings or recovers HKCU.
// winio creates its first pipe instance exclusively and rejects remote clients.
func Listen() (net.Listener, error) {
	name, sid, err := agentpeer.Identity()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")",
		InputBufferSize:    64 << 10, OutputBufferSize: 64 << 10,
	})
}

func Identify(conn net.Conn) (control.Peer, error) { return agentpeer.Client(conn) }

//go:build windows

package agentclient

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentpeer"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Microsoft/go-winio"
)

func LocalClient() Client {
	return Client{Dial: func(ctx context.Context) (net.Conn, error) {
		name, _, err := agentpeer.Identity()
		if err != nil {
			return nil, err
		}
		connect, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		conn, err := winio.DialPipeContext(connect, name)
		if err != nil {
			return nil, err
		}
		peer, err := agentpeer.Server(conn)
		if err != nil || peer.Role != control.Launcher {
			_ = conn.Close()
			if err != nil {
				return nil, err
			}
			return nil, errors.New("未识别的 HypoMux 后台进程")
		}
		return conn, nil
	}}
}

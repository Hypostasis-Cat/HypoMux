//go:build windows

package agentclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentpeer"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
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
			if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
				return nil, ErrAgentAbsent
			}
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
				return nil, control.Failure("busy", "后台管道暂时无法接受连接")
			}
			return nil, err
		}
		peer, err := agentpeer.Server(conn)
		if err != nil || peer.Role != control.Launcher {
			_ = conn.Close()
			if err != nil {
				return nil, control.Failure("peer", fmt.Sprintf("无法确认后台身份：%v", err))
			}
			return nil, control.Failure("peer", "未识别的 HypoMux 后台进程")
		}
		return conn, nil
	}}
}

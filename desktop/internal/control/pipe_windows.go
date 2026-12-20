//go:build windows

package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func identity() (string, string, error) {
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", err
	}
	sid := tokenUser.User.Sid.String()
	// Deliberately independent of the build, folder and login session. Two
	// copies sharing HKCU must not both believe they own the user's proxy.
	return `\\.\pipe\HypoMux-Agent-` + sid, sid, nil
}

// Listen claims ownership before the caller opens settings or recovers HKCU.
// winio creates its first pipe instance exclusively and rejects remote clients.
func Listen() (net.Listener, error) {
	name, sid, err := identity()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")",
		InputBufferSize:    64 << 10, OutputBufferSize: 64 << 10,
	})
}

func LocalClient() Client {
	return Client{Dial: func(ctx context.Context) (net.Conn, error) {
		name, _, err := identity()
		if err != nil {
			return nil, err
		}
		connect, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		conn, err := winio.DialPipeContext(connect, name)
		if err != nil {
			return nil, err
		}
		peer, err := identifyPipe(conn, windows.GetNamedPipeServerProcessId)
		if err != nil || peer.Role != Launcher {
			_ = conn.Close()
			if err != nil {
				return nil, err
			}
			return nil, errors.New("未识别的 HypoMux 后台进程")
		}
		return conn, nil
	}}
}

func Identify(conn net.Conn) (Peer, error) {
	return identifyPipe(conn, windows.GetNamedPipeClientProcessId)
}

func identifyPipe(conn net.Conn, pidFunc func(windows.Handle, *uint32) error) (Peer, error) {
	fd, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return Peer{}, errors.New("缺少本机管道句柄")
	}
	var pid uint32
	if err := pidFunc(windows.Handle(fd.Fd()), &pid); err != nil {
		return Peer{}, err
	}
	return identifyProcess(pid)
}

func identifyProcess(pid uint32) (Peer, error) {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return Peer{}, err
	}
	defer windows.CloseHandle(p)
	var session, local uint32
	if err = windows.ProcessIdToSessionId(pid, &session); err != nil {
		return Peer{}, err
	}
	if err = windows.ProcessIdToSessionId(uint32(os.Getpid()), &local); err != nil {
		return Peer{}, err
	}
	if session != local {
		return Peer{}, errors.New("HypoMux 已在同一用户的另一登录会话运行")
	}
	var token windows.Token
	if err = windows.OpenProcessToken(p, windows.TOKEN_QUERY, &token); err != nil {
		return Peer{}, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return Peer{}, err
	}
	self, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return Peer{}, err
	}
	if !self.User.Sid.Equals(user.User.Sid) {
		return Peer{}, errors.New("管道用户不匹配")
	}
	image := make([]uint16, 32768)
	n := uint32(len(image))
	if err = windows.QueryFullProcessImageName(p, 0, &image[0], &n); err != nil {
		return Peer{}, err
	}
	path := windows.UTF16ToString(image[:n])
	own, err := os.Executable()
	if err != nil {
		return Peer{}, err
	}
	role, err := roleForImage(filepath.Dir(own), path)
	return Peer{Role: role, PID: pid}, err
}

func roleForImage(root, path string) (Role, error) {
	var role Role
	switch strings.ToLower(filepath.Base(path)) {
	case "hypomux.exe":
		role = Launcher
	case "hypomux-ui.exe":
		role = Desktop
	case "hypomux-cli.exe":
		role = CLI
	case "hypomux-mcp.exe":
		role = MCP
	default:
		return "", errors.New("禁止未识别的应用调用后台")
	}
	if !strings.EqualFold(filepath.Clean(root), filepath.Dir(path)) {
		return "", fmt.Errorf("客户端与后台来自不同安装目录")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("不受信的客户端文件")
	}
	return role, nil
}

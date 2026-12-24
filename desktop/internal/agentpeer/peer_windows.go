//go:build windows

// Package agentpeer verifies local Windows process identities shared by
// the Agent listener, clients and sibling launcher. It performs no IPC.
package agentpeer

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/startup"
	"golang.org/x/sys/windows"
)

func Identity() (string, string, error) {
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", err
	}
	sid := tokenUser.User.Sid.String()
	// Deliberately independent of the build, folder and login session. Two
	// copies sharing HKCU must not both believe they own the user's proxy.
	return `\\.\pipe\HypoMux-Agent-` + sid, sid, nil
}

func Server(conn net.Conn) (control.Peer, error) {
	return identifyPipe(conn, windows.GetNamedPipeServerProcessId)
}

func Client(conn net.Conn) (control.Peer, error) {
	return identifyPipe(conn, windows.GetNamedPipeClientProcessId)
}

func identifyPipe(conn net.Conn, pidFunc func(windows.Handle, *uint32) error) (control.Peer, error) {
	fd, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return control.Peer{}, errors.New("缺少本机管道句柄")
	}
	var pid uint32
	if err := pidFunc(windows.Handle(fd.Fd()), &pid); err != nil {
		return control.Peer{}, err
	}
	return identifyProcess(pid)
}

func identifyProcess(pid uint32) (control.Peer, error) {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return control.Peer{}, err
	}
	defer windows.CloseHandle(p)
	var session, local uint32
	if err = windows.ProcessIdToSessionId(pid, &session); err != nil {
		return control.Peer{}, err
	}
	if err = windows.ProcessIdToSessionId(uint32(os.Getpid()), &local); err != nil {
		return control.Peer{}, err
	}
	if session != local {
		return control.Peer{}, errors.New("HypoMux 已在同一用户的另一登录会话运行")
	}
	var token windows.Token
	if err = windows.OpenProcessToken(p, windows.TOKEN_QUERY, &token); err != nil {
		return control.Peer{}, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return control.Peer{}, err
	}
	self, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return control.Peer{}, err
	}
	if !self.User.Sid.Equals(user.User.Sid) {
		return control.Peer{}, errors.New("管道用户不匹配")
	}
	image := make([]uint16, 32768)
	n := uint32(len(image))
	if err = windows.QueryFullProcessImageName(p, 0, &image[0], &n); err != nil {
		return control.Peer{}, err
	}
	path := windows.UTF16ToString(image[:n])
	own, err := os.Executable()
	if err != nil {
		return control.Peer{}, err
	}
	role, err := RoleForImage(filepath.Dir(own), path)
	if err != nil {
		return control.Peer{}, err
	}
	elevated, err := startup.TokenElevation(token)
	if err != nil {
		return control.Peer{}, err
	}
	return control.Peer{Role: role, PID: pid, Elevated: elevated}, nil
}

func RoleForImage(root, path string) (control.Role, error) {
	var role control.Role
	switch strings.ToLower(filepath.Base(path)) {
	case "hypomux.exe":
		role = control.Launcher
	case "hypomux-ui.exe":
		role = control.Desktop
	case "hypomux-cli.exe":
		role = control.CLI
	case "hypomux-mcp.exe":
		role = control.MCP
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

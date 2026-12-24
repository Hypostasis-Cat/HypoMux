//go:build windows

package systemproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/startup"
	"golang.org/x/sys/windows"
)

// These are inherited handles, not PIDs to open later. The child can only
// wait on its cancellation event and identify/wait for its actual parent.
type watchRequest struct {
	Owner  string
	Parent windows.Handle
	Cancel windows.Handle
}

func arm(owner string) (*Guard, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return startGuard(owner, exec.Command(exe, GuardArgument))
}

func inherit(handle windows.Handle, access uint32) (windows.Handle, error) {
	var dup windows.Handle
	current := windows.CurrentProcess()
	err := windows.DuplicateHandle(current, handle, current, &dup, access, true, 0)
	return dup, err
}

type readySignal chan struct{}

func (ready readySignal) Write(p []byte) (int, error) {
	if len(p) == 1 && p[0] == 'R' {
		select {
		case ready <- struct{}{}:
		default:
		}
	}
	return len(p), nil
}

func startGuard(owner string, cmd *exec.Cmd) (*Guard, error) {
	parent, err := inherit(windows.CurrentProcess(), windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(parent)
	cancel, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = windows.CloseHandle(cancel)
		}
	}()
	event, err := inherit(cancel, windows.SYNCHRONIZE)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(event)
	body, err := json.Marshal(watchRequest{Owner: owner, Parent: parent, Cancel: event})
	if err != nil {
		return nil, err
	}

	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:                 true,
		AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(parent), syscall.Handle(event)},
	}
	ready := make(readySignal, 1)
	cmd.Stdin = bytes.NewReader(body)
	cmd.Stdout = ready
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动系统代理恢复助手失败：%w", err)
	}
	g := &Guard{owner: owner, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(g.done) }()
	keep = true
	g.dismiss = func() {
		_ = windows.SetEvent(cancel)
		_ = windows.CloseHandle(cancel)
		select {
		case <-g.done:
		case <-time.After(2 * time.Second):
			// Only our own child, and only after a disarm or a failed handshake.
			_ = cmd.Process.Kill()
			<-g.done
		}
	}
	select {
	case <-ready:
		if err := g.Check(); err != nil {
			g.Dismiss()
			return nil, err
		}
		return g, nil
	case <-g.done:
		g.Dismiss()
		return nil, errors.New("系统代理恢复助手未就绪")
	case <-time.After(5 * time.Second):
		g.Dismiss()
		return nil, errors.New("等待系统代理恢复助手超时")
	}
}

// RunGuard is a narrow child entry point. It never opens a network service,
// loads settings, acquires the Agent pipe or attempts to elevate.
func RunGuard() error {
	in, err := os.Stdin.Stat()
	if err != nil || in.Mode()&os.ModeNamedPipe == 0 {
		return errors.New("missing guard control pipe")
	}
	if err := startup.CheckProxyRecovery(); err != nil {
		return err
	}
	return watchOwner(os.Stdin, os.Stdout, func(owner string) error {
		_, err := restoreForOwner(owner)
		return err
	})
}

// Use the inherited process handle, not a fresh lookup by PID. An elevated
// helper is only valid for its own elevated Agent in the same user session.
func checkGuardParent(handle windows.Handle, pid uint32) error {
	var ownerSession, session uint32
	if err := windows.ProcessIdToSessionId(pid, &ownerSession); err != nil {
		return err
	}
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); err != nil {
		return err
	}
	if session != ownerSession {
		return errors.New("proxy helper session mismatch")
	}
	var parent windows.Token
	if err := windows.OpenProcessToken(handle, windows.TOKEN_QUERY, &parent); err != nil {
		return err
	}
	defer parent.Close()
	self := windows.GetCurrentProcessToken()
	user, err := self.GetTokenUser()
	if err != nil {
		return err
	}
	owner, err := parent.GetTokenUser()
	if err != nil {
		return err
	}
	elevated, err := startup.TokenElevation(self)
	if err != nil {
		return err
	}
	ownerElevated, err := startup.TokenElevation(parent)
	if err != nil {
		return err
	}
	if !user.User.Sid.Equals(owner.User.Sid) || elevated != ownerElevated {
		return errors.New("proxy helper identity or privilege mismatch")
	}
	return nil
}

func watchOwner(input io.Reader, output io.Writer, recoverOwner func(string) error) error {
	var req watchRequest
	if err := json.NewDecoder(io.LimitReader(input, 1024)).Decode(&req); err != nil {
		return err
	}
	if len(req.Owner) < 24 || len(req.Owner) > 128 || req.Cancel == 0 || req.Parent == 0 || req.Parent == req.Cancel {
		return errors.New("invalid proxy owner request")
	}
	id, err := windows.GetProcessId(req.Parent)
	if err != nil || id == 0 || int(id) != os.Getppid() {
		return errors.New("invalid proxy owner process")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path := make([]uint16, 32768)
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(req.Parent, 0, &path[0], &size); err != nil || !strings.EqualFold(windows.UTF16ToString(path[:size]), exe) {
		return errors.New("proxy helper parent mismatch")
	}
	defer windows.CloseHandle(req.Parent)
	defer windows.CloseHandle(req.Cancel)
	if err := checkGuardParent(req.Parent, id); err != nil {
		return err
	}
	handles := []windows.Handle{req.Cancel, req.Parent}
	if state, err := windows.WaitForMultipleObjects(handles, false, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) {
		return errors.New("proxy owner unavailable")
	}
	if _, err := output.Write([]byte{'R'}); err != nil {
		return err
	}
	state, err := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
	if err != nil {
		return err
	}
	switch state {
	case windows.WAIT_OBJECT_0:
		return nil
	case windows.WAIT_OBJECT_0 + 1:
		return recoverOwner(req.Owner)
	default:
		return fmt.Errorf("unexpected proxy owner wait result %d", state)
	}
}

//go:build windows

package update

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/maintenance"
	"golang.org/x/sys/windows"
)

// The helper spans the gap between the old Agent releasing its lease and
// NSIS acquiring its own installer mutex. Kernel handles disappear on crash.
func claimHandoff() (windows.Handle, error) {
	if err := maintenance.Check(); err != nil {
		return 0, err
	}
	name, err := windows.UTF16PtrFromString(maintenance.Handoff)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		if h != 0 {
			windows.CloseHandle(h)
		}
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return 0, maintenance.ErrActive
		}
		return 0, err
	}
	return h, nil
}

func imagePath(process windows.Handle) (string, error) {
	image := make([]uint16, 32768)
	n := uint32(len(image))
	if err := windows.QueryFullProcessImageName(process, 0, &image[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(image[:n]), nil
}

func matchesUI(agent, ui string) bool {
	return filepath.IsAbs(agent) && strings.EqualFold(filepath.Base(agent), "hypomux.exe") &&
		strings.EqualFold(filepath.Join(filepath.Dir(agent), "hypomux-ui.exe"), filepath.Clean(ui))
}

// The PID belongs to the authenticated control peer. Hold the exact process
// handle through the wait and independently verify its installation directory.
func openUI(parent windows.Handle, pid uint32) (windows.Handle, error) {
	path, err := imagePath(parent)
	if err != nil {
		return 0, err
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return 0, nil
	} // Already exited.
	if err != nil {
		return 0, err
	}
	ui, err := imagePath(h)
	if err != nil || !matchesUI(path, ui) {
		windows.CloseHandle(h)
		if err != nil {
			return 0, err
		}
		return 0, errors.New("无法确认更新界面与后台属于同一安装")
	}
	return h, nil
}

func waitForExit(timeout time.Duration, processes ...windows.Handle) error {
	deadline := time.Now().Add(timeout)
	for _, process := range processes {
		if process == 0 {
			continue
		}
		status, err := windows.WaitForSingleObject(process, uint32(max(0, time.Until(deadline).Milliseconds())))
		if err != nil {
			return err
		}
		if status != windows.WAIT_OBJECT_0 {
			return fmt.Errorf("等待 HypoMux 退出失败（状态 %d），未启动安装程序", status)
		}
	}
	return nil
}

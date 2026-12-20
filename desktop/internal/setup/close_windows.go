//go:build windows

package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func matchesInstallation(image string, dirs ...string) bool {
	if !filepath.IsAbs(image) {
		return false
	}
	switch strings.ToLower(filepath.Base(image)) {
	case "hypomux.exe", "hypomux-ui.exe":
	default:
		return false
	}
	for _, dir := range dirs {
		if filepath.IsAbs(dir) && strings.EqualFold(filepath.Dir(image), filepath.Clean(dir)) {
			return true
		}
	}
	return false
}

// Only ask windows in this interactive desktop and this installation to shut
// down. The installer never launches an old binary to close it, and never uses
// a process-name-wide kill. A locked binary still fails transaction preflight.
func closeInstalledWindows(dirs ...string) error {
	if len(dirs) == 0 || !filepath.IsAbs(dirs[0]) {
		return errors.New("missing absolute install directory")
	}
	user32 := windows.NewLazySystemDLL("user32.dll")
	title := user32.NewProc("GetWindowTextW")
	closeWindow := user32.NewProc("PostMessageW")
	type target struct {
		pid     uint32
		hwnd    windows.HWND
		process windows.Handle
		tray    bool
	}
	var targets []target
	defer func() {
		for _, t := range targets {
			windows.CloseHandle(t.process)
		}
	}()
	// The command is single-shot. Hold the process handles through delivery
	// and the wait so a recycled PID cannot be mistaken for the old process.
	visit := windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		var name [128]uint16
		copied, _ := windows.GetClassName(hwnd, &name[0], int32(len(name)))
		tray := copied > 0 && windows.UTF16ToString(name[:copied]) == "HypoMux.Agent.Tray"
		if !tray {
			n, _, _ := title.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
			if n == 0 || windows.UTF16ToString(name[:n]) != "HypoMux" {
				return 1
			}
		}
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil || pid == uint32(os.Getpid()) {
			return 1
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
		if err != nil {
			return 1
		}
		image := make([]uint16, 32768)
		size := uint32(len(image))
		if windows.QueryFullProcessImageName(h, 0, &image[0], &size) != nil || !matchesInstallation(windows.UTF16ToString(image[:size]), dirs...) {
			windows.CloseHandle(h)
			return 1
		}
		targets = append(targets, target{pid, hwnd, h, tray})
		return 1
	})
	if err := windows.EnumWindows(visit, nil); err != nil {
		return err
	}
	deadline := time.Now().Add(45 * time.Second)
	for _, tray := range []bool{true, false} {
		for _, t := range targets {
			if t.tray != tray {
				continue
			}
			var pid uint32
			if _, err := windows.GetWindowThreadProcessId(t.hwnd, &pid); err == nil && pid == t.pid {
				const wmClose = 0x0010
				closeWindow.Call(uintptr(t.hwnd), wmClose, 0, 0)
			}
		}
	}
	for _, t := range targets {
		timeout := max(0, time.Until(deadline).Milliseconds())
		status, err := windows.WaitForSingleObject(t.process, uint32(timeout))
		if err != nil {
			return err
		}
		if status != windows.WAIT_OBJECT_0 {
			return fmt.Errorf("HypoMux (PID %d) has not exited, please quit from its tray menu", t.pid)
		}
	}
	return nil
}

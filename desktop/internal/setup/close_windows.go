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
	switch strings.ToLower(filepath.Base(image)) {
	case "hypomux.exe", "hypomux-ui.exe":
		return sameDirectory(image, dirs...)
	default:
		return false
	}
}

func sameDirectory(image string, dirs ...string) bool {
	if !filepath.IsAbs(image) {
		return false
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		if strings.EqualFold(filepath.Dir(image), filepath.Clean(dir)) {
			return true
		}
		// The command line and the process table may use different spellings
		// of the same local directory (for example, a short DOS path).
		wanted, err := os.Stat(dir)
		actual, imageErr := os.Stat(filepath.Dir(image))
		if err == nil && imageErr == nil && os.SameFile(wanted, actual) {
			return true
		}
	}
	return false
}

// Only ask windows in this interactive desktop and this installation to shut
// down. The installer never launches an old binary to close it, and never uses
// a process-name-wide kill. A separate check covers other desktops and users.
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
	return checkRemainingClients(dirs...)
}

// Window enumeration is confined to this interactive desktop. Never stop a
// shared service or proceed with uninstall while an unobserved client still
// owns this installation. In particular, never terminate another user's Agent.
func checkRemainingClients(dirs ...string) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == uint32(os.Getpid()) {
			continue
		}
		name := windows.UTF16ToString(entry.ExeFile[:])
		switch strings.ToLower(name) {
		case "hypomux.exe", "hypomux-ui.exe", "hypomux-cli.exe":
			image, err := runningImage(entry.ProcessID)
			if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
				continue // exited between snapshot and OpenProcess
			}
			if err != nil {
				return fmt.Errorf("cannot confirm installation of %s (PID %d): %w", name, entry.ProcessID, err)
			}
			if sameDirectory(image, dirs...) {
				return fmt.Errorf("%s (PID %d) is still running, close it in its Windows session and retry", name, entry.ProcessID)
			}
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return err
	}
	return nil
}

func runningImage(pid uint32) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	image := make([]uint16, 32768)
	n := uint32(len(image))
	if err := windows.QueryFullProcessImageName(h, 0, &image[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(image[:n]), nil
}

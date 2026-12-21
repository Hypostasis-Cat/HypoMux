//go:build windows

// Package maintenance lets launchers check the installer and update handoff
// without loading the updater, setup engine or any configuration.
package maintenance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const (
	// Only the presence of this file is public. The machine journal and
	// backups stay under the administrator-only SetupTransaction directory.
	SetupMarker = "setup.pending"
	Installer   = `Global\HypoMux-Installer-4C1461C5-0555-4F4C-9D47-6619C5167414`
	Handoff     = `Global\HypoMux-Update-Handoff-4C1461C5-0555-4F4C-9D47-6619C5167414`
)

var ErrActive = errors.New("HypoMux 正在安装或更新，请稍后重试")

func Check() error {
	if err := check(Installer, Handoff); err != nil {
		return err
	}
	for _, folder := range []*windows.KNOWNFOLDERID{windows.FOLDERID_ProgramData, windows.FOLDERID_LocalAppData} {
		base, err := windows.KnownFolderPath(folder, 0)
		if err != nil {
			return fmt.Errorf("无法定位安装状态目录：%w", err)
		}
		if err := checkMarker(filepath.Join(base, "HypoMux", SetupMarker)); err != nil {
			return err
		}
	}
	return nil
}

func checkMarker(path string) error {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("无法确认安装是否完成：%w", err)
	}
	return fmt.Errorf("%w。上次安装中断，请重新运行安装程序完成恢复", ErrActive)
}

func check(names ...string) error {
	for _, name := range names {
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return err
		}
		h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, p)
		switch {
		case err == nil:
			windows.CloseHandle(h)
			return ErrActive
		case errors.Is(err, windows.ERROR_FILE_NOT_FOUND):
			continue
		case errors.Is(err, windows.ERROR_ACCESS_DENIED):
			// An elevated installer may not grant our token access to the
			// object. Inability to open an existing mutex cannot allow a start.
			return ErrActive
		default:
			return fmt.Errorf("无法确认安装状态：%w", err)
		}
	}
	return nil
}

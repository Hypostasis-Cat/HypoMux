//go:build windows

// Package maintenance lets launchers check the installer and update handoff
// without loading the updater, setup engine or any configuration.
package maintenance

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

const (
	Installer = `Global\HypoMux-Installer-4C1461C5-0555-4F4C-9D47-6619C5167414`
	Handoff   = `Global\HypoMux-Update-Handoff-4C1461C5-0555-4F4C-9D47-6619C5167414`
)

var ErrActive = errors.New("HypoMux 正在安装或更新，请稍后重试")

func Check() error {
	return check(Installer, Handoff)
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

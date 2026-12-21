//go:build windows

package systemproxy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
	"golang.org/x/sys/windows"
)

const (
	proxySettingsLockTimeout = 2 * time.Second
	proxySettingsLockRetry   = 25 * time.Millisecond
)

func proxySettingsLockPath() string {
	return filepath.Join(storage.Directory(), "proxy-settings.lock")
}

// The Agent, its crash recovery helper and the offline recovery command
// serialize the journal and registry as one transaction. A failed lock
// must never authorize writes. Windows drops the byte lock on process exit.
func acquireProxySettingsLock() (func(), error) {
	if err := os.MkdirAll(filepath.Dir(proxySettingsLockPath()), 0o700); err != nil {
		return nil, fmt.Errorf("无法独占系统代理恢复记录，请稍后重试：%w", err)
	}
	file, err := os.OpenFile(proxySettingsLockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("无法独占系统代理恢复记录，请稍后重试：%w", err)
	}
	handle := windows.Handle(file.Fd())
	overlapped := new(windows.Overlapped)
	deadline := time.Now().Add(proxySettingsLockTimeout)
	for {
		err := windows.LockFileEx(
			handle,
			windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0, 1, 0, overlapped,
		)
		if err == nil {
			return func() {
				_ = windows.UnlockFileEx(handle, 0, 1, 0, overlapped)
				_ = file.Close()
			}, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) || !time.Now().Before(deadline) {
			_ = file.Close()
			return nil, fmt.Errorf("无法独占系统代理恢复记录，请稍后重试：%w", err)
		}
		time.Sleep(proxySettingsLockRetry)
	}
}

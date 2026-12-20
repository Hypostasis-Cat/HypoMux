//go:build windows

package storage

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Claim excludes the running Agent and an offline recovery helper from
// changing the same user's proxy and recovery records concurrently. The
// kernel releases this lease if the process terminates unexpectedly.
func Claim() (func(), error) {
	dir := Directory()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "agent.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	h := windows.Handle(f.Fd())
	ov := new(windows.Overlapped)
	if err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ov); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("用户网络状态正由其他实例管理：%w", err)
	}
	return func() { _ = windows.UnlockFileEx(h, 0, 1, 0, ov); _ = f.Close() }, nil
}

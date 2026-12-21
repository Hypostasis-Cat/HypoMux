//go:build windows

package platform

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// This works even if WebView2 is unavailable. The path is resolved by the
// configuration store, never supplied by a pipe client.
func PromptProfileRepair(path string, cause error) bool {
	title, _ := windows.UTF16PtrFromString("HypoMux · 配置只读")
	detail := fmt.Sprintf("无法加载配置，已保留原文件，网络功能已暂停。\n\n%s\n%s\n\n请先备份文件，再修正内容或从已知可用的备份恢复。\n\n选择“是”打开所在文件夹，修复后选择“否”重新读取。\n选择“取消”可留在只读模式，稍后从托盘重试。", path, cause)
	message, _ := windows.UTF16PtrFromString(strings.ReplaceAll(detail, "\x00", ""))
	for {
		answer, _ := windows.MessageBox(0, message, title, windows.MB_YESNOCANCEL|windows.MB_ICONWARNING)
		switch answer {
		case 6: // IDYES
			root, err := windows.GetWindowsDirectory()
			if err == nil {
				cmd := exec.Command(filepath.Join(root, "explorer.exe"), filepath.Dir(path))
				if err = cmd.Start(); err == nil {
					_ = cmd.Process.Release()
				}
			}
			if err != nil {
				ShowErrorMessage("HypoMux", err.Error())
			}
		case 7: // IDNO
			return true
		default:
			return false
		}
	}
}

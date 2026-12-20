package wails

import (
	"fmt"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

var _ platform.DesktopHost = (*DesktopHost)(nil)

// DesktopHost contains only the Wails window and local dialogs. The tray
// belongs to the Agent and remains usable without WebView2.
type DesktopHost struct {
	app          *application.App
	window       application.Window
	startupShown atomic.Bool
	quitting     atomic.Bool
	fitOnce      sync.Once
}

func NewDesktopHost(app *application.App, window application.Window) *DesktopHost {
	return &DesktopHost{app: app, window: window}
}

//wails:ignore
func (d *DesktopHost) OnClose(onClose func()) {
	d.window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if d.quitting.Load() {
			return
		}
		event.Cancel()
		d.window.Hide()
		go func() { onClose(); d.Quit() }()
	})
}

func (d *DesktopHost) Minimise() {
	d.window.Minimise()
}

func (d *DesktopHost) ToggleMaximise() {
	d.window.ToggleMaximise()
}

func (d *DesktopHost) HideToTray() {
	d.window.Hide()
}

func (d *DesktopHost) Show() {
	d.startupShown.Store(true)
	d.fitToScreen()
	d.window.Show().Focus()
}

func (d *DesktopHost) ShowStartup() {
	if !d.startupShown.CompareAndSwap(false, true) {
		return
	}
	d.fitToScreen()
	d.window.Show().Focus()
}

func (d *DesktopHost) Quit() {
	if !d.quitting.CompareAndSwap(false, true) {
		return
	}
	d.app.Quit()
}

func (d *DesktopHost) OpenJSONFile(title string) (string, error) {
	return d.app.Dialog.OpenFile().
		AttachToWindow(d.window).
		SetTitle(title).
		SetButtonText("导入").
		AddFilter("JSON 文件 (*.json)", "*.json").
		PromptForSingleSelection()
}

func (d *DesktopHost) SaveJSONFile(title string, filename string) (string, error) {
	return d.app.Dialog.SaveFileWithOptions(&application.SaveFileDialogOptions{
		Title:      title,
		Filename:   filename,
		ButtonText: "导出",
		Window:     d.window,
		Filters: []application.FileFilter{
			{DisplayName: "JSON 文件 (*.json)", Pattern: "*.json"},
		},
		CanCreateDirectories: true,
	}).PromptForSingleSelection()
}

func (d *DesktopHost) SaveTextFile(title string, filename string) (string, error) {
	return d.app.Dialog.SaveFileWithOptions(&application.SaveFileDialogOptions{
		Title:      title,
		Filename:   filename,
		ButtonText: "导出",
		Window:     d.window,
		Filters: []application.FileFilter{
			{DisplayName: "日志文件 (*.log)", Pattern: "*.log"},
			{DisplayName: "文本文件 (*.txt)", Pattern: "*.txt"},
		},
		CanCreateDirectories: true,
	}).PromptForSingleSelection()
}

func (d *DesktopHost) OpenDirectory(path string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("explorer.exe", path)
	case "darwin":
		command = exec.Command("open", path)
	default:
		command = exec.Command("xdg-open", path)
	}
	if err := command.Start(); err != nil {
		return fmt.Errorf("打开目录失败：%w", err)
	}
	// 打开目录的进程无需等待结果；显式释放避免进程资源滞留到 GC。
	_ = command.Process.Release()
	return nil
}

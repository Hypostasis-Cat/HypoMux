package wails

import (
	"fmt"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform/wails/acrylic"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

var _ platform.DesktopHost = (*DesktopHost)(nil)

// DesktopHost contains only the Wails window and local dialogs. The tray
// belongs to the Agent and remains usable without WebView2.
type DesktopHost struct {
	app      *application.App
	window   application.Window
	canvas   atomic.Value // application.RGBA
	quitting atomic.Bool  // Agent shutdown overrides any pending activation.
	onMain   func(func())

	// The window thread serializes showing, hiding and the final quit decision.
	startupShown bool
	closing      bool
	reopen       bool
	fitOnce      sync.Once
	acrylic      acrylic.Layer
}

func NewDesktopHost(app *application.App, window application.Window) *DesktopHost {
	host := &DesktopHost{app: app, window: window, onMain: application.InvokeSync}
	// Wails releases the single-instance lock before running shutdown hooks.
	app.OnShutdown(host.acrylic.Close)
	return host
}

// onClose reports whether closing the window also requested Agent shutdown.
//
//wails:ignore
func (d *DesktopHost) OnClose(onClose func() bool) {
	d.window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		// App.Quit destroys windows directly, bypassing WindowClosing hooks.
		event.Cancel()
		d.requestQuit(onClose)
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
	d.onMain(func() { d.show(false) })
}

func (d *DesktopHost) ShowStartup() {
	d.onMain(func() { d.show(true) })
}

func (d *DesktopHost) show(startup bool) {
	if d.quitting.Load() || (startup && d.startupShown) {
		return
	}
	if d.closing {
		// Only an explicit activation can reverse a pending window-only close.
		if !startup {
			d.reopen = true
		}
		return
	}
	d.startupShown = true
	d.fitToScreen()
	d.window.Show().Focus()
}

func (d *DesktopHost) Quit() { d.requestQuit(nil) }

// Alt+F4 and Agent shutdown bypass the React caption. Keep the WebView alive
// while its last debounced appearance write finishes. Do not fire the close
// preference again if the Agent has already asked this window to exit.
func (d *DesktopHost) requestQuit(onClose func() bool) {
	if onClose == nil {
		d.quitting.Store(true)
	}
	d.onMain(func() {
		if d.closing {
			return
		}
		d.closing = true
		go d.finishClose(d.app.Event, onClose, d.app.Quit)
	})
}

func (d *DesktopHost) finishClose(events appearanceEvents, onClose func() bool, quit func()) {
	waitForAppearanceFlush(events, 2500*time.Millisecond)
	// The caption requests close before its animation starts. Let it paint
	// through the acknowledgement and avoid a hide/show flash if reactivated.
	d.onMain(func() {
		if !d.reopen || d.quitting.Load() {
			d.window.Hide()
		}
	})
	if !d.quitting.Load() && onClose != nil && onClose() {
		d.quitting.Store(true)
	}
	d.onMain(func() {
		if d.reopen && !d.quitting.Load() {
			d.closing, d.reopen = false, false
			d.show(false)
			return
		}
		d.quitting.Store(true)
		quit()
	})
}

type appearanceEvents interface {
	On(string, func(*application.CustomEvent)) func()
	Emit(string, ...any) bool
}

func waitForAppearanceFlush(events appearanceEvents, budget time.Duration) {
	ack := make(chan struct{})
	complete := sync.OnceFunc(func() { close(ack) })
	unsubscribe := events.On("hypomux:appearance-flushed", func(*application.CustomEvent) { complete() })
	defer unsubscribe()
	if events.Emit("hypomux:flush-appearance") {
		return // A Wails hook canceled dispatch.
	}
	select {
	case <-ack:
	case <-time.After(budget):
		// A failed frontend must not prevent exit.
	}
}

func dialogText(language, zh, en string) string {
	if language == "en" {
		return en
	}
	return zh
}

func (d *DesktopHost) OpenJSONFile(language string) (string, error) {
	return d.app.Dialog.OpenFile().
		AttachToWindow(d.window).
		SetTitle(dialogText(language, "导入 HypoMux 分流规则", "Import HypoMux routing rules")).
		SetButtonText(dialogText(language, "导入", "Import")).
		AddFilter(dialogText(language, "JSON 文件 (*.json)", "JSON files (*.json)"), "*.json").
		PromptForSingleSelection()
}

func (d *DesktopHost) SaveJSONFile(language string, filename string) (string, error) {
	return d.app.Dialog.SaveFileWithOptions(&application.SaveFileDialogOptions{
		Title:      dialogText(language, "导出 HypoMux 分流规则", "Export HypoMux routing rules"),
		Filename:   filename,
		ButtonText: dialogText(language, "导出", "Export"),
		Window:     d.window,
		Filters: []application.FileFilter{
			{DisplayName: dialogText(language, "JSON 文件 (*.json)", "JSON files (*.json)"), Pattern: "*.json"},
		},
		CanCreateDirectories: true,
	}).PromptForSingleSelection()
}

func (d *DesktopHost) SaveTextFile(language string, filename string) (string, error) {
	return d.app.Dialog.SaveFileWithOptions(&application.SaveFileDialogOptions{
		Title:      dialogText(language, "导出 HypoMux 诊断日志", "Export HypoMux support logs"),
		Filename:   filename,
		ButtonText: dialogText(language, "导出", "Export"),
		Window:     d.window,
		Filters: []application.FileFilter{
			{DisplayName: dialogText(language, "日志文件 (*.log)", "Log files (*.log)"), Pattern: "*.log"},
			{DisplayName: dialogText(language, "文本文件 (*.txt)", "Text files (*.txt)"), Pattern: "*.txt"},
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

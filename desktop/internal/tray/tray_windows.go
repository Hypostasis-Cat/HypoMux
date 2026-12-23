//go:build windows

package tray

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32        = windows.NewLazySystemDLL("user32.dll")
	shell32       = windows.NewLazySystemDLL("shell32.dll")
	postMessage   = user32.NewProc("PostMessageW")
	defWindowProc = user32.NewProc("DefWindowProcW")
	activePopup   = user32.NewProc("TrackPopupMenu")
	destroyWindow = user32.NewProc("DestroyWindow")
	notifyIcon    = shell32.NewProc("Shell_NotifyIconW")
	wts           = windows.NewLazySystemDLL("wtsapi32.dll")
)

// NewCallback retains its argument for the lifetime of the process. Keep one
// permanent dispatcher and detach all per-window state when leaving the loop,
// including when the user repairs the profile and retries in this process.
type windowHandler func(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr

var (
	windowHandlers sync.Map // HWND -> windowHandler
	trayWindowProc = windows.NewCallback(func(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
		if proc, ok := windowHandlers.Load(hwnd); ok {
			return proc.(windowHandler)(hwnd, msg, wp, lp)
		}
		// Creation and final destruction can precede or follow registration.
		result, _, _ := defWindowProc.Call(hwnd, uintptr(msg), wp, lp)
		return result
	})
)

const (
	wmClose           = 0x10
	wmDestroy         = 2
	wmTimer           = 0x113
	wmTray            = 0x8041
	wmTrayUpdate      = 0x8042
	wmEndSession      = 0x16
	wmQueryEndSession = 0x11
	wmSessionChange   = 0x02b1
	mouseLeftUp       = 0x0202
	mouseRightUp      = 0x0205
)

type point struct{ X, Y int32 }
type message struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          point
	Private        uint32
}
type windowClass struct {
	Style                              uint32
	Proc                               uintptr
	ExtraClass, ExtraWindow            int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Class                        *uint16
}
type notification struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	Title               [64]uint16
	InfoFlags           uint32
	GUID                windows.GUID
	Balloon             uintptr
}

func wide(value string) *uint16 {
	p, _ := windows.UTF16PtrFromString(value)
	return p
}

func notify(hwnd, icon, op uintptr, text string) bool {
	n := notification{Window: hwnd, ID: 1, Flags: 1 | 2 | 4, Callback: wmTray, Icon: icon}
	n.Size = uint32(unsafe.Sizeof(n))
	value, _ := windows.UTF16FromString(text)
	copy(n.Tip[:len(n.Tip)-1], value)
	ok, _, _ := notifyIcon.Call(op, uintptr(unsafe.Pointer(&n)))
	return ok != 0
}

// Keyboard activation (Win+B, Menu) can leave the cursor on a different
// monitor. Anchor to the actual notification icon whenever it is available.
func trayAnchor(hwnd uintptr) (point, bool) {
	var cursor point
	getCursor.Call(uintptr(unsafe.Pointer(&cursor)))
	id := struct {
		size   uint32
		window uintptr
		id     uint32
		guid   windows.GUID
	}{window: hwnd, id: 1}
	id.size = uint32(unsafe.Sizeof(id))
	var r rect
	getRect := shell32.NewProc("Shell_NotifyIconGetRect")
	if getRect.Find() == nil {
		result, _, _ := getRect.Call(uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&r)))
		if result == 0 && r.right > r.left && r.bottom > r.top {
			away := cursor.X < r.left || cursor.X >= r.right || cursor.Y < r.top || cursor.Y >= r.bottom
			return point{(r.left + r.right) / 2, (r.top + r.bottom) / 2}, away
		}
	}
	return cursor, false
}

func (panel *popup) nativeMenu(ctx context.Context, p point, a Actions) {
	hwnd := panel.window
	handle, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if handle == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(handle)
	appendItem := func(flags, id uintptr, text string) {
		user32.NewProc("AppendMenuW").Call(handle, flags, id, uintptr(unsafe.Pointer(wide(text))))
	}
	s := a.Current()
	status, cmd, _, enabled := s.label()
	appendItem(1, 0, status)
	if s.Phase != "repair" {
		appendItem(1, 0, s.strategyLabel())
	}
	if s.live() {
		appendItem(1, 0, s.rateLabel())
		for id := sourceAggregate; id <= sourceNIC; id++ {
			if !s.enabled(id) {
				continue
			}
			_, label, selected := s.sourceOption(id)
			var flags uintptr
			if selected {
				flags = 0x8 // MF_CHECKED
			}
			appendItem(flags, uintptr(id), label)
		}
	}
	appendItem(0x800, 0, "")
	var flags uintptr
	if !enabled {
		flags = 1
	}
	appendItem(flags, uintptr(primary), cmd)
	if s.enabled(openApp) {
		appendItem(0, uintptr(openApp), s.caption(openApp))
	}
	appendItem(0x800, 0, "")
	appendItem(0, uintptr(quitApp), s.quitLabel())
	setForeground.Call(hwnd)
	id, _, _ := activePopup.Call(handle, 0x100|2, uintptr(p.X), uintptr(p.Y), 0, hwnd, 0)
	postMessage.Call(hwnd, 0, 0, 0)
	if id != 0 && ctx.Err() == nil {
		panel.dispatch(a, s, itemID(id))
	}
}

// Run owns a hidden top-level window on one OS thread for shell restart,
// logoff and session change messages. Tray callbacks never run network I/O
// on the Windows message thread.
func Run(ctx context.Context, a Actions) error {
	return runWindow(ctx, a, notify)
}

func runWindow(ctx context.Context, a Actions, publish func(hwnd, icon, op uintptr, text string) bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if dpiContext.Find() == nil {
		if previous, _, _ := dpiContext.Call(^uintptr(3)); previous != 0 {
			defer dpiContext.Call(previous)
		}
	}
	instance, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	panel := popup{instance: instance}
	exe, _ := os.Executable()
	var icon uintptr
	count, _, _ := shell32.NewProc("ExtractIconExW").Call(uintptr(unsafe.Pointer(wide(exe))), 0, 0, uintptr(unsafe.Pointer(&icon)), 1)
	if count == 1 && icon != 0 {
		defer user32.NewProc("DestroyIcon").Call(icon)
	} else {
		icon, _, _ = user32.NewProc("LoadIconW").Call(0, 32512)
	}
	name := wide("HypoMux.Agent.Tray")
	restart, _, _ := user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(wide("TaskbarCreated"))))
	var last string
	var added bool
	refresh := func(hwnd uintptr) {
		current := a.Current()
		panel.refresh(current)
		label, _, _, _ := current.label()
		if !added {
			added = publish(hwnd, icon, 0, label)
		} else if label != last {
			added = publish(hwnd, icon, 1, label)
		}
		last = label
	}
	proc := func(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
		if result, handled := panel.handle(ctx, a, hwnd, msg, wp, lp); handled {
			return result
		}
		switch msg {
		case wmTrayUpdate:
			if panel.visible {
				panel.refresh(a.Current())
			}
		case wmTray:
			if ctx.Err() != nil {
				return 0
			}
			if lp == mouseLeftUp || lp == 0x401 {
				panel.hide()
				go a.Show()
			} else if lp == mouseRightUp || lp == wmContextMenu {
				panel.open(ctx, a, lp == wmContextMenu)
			}
		case wmClose:
			panel.hide()
			if ctx.Err() == nil {
				go a.Quit()
			} else {
				user32.NewProc("PostQuitMessage").Call(0)
			}
		case wmQueryEndSession:
			return 1
		case wmEndSession:
			if wp != 0 {
				panel.hide()
				go a.endSession()
			}
		case wmSessionChange:
			panel.hide()
			// Console / remote disconnection and logoff are different from locking.
			if wp == 2 || wp == 4 || wp == 6 {
				go a.endSession()
			}
		case wmDestroy:
			user32.NewProc("PostQuitMessage").Call(0)
		case wmTimer:
			refresh(hwnd)
		default:
			if restart != 0 && uintptr(msg) == restart {
				panel.hide()
				added = false
				refresh(hwnd)
				return 0
			}
			result, _, _ := defWindowProc.Call(hwnd, uintptr(msg), wp, lp)
			return result
		}
		return 0
	}
	cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
	class := windowClass{Proc: trayWindowProc, Instance: instance, Class: name, Cursor: cursor}
	ok, _, err := user32.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&class)))
	if ok == 0 {
		return fmt.Errorf("注册托盘窗口失败：%w", err)
	}
	defer user32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(name)), instance)
	// WS_EX_TOOLWINDOW keeps the popup out of Alt+Tab. The inactive window
	// still receives taskbar recreation, installer close and logoff messages.
	hwnd, _, err := createWindow.Call(trayExStyle, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(wide("HypoMux"))), 0x80000000|0x02000000, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		return fmt.Errorf("创建托盘窗口失败：%w", err)
	}
	panel.window = hwnd
	windowHandlers.Store(hwnd, windowHandler(proc))
	defer func() {
		panel.hide()
		if added {
			publish(hwnd, icon, 2, "")
		}
		windowHandlers.Delete(hwnd)
		destroyWindow.Call(hwnd)
	}()
	wts.NewProc("WTSRegisterSessionNotification").Call(hwnd, 0)
	defer wts.NewProc("WTSUnRegisterSessionNotification").Call(hwnd)
	user32.NewProc("SetTimer").Call(hwnd, 1, 1500, 0)
	refresh(hwnd)
	stop := context.AfterFunc(ctx, func() {
		// Also leave TrackPopupMenu's modal loop in accessibility mode.
		postMessage.Call(hwnd, wmCancelMode, 0, 0)
		postMessage.Call(hwnd, wmClose, 0, 0)
	})
	defer stop()
	get := user32.NewProc("GetMessageW")
	dispatch := user32.NewProc("DispatchMessageW")
	var msg message
	for {
		rc, _, _ := get.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(rc) == -1 {
			return errors.New("托盘消息循环终止")
		}
		if rc == 0 {
			return nil
		}
		if ctx.Err() != nil || !panel.filter(msg, a) {
			dispatch.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
}

func Approve(ctx context.Context, text string) bool {
	if ctx.Err() != nil {
		return false
	}
	// The native dialog uses No as the default. If the caller disconnects
	// or its deadline expires, even a late click on Yes cannot grant access.
	dialog := user32.NewProc("MessageBoxTimeoutW")
	if dialog.Find() != nil {
		return false
	}
	answer := make(chan bool, 1)
	go func() {
		result, _, _ := dialog.Call(0, uintptr(unsafe.Pointer(wide(text))), uintptr(unsafe.Pointer(wide("HypoMux · 确认外部操作"))), 0x00000124|0x10000, 0, 45000)
		answer <- result == 6
	}()
	select {
	case <-ctx.Done():
		return false
	case ok := <-answer:
		return ok && ctx.Err() == nil
	}
}

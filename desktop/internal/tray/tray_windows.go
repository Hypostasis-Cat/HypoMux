//go:build windows

package tray

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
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

const (
	wmClose           = 0x10
	wmDestroy         = 2
	wmTimer           = 0x113
	wmTray            = 0x8041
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

func menu(hwnd uintptr, a Actions) {
	handle, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if handle == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(handle)
	appendItem := func(flags, id uintptr, text string) {
		user32.NewProc("AppendMenuW").Call(handle, flags, id, uintptr(unsafe.Pointer(wide(text))))
	}
	s := a.Current()
	status, cmd, start, enabled := s.label()
	appendItem(1, 0, status)
	appendItem(0x800, 0, "")
	appendItem(0, 1, s.text("打开 HypoMux", "Open HypoMux"))
	var flags uintptr
	if !enabled {
		flags = 1
	}
	appendItem(flags, 2, cmd)
	appendItem(0x800, 0, "")
	appendItem(0, 3, s.text("停止并退出 HypoMux", "Stop and quit HypoMux"))
	var p point
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
	user32.NewProc("SetForegroundWindow").Call(hwnd)
	id, _, _ := activePopup.Call(handle, 0x100|2, uintptr(p.X), uintptr(p.Y), 0, hwnd, 0)
	postMessage.Call(hwnd, 0, 0, 0)
	switch id {
	case 1:
		go a.Show()
	case 2:
		if enabled {
			go a.Command(start)
		}
	case 3:
		go a.Quit()
	}
}

// Run owns a hidden top-level window on one OS thread for shell restart,
// logoff and session change messages. Tray callbacks never run network I/O
// on the Windows message thread.
func Run(ctx context.Context, a Actions) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	instance, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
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
		label, _, _, _ := a.Current().label()
		if !added {
			added = notify(hwnd, icon, 0, label)
		} else if label != last {
			added = notify(hwnd, icon, 1, label)
		}
		last = label
	}
	proc := windows.NewCallback(func(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
		switch msg {
		case wmTray:
			if lp == mouseLeftUp {
				go a.Show()
			} else if lp == mouseRightUp {
				menu(hwnd, a)
			}
		case wmClose:
			if ctx.Err() == nil {
				go a.Quit()
			} else {
				destroyWindow.Call(hwnd)
			}
		case wmQueryEndSession:
			return 1
		case wmEndSession:
			if wp != 0 {
				go a.endSession()
			}
		case wmSessionChange:
			// Console / remote disconnection and logoff are different from locking.
			if wp == 2 || wp == 4 || wp == 6 {
				go a.endSession()
			}
		case wmDestroy:
			if added {
				notify(hwnd, icon, 2, "")
			}
			user32.NewProc("PostQuitMessage").Call(0)
		case wmTimer:
			refresh(hwnd)
		default:
			if restart != 0 && uintptr(msg) == restart {
				added = false
				refresh(hwnd)
				return 0
			}
			result, _, _ := defWindowProc.Call(hwnd, uintptr(msg), wp, lp)
			return result
		}
		return 0
	})
	class := windowClass{Proc: proc, Instance: instance, Class: name}
	ok, _, err := user32.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&class)))
	if ok == 0 {
		return fmt.Errorf("注册托盘窗口失败：%w", err)
	}
	defer user32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(name)), instance)
	hwnd, _, err := user32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		return fmt.Errorf("创建托盘窗口失败：%w", err)
	}
	wts.NewProc("WTSRegisterSessionNotification").Call(hwnd, 0)
	defer wts.NewProc("WTSUnRegisterSessionNotification").Call(hwnd)
	user32.NewProc("SetTimer").Call(hwnd, 1, 1500, 0)
	refresh(hwnd)
	stop := context.AfterFunc(ctx, func() { postMessage.Call(hwnd, wmClose, 0, 0) })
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
		dispatch.Call(uintptr(unsafe.Pointer(&msg)))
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

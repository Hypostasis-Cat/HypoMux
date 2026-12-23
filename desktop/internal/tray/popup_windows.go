//go:build windows

package tray

import (
	"context"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	createWindow  = user32.NewProc("CreateWindowExW")
	showWindow    = user32.NewProc("ShowWindow")
	setWindowPos  = user32.NewProc("SetWindowPos")
	setWindowText = user32.NewProc("SetWindowTextW")
	enableWindow  = user32.NewProc("EnableWindow")
	setForeground = user32.NewProc("SetForegroundWindow")
	getForeground = user32.NewProc("GetForegroundWindow")
	setFocus      = user32.NewProc("SetFocus")
	getCursor     = user32.NewProc("GetCursorPos")
	updateLayer   = user32.NewProc("UpdateLayeredWindow")
	trackMouse    = user32.NewProc("TrackMouseEvent")
	parameters    = user32.NewProc("SystemParametersInfoW")
	dpiContext    = user32.NewProc("SetThreadDpiAwarenessContext")
	monitorDPI    = windows.NewLazySystemDLL("shcore.dll").NewProc("GetDpiForMonitor")
	copyItem      = windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlMoveMemory")
)

const (
	trayExStyle       = 0x80 | 0x80000 // WS_EX_TOOLWINDOW | WS_EX_LAYERED
	wmActivate        = 6
	wmEraseBackground = 0x14
	wmCancelMode      = 0x1f
	wmDrawItem        = 0x2b
	wmCommand         = 0x111
	wmKeyDown         = 0x100
	wmMouseMove       = 0x200
	wmMouseLeave      = 0x2a3
	wmLeftDown        = 0x201
	wmRightDown       = 0x204
	wmDPIChanged      = 0x2e0
	wmDisplayChange   = 0x7e
	wmSettingChange   = 0x1a
	wmSysCommand      = 0x112
	wmContextMenu     = 0x7b
)

type drawItem struct {
	kind, id, item, action, state uint32
	window, dc                    uintptr
	area                          rect
	data                          uintptr
}

type monitorInfo struct {
	size          uint32
	monitor, work rect
	flags         uint32
}

type trackEvent struct {
	size, flags uint32
	window      uintptr
	time        uint32
}

// The same hidden window that receives the shell callbacks becomes the
// popup. Standard Win32 buttons retain their native names, roles, focus,
// activation and mouse capture. No owner callbacks are allocated per open.
type popup struct {
	menuFace
	window, instance      uintptr
	children              [itemCount]uintptr
	frame                 *canvas
	stopWatching          context.CancelFunc
	lastSourceWrite       <-chan struct{}
	visible               bool
	hover, focus, pressed itemID
	keyboard              bool
}

func nativeMenuRequired() bool {
	var contrast struct {
		size, flags uint32
		scheme      *uint16
	}
	contrast.size = uint32(unsafe.Sizeof(contrast))
	parameters.Call(0x42, uintptr(contrast.size), uintptr(unsafe.Pointer(&contrast)), 0)
	var reader uint32
	parameters.Call(0x46, 0, uintptr(unsafe.Pointer(&reader)), 0)
	return contrast.flags&1 != 0 || reader != 0
}

func personalization(path, key string, fallback uint64) uint64 {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if err != nil {
		return fallback
	}
	defer k.Close()
	n, _, err := k.GetIntegerValue(key)
	if err != nil {
		return fallback
	}
	return n
}

func screenAt(p point) (box, int) {
	anchor := rect{p.X, p.Y, p.X + 1, p.Y + 1}
	monitor, _, _ := user32.NewProc("MonitorFromRect").Call(uintptr(unsafe.Pointer(&anchor)), 2)
	var m monitorInfo
	m.size = uint32(unsafe.Sizeof(m))
	if ok, _, _ := user32.NewProc("GetMonitorInfoW").Call(monitor, uintptr(unsafe.Pointer(&m))); ok == 0 {
		return box{}, 0
	}
	var x, y uint32
	if monitorDPI.Find() == nil {
		monitorDPI.Call(monitor, 0, uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&y)))
	}
	if x < 96 || x > 768 {
		x = 96
	}
	textScale := personalization(`Software\Microsoft\Accessibility`, "TextScaleFactor", 100)
	dpi := int(x) * int(max(100, min(textScale, 225))) / 100
	return box{int(m.work.left), int(m.work.top), int(m.work.right), int(m.work.bottom)}, dpi
}

func (p *popup) initControls() bool {
	for id := range p.children {
		if p.children[id] != 0 {
			continue
		}
		class, style := "BUTTON", uintptr(0x40000000|0x10000|0x0b) // WS_CHILD | WS_TABSTOP | BS_OWNERDRAW
		if id == int(heading) {                                    // WS_CHILD | SS_OWNERDRAW
			class, style = "STATIC", 0x40000000|0x0d
		}
		h, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(wide(class))), 0, style, 0, 0, 0, 0, p.window, uintptr(id), p.instance, 0)
		if h == 0 {
			return false
		}
		p.children[id] = h
	}
	return true
}

func (p *popup) place(pos box) bool {
	l := p.layout
	// Position before showing to prevent a frame at a previous monitor's DPI.
	ok, _, _ := setWindowPos.Call(p.window, ^uintptr(0), uintptr(pos.left), uintptr(pos.top), uintptr(pos.w()), uintptr(pos.h()), 0x10)
	if ok == 0 {
		return false
	}
	for i, h := range p.children {
		id := itemID(i)
		r := l.bounds(id)
		if r.h() == 0 {
			showWindow.Call(h, 0)
			continue
		}
		setWindowText.Call(h, uintptr(unsafe.Pointer(wide(p.status.caption(id)))))
		enabled := uintptr(1)
		if id != heading && !p.status.enabled(id) {
			enabled = 0
		}
		enableWindow.Call(h, enabled)
		if ok, _, _ := setWindowPos.Call(h, 0, uintptr(r.left), uintptr(r.top), uintptr(r.w()), uintptr(r.h()), 0x04|0x10|0x40); ok == 0 {
			return false
		}
	}
	p.pressed = heading
	p.frame = newCanvas(pos.w(), pos.h(), l.scale)
	if p.frame == nil {
		return false
	}
	p.paintFrame(p.frame)
	return p.redraw(heading, itemCount)
}

// Keep native child HWNDs for input, control names and focus. Present their
// pixels together with the shadow and antialiased border in a single layer.
// A window region would quantize the outer curve to a one-bit mask.
func (p *popup) redraw(first, end itemID) bool {
	if p.frame == nil {
		return false
	}
	for id := first; id < end; id++ {
		state := itemState{hover: p.hover == id, pressed: p.pressed == id, focus: p.keyboard && p.focus == id}
		if !p.paintRow(p.frame, id, state) {
			p.hide()
			return false
		}
	}
	var origin point
	size := point{int32(p.frame.pixels.Rect.Dx()), int32(p.frame.pixels.Rect.Dy())}
	blend := [4]byte{0, 0, 255, 1} // AC_SRC_OVER, full opacity, AC_SRC_ALPHA
	ok, _, _ := updateLayer.Call(p.window, 0, 0, uintptr(unsafe.Pointer(&size)), p.frame.dc,
		uintptr(unsafe.Pointer(&origin)), 0, uintptr(unsafe.Pointer(&blend)), 2) // ULW_ALPHA
	if ok == 0 {
		p.hide()
		return false
	}
	return true
}

func (p *popup) open(ctx context.Context, a Actions, keyboard bool) {
	if p.visible {
		p.hide()
		return
	}
	anchor, away := trayAnchor(p.window)
	var changed <-chan struct{}
	if a.Changed != nil {
		changed = a.Changed()
	}
	s := a.Current()
	work, dpi := screenAt(anchor)
	pref := readAppearance()
	dark := pref.Mode == "system" && personalization(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, "AppsUseLightTheme", 1) == 0
	l := layout(s, pref, dpi, work)
	p.menuFace = menuFace{s, l, pref, pref.colors(dark)}
	p.keyboard, p.hover = keyboard || away, heading
	p.focus = openApp
	if !s.enabled(p.focus) {
		p.focus = primary
	}
	if nativeMenuRequired() || l.scale < .85 || !p.initControls() || !p.place(l.position(work, int(anchor.X), int(anchor.Y))) {
		p.status.History = nil
		p.nativeMenu(ctx, anchor, a)
		return
	}
	p.visible = true
	showWindow.Call(p.window, 5)
	setForeground.Call(p.window)
	if !p.visible {
		return
	}
	if active, _, _ := getForeground.Call(); active != p.window {
		// Without activation we would never receive WA_INACTIVE on an
		// outside click. Do not leave a topmost popup on the desktop.
		p.hide()
		p.nativeMenu(ctx, anchor, a)
		return
	}
	setFocus.Call(p.children[p.focus])
	if p.visible && changed != nil {
		// Subscribe only while open. Paint on the Windows thread, reading
		// the newest view even when several notifications were coalesced.
		watch, cancel := context.WithCancel(ctx)
		p.stopWatching = cancel
		go func(hwnd uintptr) {
			for watch.Err() == nil {
				select {
				case <-watch.Done():
					return
				case <-changed:
					changed = a.Changed()
					postMessage.Call(hwnd, wmTrayUpdate, 0, 0)
				}
			}
		}(p.window)
	}
}

func (p *popup) hide() {
	if p.stopWatching != nil {
		p.stopWatching()
		p.stopWatching = nil
	}
	if p.visible {
		p.visible = false
		showWindow.Call(p.window, 0)
	}
	if p.frame != nil {
		p.frame.close()
		p.frame = nil
	}
	p.status.History = nil
}

func (p *popup) refresh(s Status) {
	if !p.visible {
		return
	}
	// Avoid moving an action or reversing its meaning under the pointer.
	if !p.status.sameActions(s) {
		p.hide()
		return
	}
	if s.live() && (s.sequence == 0 || p.status.sequence != s.sequence || p.status.source != s.source) {
		end := sourceAggregate
		if p.status.source != s.source {
			end = primary
		}
		p.status = s
		for id := heading; id < end; id++ {
			if p.layout.rows[id].h() != 0 {
				setWindowText.Call(p.children[id], uintptr(unsafe.Pointer(wide(s.caption(id)))))
			}
		}
		p.redraw(heading, end)
	}
}

// Owner-draw buttons still report capture, Space and drag-out changes.
func (p *popup) drawControl(id itemID, ptr uintptr) bool {
	if ptr == 0 || id < heading || id >= itemCount {
		return false
	}
	var item drawItem
	copyItem.Call(uintptr(unsafe.Pointer(&item)), ptr, unsafe.Sizeof(item))
	if item.window != p.children[id] || item.dc == 0 {
		return false
	}
	if p.visible && id != heading {
		previous := p.pressed
		if item.state&1 != 0 {
			p.pressed = id
		} else if p.pressed == id {
			p.pressed = heading
		}
		if previous != p.pressed {
			p.redraw(sourceAggregate, itemCount)
		}
	}
	return true
}

func (p *popup) activate(a Actions, id itemID) {
	if !p.visible || !p.status.enabled(id) {
		return
	}
	s := p.status
	if !id.isSource() {
		p.hide()
	}
	p.dispatch(a, s, id)
}

// Serialize rapid choices across both menu styles without blocking the
// Windows thread. Only the committed Agent view moves the check mark.
func (p *popup) dispatch(a Actions, s Status, id itemID) {
	s.History = nil
	if !id.isSource() {
		go a.invoke(s, id)
		return
	}
	prev, done := p.lastSourceWrite, make(chan struct{})
	p.lastSourceWrite = done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		a.invoke(s, id)
	}()
}

// Intercept navigation before dispatching to the focused BUTTON. Standard
// mouse clicks and Space still reach the button's own window procedure.
func (p *popup) filter(msg message, a Actions) bool {
	if !p.visible || (msg.Window != p.window && !p.isChild(msg.Window)) {
		return false
	}
	switch msg.Message {
	case wmKeyDown:
		next := p.focus
		switch msg.WParam {
		case 0x1b:
			p.hide()
			return true
		case 0x0d:
			p.activate(a, p.focus)
			return true
		case 0x24:
			next = p.status.nextItem(heading, 1)
		case 0x23:
			next = quitApp
		case 0x25, 0x27: // Stay on the current row for Left and Right.
			if p.focus.isSource() {
				if msg.WParam == 0x25 {
					next = p.status.nextItem(p.focus, -1)
					if !next.isSource() {
						next = sourceNIC
					}
				} else {
					next = p.status.nextItem(p.focus, 1)
					if !next.isSource() {
						next = sourceAggregate
					}
				}
				break
			}
			if p.focus == primary || !p.status.enabled(openApp) {
				return false
			}
			next = openApp
			if msg.WParam == 0x27 {
				next = quitApp
			}
		case 0x26, 0x28, 0x09:
			step := 1
			if msg.WParam == 0x26 {
				step = -1
			}
			if msg.WParam == 9 {
				shift, _, _ := user32.NewProc("GetKeyState").Call(0x10)
				if shift&0x8000 != 0 {
					step = -1
				}
			}
			next = p.status.nextItem(p.focus, step)
		default:
			return false
		}
		p.focus, p.hover, p.keyboard = next, heading, true
		setFocus.Call(p.children[next])
		p.redraw(sourceAggregate, itemCount)
		return true
	case wmMouseMove, wmLeftDown, wmMouseLeave:
		over := heading
		for i, h := range p.children {
			if h == msg.Window && p.status.enabled(itemID(i)) {
				over = itemID(i)
			}
		}
		if msg.Message == wmMouseLeave {
			if over != p.hover || p.keyboard {
				return false
			}
			over = heading
		}
		if msg.Message == wmLeftDown && over != heading {
			p.focus = over
		}
		if p.hover != over || p.keyboard {
			p.hover, p.keyboard = over, false
			if over != heading {
				e := trackEvent{flags: 2, window: msg.Window}
				e.size = uint32(unsafe.Sizeof(e))
				trackMouse.Call(uintptr(unsafe.Pointer(&e)))
			}
			p.redraw(sourceAggregate, itemCount)
		}
	}
	return false
}

func (p *popup) isChild(hwnd uintptr) bool {
	for _, child := range p.children {
		if hwnd != 0 && child == hwnd {
			return true
		}
	}
	return false
}

func (p *popup) handle(ctx context.Context, a Actions, hwnd uintptr, msg uint32, wp, lp uintptr) (uintptr, bool) {
	switch msg {
	case wmDrawItem:
		return 1, p.drawControl(itemID(wp), lp)
	case wmCommand:
		id := itemID(wp & 0xffff)
		if wp>>16 == 0 && id > heading && id < itemCount && lp != 0 && lp == p.children[id] && ctx.Err() == nil {
			p.activate(a, id)
		}
		return 0, true
	case wmEraseBackground:
		return 1, true
	case wmLeftDown, wmRightDown:
		// The translucent shadow sits outside the interactive card.
		x, y := int(int16(lp)), int(int16(lp>>16))
		if p.visible && p.frame != nil && p.frame.pixels.RGBAAt(x, y).A < 128 {
			p.hide()
			return 0, true
		}
	case wmActivate, wmCancelMode, wmDisplayChange, wmDPIChanged, wmSettingChange:
		if p.visible && (msg != wmActivate || wp&0xffff == 0) {
			p.hide()
		}
	case wmSysCommand:
		if wp&0xfff0 == 0xf060 {
			// Alt+F4 dismisses the popup. Installer WM_CLOSE still quits.
			p.hide()
			return 0, true
		}
	}
	return 0, false
}

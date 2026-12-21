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
	invalidate    = user32.NewProc("InvalidateRect")
	trackMouse    = user32.NewProc("TrackMouseEvent")
	parameters    = user32.NewProc("SystemParametersInfoW")
	dpiContext    = user32.NewProc("SetThreadDpiAwarenessContext")
	monitorDPI    = windows.NewLazySystemDLL("shcore.dll").NewProc("GetDpiForMonitor")
	dwmAttribute  = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
	createBrush   = gdi.NewProc("CreateSolidBrush")
	fillRect      = user32.NewProc("FillRect")
	beginPaint    = user32.NewProc("BeginPaint")
	endPaint      = user32.NewProc("EndPaint")
	copyItem      = windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlMoveMemory")
)

const (
	wmActivate        = 6
	wmPaint           = 0x0f
	wmEraseBackground = 0x14
	wmCancelMode      = 0x1f
	wmDrawItem        = 0x2b
	wmCommand         = 0x111
	wmKeyDown         = 0x100
	wmMouseMove       = 0x200
	wmMouseLeave      = 0x2a3
	wmLeftDown        = 0x201
	wmDPIChanged      = 0x2e0
	wmDisplayChange   = 0x7e
	wmSettingChange   = 0x1a
	wmSysCommand      = 0x112
	wmContextMenu     = 0x7b
)

type paintStruct struct {
	dc                   uintptr
	erase                int32
	area                 rect
	restore, incremental int32
	reserved             [32]byte
}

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
	window, instance uintptr
	children         [itemCount]uintptr
	visible          bool
	hover, focus     itemID
	keyboard         bool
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
	p.setCorners()
	return true
}

func (p *popup) setCorners() {
	if dwmAttribute.Find() == nil {
		set := func(id uintptr, value uint32) {
			dwmAttribute.Call(p.window, id, uintptr(unsafe.Pointer(&value)), 4)
		}
		var dark uint32
		if p.palette.dark {
			dark = 1
		}
		set(20, dark)
		set(34, uint32(p.palette.line.colorRef()))
	}
	// A borderless WS_POPUP may stay square even when DWM accepts its
	// corner preference. Clip to the same frame on Windows 10 and 11.
	region := p.windowRegion()
	// Passing NULL clears the previous region when the theme is square.
	// Windows assumes ownership of a nonzero region only on success.
	if ok, _, _ := user32.NewProc("SetWindowRgn").Call(p.window, region, 0); ok == 0 && region != 0 {
		deleteObject.Call(region)
	}
}

func (m *menuFace) windowRegion() uintptr {
	l := m.layout
	diameter := uintptr(l.px(2 * m.cornerRadius()))
	if diameter == 0 {
		return 0
	}
	region, _, _ := gdi.NewProc("CreateRoundRectRgn").Call(0, 0, uintptr(l.px(l.width)+1), uintptr(l.px(l.height)+1), diameter, diameter)
	return region
}

func (p *popup) open(ctx context.Context, a Actions, keyboard bool) {
	if p.visible {
		p.hide()
		return
	}
	anchor, away := trayAnchor(p.window)
	s := a.Current()
	work, dpi := screenAt(anchor)
	pref := readAppearance()
	dark := pref.Mode == "system" && personalization(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, "AppsUseLightTheme", 1) == 0
	l := layout(s, pref, dpi, work)
	p.menuFace = menuFace{s, l, pref, pref.colors(dark)}
	if nativeMenuRequired() || l.scale < .85 || !p.initControls() || !p.place(l.position(work, int(anchor.X), int(anchor.Y))) {
		p.status.History = nil
		nativeMenu(ctx, p.window, anchor, a)
		return
	}
	p.keyboard, p.hover = keyboard || away, heading
	p.focus = openApp
	if !s.enabled(p.focus) {
		p.focus = primary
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
		nativeMenu(ctx, p.window, anchor, a)
		return
	}
	setFocus.Call(p.children[p.focus])
	invalidate.Call(p.window, 0, 0)
	user32.NewProc("UpdateWindow").Call(p.window)
}

func (p *popup) hide() {
	if !p.visible {
		return
	}
	p.visible = false
	p.status.History = nil
	showWindow.Call(p.window, 0)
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
	if s.live() && (s.sequence == 0 || p.status.sequence != s.sequence) {
		p.status = s
		setWindowText.Call(p.children[heading], uintptr(unsafe.Pointer(wide(s.caption(heading)))))
		invalidate.Call(p.children[heading], 0, 0)
	}
}

func (p *popup) drawBackground(dc uintptr) {
	l := p.layout
	if c := newCanvas(l.px(l.width), l.px(l.height), l.scale); c != nil {
		defer c.close()
		p.paintFrame(c)
		if c.blit(dc, 0, 0) {
			return
		}
	}
	// Keep the menu usable if a DC cannot be allocated.
	r := rect{0, 0, int32(l.px(l.width)), int32(l.px(l.height))}
	brush, _, _ := createBrush.Call(p.palette.paper.colorRef())
	fillRect.Call(dc, uintptr(unsafe.Pointer(&r)), brush)
	deleteObject.Call(brush)
}

func (p *popup) drawControl(id itemID, ptr uintptr) bool {
	if ptr == 0 || id < heading || id >= itemCount {
		return false
	}
	var item drawItem
	// Copy the system-owned DRAWITEMSTRUCT only during WM_DRAWITEM.
	copyItem.Call(uintptr(unsafe.Pointer(&item)), ptr, unsafe.Sizeof(item))
	if item.window != p.children[id] || item.dc == 0 {
		return false
	}
	r := item.area
	c := newCanvas(int(r.right-r.left), int(r.bottom-r.top), p.layout.scale)
	if c == nil {
		return false
	}
	defer c.close()
	p.paint(c, id, itemState{hover: p.hover == id, pressed: item.state&1 != 0, focus: p.keyboard && p.focus == id})
	return c.blit(item.dc, int(r.left), int(r.top))
}

func (p *popup) activate(a Actions, id itemID) {
	if !p.visible || !p.status.enabled(id) {
		return
	}
	s := p.status
	p.hide()
	go a.invoke(s, id)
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
		case 0x25, 0x27: // Left and Right move between the two footer actions.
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
		p.repaintButtons()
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
			p.repaintButtons()
		}
	}
	return false
}

func (p *popup) repaintButtons() {
	for _, h := range p.children[primary:] {
		if h != 0 {
			invalidate.Call(h, 0, 0)
		}
	}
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
	case wmPaint:
		var paint paintStruct
		dc, _, _ := beginPaint.Call(hwnd, uintptr(unsafe.Pointer(&paint)))
		if dc != 0 {
			p.drawBackground(dc)
		}
		endPaint.Call(hwnd, uintptr(unsafe.Pointer(&paint)))
		return 0, true
	case wmActivate, wmCancelMode, wmDisplayChange, wmDPIChanged, wmSettingChange:
		if msg != wmActivate || wp&0xffff == 0 {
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

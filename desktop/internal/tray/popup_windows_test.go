//go:build windows

package tray

import (
	"context"
	"image/color"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Only the Explorer notification API is substituted. The production message
// loop, class, per-window dispatch and teardown run on the actual OS thread.
func TestTrayWindowLifecycle(t *testing.T) {
	restart, _, err := user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(wide("TaskbarCreated"))))
	if restart == 0 {
		t.Fatal(err)
	}
	for round := range 3 {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		var english atomic.Bool
		events := make(chan string, 16)
		var hwnd uintptr
		done := make(chan error, 1)
		a := Actions{
			Current:    func() Status { return Status{Phase: "stopped", English: english.Load()} },
			Show:       func() { events <- "show" },
			EndSession: func() { events <- "end" },
			Quit:       func() { events <- "quit" },
		}
		go func() {
			done <- runWindow(ctx, a, func(window, icon, op uintptr, label string) bool {
				switch op {
				case 0:
					if hwnd == 0 {
						hwnd = window
					}
					events <- "add"
				case 1:
					events <- label
				case 2:
					events <- "delete"
				}
				return true
			})
		}()
		expect := func(want string) {
			t.Helper()
			select {
			case got := <-events:
				if got != want {
					t.Fatalf("round %d: got %q, want %q", round, got, want)
				}
			case <-time.After(4 * time.Second):
				select {
				case err := <-done:
					t.Fatalf("window loop stopped before %q: %v", want, err)
				default:
					t.Fatalf("timeout waiting for %q", want)
				}
			}
		}
		expect("add")
		post := func(msg, wp, lp uintptr) {
			t.Helper()
			if ok, _, err := postMessage.Call(hwnd, msg, wp, lp); ok == 0 {
				t.Fatal(err)
			}
		}
		post(wmSysCommand, 0xf060, 0)
		post(wmSessionChange, 7, 0) // locking must not end the session
		post(wmTray, 1, mouseLeftUp)
		expect("show")
		english.Store(true)
		post(wmTimer, 1, 0)
		want, _, _, _ := (Status{Phase: "stopped", English: true}).label()
		expect(want)
		post(restart, 0, 0)
		expect("add")
		post(wmSessionChange, 4, 0)
		expect("end")
		post(wmClose, 0, 0) // real installer request, independent of menu activation
		expect("quit")
		// A failed cleanup may keep the Agent running. The tray must still
		// be alive until its owner confirms shutdown via the context.
		post(wmTray, 1, mouseLeftUp)
		expect("show")
		cancel()
		expect("delete")
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("window loop leaked")
		}
		if _, ok := windowHandlers.Load(hwnd); ok || len(events) > 0 {
			t.Fatal("stale callback or duplicate events")
		}
	}
}

// Exercise the real STATIC/BUTTON window procedures without registering a
// notification icon, displaying a window or sending input to the desktop.
func TestHiddenTrayControls(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	instance, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	p := popup{instance: instance}
	calls := make(chan string, 8)
	var current Status
	a := Actions{
		Current:       func() Status { return current },
		SetRateSource: func(mode, source string) { calls <- mode + "/" + source },
		Command: func(start bool) {
			if start {
				calls <- "start"
			} else {
				calls <- "stop"
			}
		},
		Show: func() { calls <- "show" },
		Quit: func() { calls <- "quit" },
	}
	ctx := t.Context()
	var drawn [itemCount]int
	proc := func(h uintptr, msg uint32, wp, lp uintptr) uintptr {
		if result, handled := p.handle(ctx, a, h, msg, wp, lp); handled {
			if msg == wmDrawItem {
				drawn[wp]++
			}
			return result
		}
		result, _, _ := defWindowProc.Call(h, uintptr(msg), wp, lp)
		return result
	}
	class := windowClass{Proc: trayWindowProc, Instance: instance, Class: wide("HypoMux.Test.HiddenMenu")}
	if ok, _, err := user32.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&class))); ok == 0 {
		t.Fatal(err)
	}
	defer user32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(class.Class)), instance)
	window, _, err := createWindow.Call(trayExStyle|0x8000000, uintptr(unsafe.Pointer(class.Class)), 0, 0x82000000, 0, 0, 0, 0, 0, 0, instance, 0)
	if window == 0 {
		t.Fatal(err)
	}
	defer destroyWindow.Call(window)
	windowHandlers.Store(window, windowHandler(proc))
	defer windowHandlers.Delete(window)
	p.window = window
	defer p.hide()
	work := box{0, 0, 1920, 1080}
	send := user32.NewProc("SendMessageW")
	prepare := func(s Status) {
		t.Helper()
		p.hide()
		current = s
		pref := defaultAppearance()
		l := layout(s, pref, 120, work)
		p.menuFace = menuFace{s, l, pref, pref.colors(false)}
		if !p.initControls() || !p.place(l.position(work, 1900, 1070)) {
			t.Fatal("create or place failed")
		}
		p.visible, p.focus, p.hover = true, s.nextItem(heading, 1), heading
		for i, h := range p.children {
			id := itemID(i)
			if l.rows[id].h() == 0 {
				continue
			}
			var buf [256]uint16
			user32.NewProc("GetWindowTextW").Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
			if got := windows.UTF16ToString(buf[:]); got != s.caption(id) {
				t.Fatalf("control %d has name %q, want %q", id, got, s.caption(id))
			}
			on, _, _ := user32.NewProc("IsWindowEnabled").Call(h)
			if id != heading && (on != 0) != s.enabled(id) {
				t.Fatalf("control %d enabled=%d", id, on)
			}
		}
	}
	expectAction := func(want string, visible bool) {
		t.Helper()
		if p.visible != visible {
			t.Fatalf("visibility after %s = %t", want, p.visible)
		}
		select {
		case got := <-calls:
			if got != want {
				t.Fatalf("got action %s, want %s", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no callback for %s", want)
		}
	}
	expect := func(want string) { t.Helper(); expectAction(want, false) }
	key := func(code uintptr, want itemID) {
		t.Helper()
		msg := message{Window: p.children[p.focus], Message: wmKeyDown, WParam: code}
		if !p.filter(msg, a) || p.focus != want {
			t.Fatalf("key %#x: focus %d, want %d", code, p.focus, want)
		}
	}
	idle := Status{Phase: "stopped", Mode: "proxy"}
	prepare(idle)
	checkFrame(t, p.frame, p.layout)
	shadow := p.layout.px(trayGutter) - 1
	send.Call(window, wmLeftDown, 0, uintptr(shadow|80<<16))
	if p.visible || p.frame != nil {
		t.Fatal("shadow click left the popup or its bitmap alive")
	}
	prepare(idle)
	p.theme.Radius = 0
	p.paintFrame(p.frame)
	g := p.layout.px(trayGutter)
	if p.frame.pixels.RGBAAt(g, g).A != 255 {
		t.Fatal("square theme retained a previous rounded corner")
	}
	prepare(idle)
	checkFrame(t, p.frame, p.layout)
	children := p.children
	c := newCanvas(512, 512, 1.25)
	if c == nil {
		t.Fatal("create print surface")
	}
	defer c.close()
	render := func() {
		t.Helper()
		if !p.redraw(heading, itemCount) {
			t.Fatal("UpdateLayeredWindow failed")
		}
		for i, h := range children {
			before := drawn[i]
			send.Call(h, 0x0318, c.dc, 0x0c) // WM_PRINTCLIENT, PRF_CLIENT | PRF_ERASEBKGND
			flushGDI.Call()
			if drawn[i] <= before {
				t.Fatalf("control %d did not send WM_DRAWITEM", i)
			}
		}
	}
	render()
	// The native button is the input target even though all visible pixels
	// come from the parent layer. Exercise press and release without clicking.
	button := p.layout.bounds(primary)
	sample := func() color.RGBA {
		t.Helper()
		if p.frame == nil {
			t.Fatal("button repaint lost the surface")
		}
		return p.frame.pixels.RGBAAt(button.left+20, (button.top+button.bottom)/2)
	}
	startColor := sample()
	send.Call(children[primary], 0xf3, 1, 0) // BM_SETSTATE
	send.Call(children[primary], 0x0318, c.dc, 0x0c)
	if p.pressed != primary || sample() == startColor {
		t.Fatal("native press did not change the composed button")
	}
	send.Call(children[primary], 0xf3, 0, 0)
	send.Call(children[primary], 0x0318, c.dc, 0x0c)
	if p.pressed != heading || sample() != startColor {
		t.Fatal("button remained pressed after release")
	}
	gdiObjects := func() uintptr {
		n, _, _ := user32.NewProc("GetGuiResources").Call(^uintptr(0), 0)
		return n
	}
	before := gdiObjects()
	for range 12 {
		render()
	}
	if after := gdiObjects(); after > before+1 {
		t.Fatalf("GDI leak: %d objects before, %d after", before, after)
	}
	send.Call(window, wmCommand, uintptr(quitApp), children[openApp])
	if !p.visible {
		t.Fatal("accepted a mismatched command")
	}
	send.Call(children[primary], 0xf5, 0, 0) // BM_CLICK
	expect("start")

	prepare(Status{Phase: "stopping"})
	key(0x24, openApp) // Home skips disabled Stop
	key(0x27, quitApp)
	key(0x25, openApp)
	key(0x26, quitApp)
	key(0x28, openApp)
	key(0x0d, openApp)
	expect("show")
	prepare(Status{Phase: "repair"})
	key(0x28, quitApp) // no duplicate Open action
	key(0x24, primary)
	key(0x23, quitApp)
	key(0x1b, quitApp)
	if p.visible {
		t.Fatal("Escape left popup open")
	}
	prepare(Status{Phase: "running", Mode: "tun", sequence: 1})
	p.refresh(Status{Phase: "running", Mode: "tun", Download: 4096, sequence: 2})
	if !p.visible || p.status.Download != 4096 {
		t.Fatal("live update closed the menu or lost data")
	}
	key(0x24, sourceAggregate)
	key(0x25, sourceNIC)
	key(0x27, sourceAggregate)
	key(0x27, sourceTUN)
	key(0x0d, sourceTUN)
	expectAction("tun/tun", true)
	if p.status.source == "tun" {
		t.Fatal("menu changed before Agent publication")
	}
	p.refresh(Status{Phase: "running", Mode: "tun", source: "tun", Download: 8 << 20, sequence: 2})
	if !p.visible || p.status.Download != 8<<20 || p.status.source != "tun" {
		t.Fatal("source change with the same traffic sample lost the open menu")
	}
	var name [64]uint16
	user32.NewProc("GetWindowTextW").Call(children[sourceTUN], uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
	if got := windows.UTF16ToString(name[:]); got != "TUN · 已选中" {
		t.Fatal("stale selection after publication", got)
	}
	for _, id := range []itemID{sourceNIC, sourceAggregate, sourceTUN} {
		send.Call(children[id], 0xf5, 0, 0) // BM_CLICK
	}
	for _, want := range []string{"tun/nic", "tun/aggregate", "tun/tun"} {
		expectAction(want, true)
	}
	p.refresh(idle)
	if p.visible {
		t.Fatal("outdated controls are still clickable")
	}
	prepare(Status{Phase: "running", Mode: "proxy", English: true})
	key(0x24, sourceAggregate)
	key(0x27, sourceNIC)
	key(0x25, sourceAggregate)
	send.Call(window, wmCommand, uintptr(sourceTUN), children[sourceTUN])
	send.Call(children[sourceNIC], 0xf5, 0, 0)
	expectAction("proxy/nic", true)
	key(0x1b, sourceAggregate)
	for _, event := range []struct{ msg, wp uintptr }{
		{wmActivate, 0}, {wmCancelMode, 0}, {wmSysCommand, 0xf060}, {wmDisplayChange, 0}, {wmSettingChange, 0},
	} {
		prepare(idle)
		send.Call(window, event.msg, event.wp, 0)
		if p.visible {
			t.Fatalf("message %#x did not dismiss menu", event.msg)
		}
	}
	prepare(Status{Phase: "waiting_network", English: true})
	p.filter(message{Window: children[primary], Message: wmMouseMove}, a)
	if p.hover != primary || p.keyboard {
		t.Fatal("mouse hover did not replace keyboard highlight")
	}
	send.Call(children[primary], 0xf5, 0, 0)
	expect("stop")
	if children != p.children || len(calls) > 0 {
		t.Fatal("duplicate controls or extra actions")
	}
}

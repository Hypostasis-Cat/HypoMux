package tray

import "math"

type itemID int

const (
	heading itemID = iota
	primary
	openApp
	quitApp
	itemCount
)

func (s Status) caption(id itemID) string {
	switch id {
	case primary:
		_, cmd, _, _ := s.label()
		return cmd
	case openApp:
		return s.text("打开主界面", "Open HypoMux")
	case quitApp:
		return s.quitLabel()
	}
	label, _, _, _ := s.label()
	if s.Phase != "repair" {
		label += " · " + s.strategyLabel()
	}
	if s.live() {
		label += " · " + s.rateLabel()
	}
	return label
}

func (s Status) rateLabel() string {
	down, du := rate(s.Download)
	up, uu := rate(s.Upload)
	return s.text("下载 ", "Download ") + down + " " + du + s.text(" · 上传 ", " · Upload ") + up + " " + uu
}

func (s Status) enabled(id itemID) bool {
	switch id {
	case primary:
		return s.Phase != "stopping"
	case openApp:
		return s.Phase != "repair"
	case quitApp:
		return true
	}
	return false
}

// Never turn a click on Cancel into Start, or start with a different proxy
// scope, when a command from another client changes the open menu.
func (s Status) sameActions(next Status) bool {
	return s.Phase == next.Phase && s.Mode == next.Mode && s.English == next.English &&
		s.Strategy == next.Strategy && s.SystemProxyTakeover == next.SystemProxyTakeover &&
		s.Reconnecting == next.Reconnecting && s.CleanupPending == next.CleanupPending &&
		s.startedAt.Equal(next.startedAt)
}

func (a Actions) invoke(shown Status, id itemID) {
	if !shown.enabled(id) {
		return
	}
	switch id {
	case openApp:
		a.Show()
	case primary:
		if shown.sameActions(a.Current()) {
			_, _, start, _ := shown.label()
			a.Command(start)
		}
	case quitApp:
		if shown.sameActions(a.Current()) {
			a.Quit()
		}
	}
}

func (s Status) nextItem(current itemID, step int) itemID {
	for {
		current += itemID(step)
		if current >= itemCount {
			current = primary
		} else if current < primary {
			current = quitApp
		}
		if s.enabled(current) {
			return current
		}
	}
}

type box struct{ left, top, right, bottom int }

func (r box) w() int { return r.right - r.left }
func (r box) h() int { return r.bottom - r.top }

// Logical coordinates are scaled once at the target monitor. Keep the whole
// sheet on its work area, including side/top taskbars and negative origins.
type menuLayout struct {
	scale                  float64
	width, height, divider int
	rows                   [itemCount]box
}

func (l menuLayout) px(n int) int { return int(math.Round(float64(n) * l.scale)) }

// Scale shared edges exactly once. Independently rounding a row's origin
// and height can overlap the next button by a pixel at fractional DPI.
func (l menuLayout) bounds(id itemID) box {
	r := l.rows[id]
	return box{l.px(r.left), l.px(r.top), l.px(r.right), l.px(r.bottom)}
}

func layout(s Status, pref appearance, dpi int, work box) menuLayout {
	width := 320
	if s.English {
		width = 348
	}
	row := 42
	switch pref.Density {
	case "compact":
		row = 38
	case "comfortable":
		row = 48
	}
	head := 78
	if s.live() {
		head += 108
	}
	l := menuLayout{width: width}
	l.rows[heading] = box{0, 0, width, head}
	l.rows[primary] = box{16, head, width - 16, head + row}
	l.divider = head + row + 14
	y := l.divider + 7
	if s.Phase != "repair" {
		l.rows[openApp] = box{8, y, width - 8, y + row}
		y += row
	}
	l.rows[quitApp] = box{8, y, width - 8, y + row}
	l.height = y + row + 8
	l.scale = min(float64(dpi)/96, float64(work.w()-12)/float64(width), float64(work.h()-12)/float64(l.height))
	return l
}

func (l menuLayout) position(work box, x, y int) box {
	w, h := l.px(l.width), l.px(l.height)
	gap := l.px(8)
	// The common bottom-right case opens above and to the left of the icon.
	if y-h-gap >= work.top {
		y -= h + gap
	} else {
		y += gap
	}
	x = max(work.left+6, min(x-w+gap, work.right-w-6))
	y = max(work.top+6, min(y, work.bottom-h-6))
	return box{x, y, x + w, y + h}
}

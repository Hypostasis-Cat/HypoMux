package tray

import "math"

type itemID int

const (
	heading itemID = iota
	sourceAggregate
	sourceTUN
	sourceNIC
	primary
	openApp
	quitApp
	itemCount
)

func (id itemID) isSource() bool { return id >= sourceAggregate && id <= sourceNIC }

func (s Status) sourceOption(id itemID) (value, label string, selected bool) {
	switch id {
	case sourceAggregate:
		return "aggregate", s.text("聚合速率", "Aggregation"), s.source == "" || s.source == "aggregate"
	case sourceTUN:
		return "tun", "TUN", s.source == "tun"
	case sourceNIC:
		return "nic", s.text("网卡实际速率", "Adapters"), s.source == "nic"
	}
	return "", "", false
}

func (s Status) caption(id itemID) string {
	switch id {
	case sourceAggregate, sourceTUN, sourceNIC:
		_, label, selected := s.sourceOption(id)
		if selected {
			label += s.text(" · 已选中", " · Selected")
		}
		return label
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

func (s Status) rateHeadings() (string, string) {
	switch s.source {
	case "tun":
		return s.text("TUN 下载", "TUN download"), s.text("TUN 上传", "TUN upload")
	case "nic":
		return s.text("网卡下载", "Adapter down"), s.text("网卡上传", "Adapter up")
	}
	return s.text("下载", "Download"), s.text("上传", "Upload")
}

func (s Status) rateLabel() string {
	format := func(bps float64) string {
		value, unit := rate(bps)
		if unit == "" {
			return value
		}
		return value + " " + unit
	}
	down, up := s.rateHeadings()
	return down + " " + format(s.Download) + " · " + up + " " + format(s.Upload)
}

func (s Status) enabled(id itemID) bool {
	switch id {
	case sourceAggregate, sourceNIC:
		return s.live() && (s.Mode == "tun" || s.Mode == "proxy")
	case sourceTUN:
		return s.live() && s.Mode == "tun"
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
	case sourceAggregate, sourceTUN, sourceNIC:
		if a.SetRateSource != nil && shown.sameActions(a.Current()) {
			value, _, _ := shown.sourceOption(id)
			a.SetRateSource(shown.Mode, value)
		}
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
			current = sourceAggregate
		} else if current < sourceAggregate {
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
	scale         float64
	width, height int
	rows          [itemCount]box
}

func (l menuLayout) px(n int) int { return int(math.Round(float64(n) * l.scale)) }

// Scale shared edges exactly once. Independently rounding a row's origin
// and height can overlap the next button by a pixel at fractional DPI.
func (l menuLayout) bounds(id itemID) box {
	r := l.rows[id]
	return box{l.px(r.left), l.px(r.top), l.px(r.right), l.px(r.bottom)}
}

const (
	trayGutter      = 12 // transparent space for the shadow, outside the card
	trayTop         = 12
	trayHeader      = 40
	trayInfoHeight  = 76
	trayRatesHeight = 96
)

func layout(s Status, pref appearance, dpi int, work box) menuLayout {
	width := 304
	if s.English {
		width = 344
	}
	row := 40
	switch pref.Density {
	case "compact":
		row = 38
	case "comfortable":
		row = 46
	}
	// Inset every child so the parent can paint an uninterrupted frame.
	width += 2 * trayGutter
	const inset = trayGutter + 14
	const top = trayGutter + trayTop
	head := top + trayHeader + trayInfoHeight
	if s.live() {
		head += trayRatesHeight
	} else if s.Phase == "repair" {
		head = top + trayHeader + 56
	}
	l := menuLayout{width: width}
	l.rows[heading] = box{inset, top, width - inset, head}
	if s.enabled(sourceAggregate) {
		const gap = 4
		bottom := head + row - 8
		left, right := width/2-gap/2, width/2+gap/2
		if s.enabled(sourceTUN) {
			const half = 30
			left, right = width/2-half-gap, width/2+half+gap
			l.rows[sourceTUN] = box{left + gap, head, right - gap, bottom}
		}
		l.rows[sourceAggregate] = box{inset, head, left, bottom}
		l.rows[sourceNIC] = box{right, head, width - inset, bottom}
		head = bottom + 12
	}
	l.rows[primary] = box{inset, head, width - inset, head + row}
	y := head + row + 6
	bottom := y + row - 4
	l.rows[quitApp] = box{inset, y, width - inset, bottom}
	if s.enabled(openApp) {
		l.rows[openApp] = box{inset, y, width/2 - 6, bottom}
		l.rows[quitApp].left = width/2 + 6
	}
	l.height = bottom + 8 + trayGutter
	l.scale = min(float64(dpi)/96, float64(work.w()-12)/float64(width), float64(work.h()-12)/float64(l.height))
	return l
}

func (l menuLayout) position(work box, x, y int) box {
	w, h := l.px(l.width), l.px(l.height)
	// Clear the entire icon cell and the padded edge of Explorer's overflow
	// flyout. The work-area clamp also handles top and side taskbars.
	gap := l.px(34)
	if y-h-gap >= work.top {
		y -= h + gap
	} else {
		y += gap
	}
	x = max(work.left+6, min(x-w+l.px(22+trayGutter), work.right-w-6))
	y = max(work.top+6, min(y, work.bottom-h-6))
	return box{x, y, x + w, y + h}
}

//go:build windows

package tray

import (
	"image"
	"math"
	"time"
)

type menuFace struct {
	status  Status
	layout  menuLayout
	theme   appearance
	palette palette
}

type itemState struct{ hover, pressed, focus bool }

func (m *menuFace) font(size, weight int, number bool) fontKey {
	name := "Segoe UI"
	if !m.status.English && !number {
		name = "Microsoft YaHei UI"
	}
	switch m.theme.FontFamily {
	case "deng":
		name = "DengXian"
	case "serif":
		name = "Georgia"
		if !m.status.English && !number {
			name = "SimSun"
		}
	case "inter", "":
		name = menuLatin
		if !m.status.English && !number {
			name = menuSans
		}
	}
	if name == "Segoe UI" && weight >= 600 {
		name = "Segoe UI Semibold"
	}
	if number && m.theme.MonospaceNumbers {
		name = "Consolas"
	}
	return fontKey{name, size, weight}
}

func (m *menuFace) cornerRadius() int {
	return int(math.Round(min(m.theme.Radius, 20)))
}

func (m *menuFace) paintFrame(c *canvas) {
	p := m.palette
	c.fill(p.line.mix(p.ink, .055))
	c.roundRect(c.pixels.Rect.Inset(1), max(0, float64(m.cornerRadius())*c.scale-1), p.paper)
	if m.status.enabled(openApp) {
		r := m.layout.bounds(openApp)
		x, y := c.pixels.Rect.Dx()/2, (r.top+r.bottom)/2
		c.roundRect(image.Rect(x, y-c.px(7), x+1, y+c.px(7)), 0, p.line)
	}
}

func (m *menuFace) paint(c *canvas, id itemID, state itemState) {
	p, s, r := m.palette, m.status, m.layout.rows[id]
	c.fill(p.paper)
	if id == heading {
		m.drawHeading(c)
		return
	}
	w, h := r.w(), r.h()
	name, ink, icon, bg := "open", p.ink, p.secondary, p.paper
	radius := min(m.theme.FormRadius, 12)
	switch id {
	case primary:
		name, bg, ink, radius = "power", p.accent, p.onAccent, m.theme.FormRadius
		switch {
		case !s.enabled(id):
			bg, ink = p.wash, p.secondary
		case s.Phase == "repair":
			name = "repair"
		case s.CleanupPending:
			name = "retry"
		case s.Phase == "starting" || s.Phase == "waiting_network":
			name, bg, ink = "cancel", p.paper.mix(p.accent, .11), p.focus
		case s.Phase != "stopped":
			bg, ink = p.paper.mix(p.danger, .10), p.danger
		}
		if s.enabled(id) && (state.hover || state.pressed) {
			amount := .07
			if state.pressed {
				amount = .14
			}
			if bg == p.accent {
				bg = bg.mix(0, amount)
			} else {
				bg = bg.mix(ink, amount)
			}
		}
		ink = ink.readable(bg, 4.5)
		icon = ink
	case openApp:
		if state.hover || state.pressed {
			icon, ink = p.focus, p.focus
		}
	case quitApp:
		name, ink = "exit", p.secondary
		if state.hover || state.pressed {
			icon, ink = p.danger, p.danger
		}
	}
	if id != primary && (state.hover || state.pressed) {
		bg = p.paper.mix(p.focus, .07)
		if id == quitApp {
			bg = p.paper.mix(p.danger, .09)
		}
		if state.pressed {
			bg = bg.mix(ink, .07)
		}
		ink = ink.readable(bg, 4.5)
	}
	if state.focus {
		c.round(0, 0, w, h, radius, p.focus)
		c.round(2, 2, w-4, h-4, max(radius-2, 0), p.paper)
		c.round(3, 3, w-6, h-6, max(radius-3, 0), bg)
	} else if bg != p.paper {
		c.round(0, 0, w, h, radius, bg)
	}
	label := s.caption(id)
	f := m.font(13, 450, false)
	size, gap := 16, 7
	switch id {
	case primary:
		f, size, gap = m.font(14, 600, false), 17, 8
	case quitApp:
		label = s.text("停止并退出", "Stop and quit")
		if s.Phase == "repair" || (s.Phase == "stopped" && !s.CleanupPending) {
			label = s.text("退出", "Quit")
		}
	}
	width := c.text(label, f, ink, 0, 0, 0, 0)
	x := max(6, (w-width-size-gap)/2)
	c.icon(x, (h-size)/2, size, name, icon)
	x += size + gap
	c.text(label, f, ink, x, 0, w-x-5, h)
}

func (m *menuFace) drawHeading(c *canvas) {
	s, p, w := m.status, m.palette, m.layout.rows[heading].w()
	c.brand(2, 2, 30)
	name := fontKey{menuLatin, 17, 600}
	if m.theme.FontFamily == "serif" {
		name.name = "Georgia"
	}
	c.text("HypoMux", name, p.ink, 41, 0, 122, 34)

	chip := s.phaseLabel()
	f := m.font(12, 600, false)
	tone := p.status(s)
	bg := p.paper.mix(tone, .095)
	color := tone.readable(bg, 4.5)
	size := c.text(chip, f, color, 0, 0, 0, 0) + 34
	x := w - 2 - size
	c.round(x, 5, size, 24, 12, bg)
	c.round(x+10, 14, 6, 6, 3, tone)
	c.text(chip, f, color, x+22, 5, size-28, 24)

	radius := min(m.theme.Radius, 14)
	if s.Phase == "repair" {
		c.round(0, 46, w, 38, radius, p.paper.mix(p.warning, .085))
		c.icon(12, 57, 16, "repair", p.warning)
		c.text(s.text("请先修复配置文件，再启动聚合。", "Repair the configuration before starting."), m.font(13, 450, false), p.ink, 36, 46, w-44, 38)
		return
	}
	height := 62
	if s.live() {
		height += 90
	}
	c.round(0, 46, w, height, radius, p.wash)
	c.round(w/2, 59, 1, height-26, 0, p.line.mix(p.secondary, .065))
	mode := s.modeLabel()
	if s.Mode == "tun" {
		mode = s.text("虚拟网卡 TUN", "Virtual NIC · TUN")
	}
	info := func(x int, icon, label, value string, tone rgb) {
		c.icon(x, 57, 15, icon, tone)
		c.text(label, m.font(12, 450, false), p.secondary, x+20, 55, w/2-42, 19)
		f := m.font(14, 600, false)
		if c.text(value, f, p.ink, 0, 0, 0, 0) > w/2-25 {
			f.size--
		}
		c.text(value, f, p.ink, x, 76, w/2-22, 23)
	}
	info(15, "mode", s.text("聚合模式", "Mode"), mode, p.download)
	info(w/2+15, "strategy", s.text("调度策略", "Strategy"), s.strategyLabel(), p.upload)
	if !s.live() {
		return
	}
	c.round(15, 108, w-30, 1, 0, p.line.mix(p.secondary, .065))
	for i, down := range []bool{true, false} {
		left := 15 + i*w/2
		tone, label, icon, bps := p.download, s.text("下载", "Download"), "down", s.Download
		if !down {
			tone, label, icon, bps = p.upload, s.text("上传", "Upload"), "up", s.Upload
		}
		c.icon(left, 120, 15, icon, tone)
		c.text(label, m.font(12, 450, false), p.secondary, left+20, 118, 100, 19)
		num, unit := rate(bps)
		number, suffix := m.font(21, 600, true), fontKey{menuLatin, 12, 450}
		width, available := c.text(num, number, p.ink, 0, 0, 0, 0), w/2-30
		units := c.text(unit, suffix, p.secondary, 0, 0, 0, 0)
		for width+units+5 > available && number.size > 16 {
			number.size--
			width = c.text(num, number, p.ink, 0, 0, 0, 0)
		}
		width = min(width, available-units-5)
		c.text(num, number, p.ink, left, 136, width+2, 28)
		c.text(unit, suffix, p.secondary, left+width+5, 143, units+3, 20)
		m.trace(c, left, 167, available, 20, down, tone)
	}
}

// Tail of the shared time series. Draw no synthetic traffic, including
// during sample gaps or on a new connection with no history yet.
func (m *menuFace) trace(c *canvas, x, y, w, h int, down bool, v rgb) {
	points := m.status.History
	if len(points) < 2 {
		return
	}
	end := points[len(points)-1].At
	for len(points) > 1 && end.Sub(points[0].At) > 30*time.Second {
		points = points[1:]
	}
	span := end.Sub(points[0].At)
	if span <= 0 {
		return
	}
	r := image.Rect(c.px(x), c.px(y), c.px(x+w), c.px(y+h)).Intersect(c.pixels.Rect)
	peak := 0.0
	value := func(i int) float64 {
		n := points[i].Upload
		if down {
			n = points[i].Download
		}
		if n < 0 || math.IsInf(n, 0) || math.IsNaN(n) {
			return 0
		}
		return n
	}
	for i := range points {
		peak = max(peak, value(i))
	}
	if peak == 0 {
		return
	}
	c.raster.Reset(r.Dx(), r.Dy())
	path := pen{&c.raster, 1, 1.65 * c.scale}
	// Paint a soft fade only below measured segments. Missing samples
	// leave a gap in both the stroke and the fill.
	shades := make([]rgb, r.Dy())
	for y := range shades {
		shades[y] = m.palette.wash.mix(v, .18*(1-float64(y)/float64(r.Dy())))
	}
	var prevX, prevY float64
	for i, pt := range points {
		a := c.scale + float64(pt.At.Sub(points[0].At))/float64(span)*float64(r.Dx()-c.px(2))
		b := c.scale + (1-value(i)/peak)*float64(r.Dy()-c.px(2))
		if i > 0 && a > prevX && pt.At.Sub(points[i-1].At) <= 2500*time.Millisecond {
			path.line(prevX, prevY, a, b)
			for col := max(0, int(math.Ceil(prevX))); col < r.Dx() && float64(col) < a; col++ {
				top := prevY + (b-prevY)*(float64(col)-prevX)/(a-prevX)
				for row := max(0, int(math.Ceil(top))); row < r.Dy(); row++ {
					offset := c.pixels.PixOffset(r.Min.X+col, r.Min.Y+row)
					shade := shades[row]
					c.pixels.Pix[offset], c.pixels.Pix[offset+1], c.pixels.Pix[offset+2] = byte(shade), byte(shade>>8), byte(shade>>16)
				}
			}
		}
		prevX, prevY = a, b
	}
	c.raster.Draw(c.pixels, r, v.brush(), image.Point{})
}

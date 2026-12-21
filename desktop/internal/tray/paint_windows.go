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
	// Inter ships as a WebView-only WOFF2. Use the application's native
	// sans-serif fallback instead of letting GDI pick an arbitrary face.
	case "inter", "system", "":
		if name == "Segoe UI" && weight >= 600 {
			name = "Segoe UI Semibold"
		}
	}
	if number && m.theme.MonospaceNumbers {
		name = "Consolas"
	}
	return fontKey{name, size, weight}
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
	case quitApp:
		name, ink = "exit", p.secondary
		if state.hover || state.pressed {
			icon, ink = p.danger, p.danger
		}
	}
	if id != primary && (state.hover || state.pressed) {
		bg = p.wash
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
	if id == primary {
		f := m.font(14, 600, false)
		textWidth := c.text(label, f, ink, 0, 0, 0, 0)
		x := max(10, (w-textWidth-26)/2)
		c.icon(x, (h-18)/2, 18, name, icon)
		c.text(label, f, ink, x+26, 0, w-x-34, h)
		return
	}
	c.icon(12, (h-18)/2, 18, name, icon)
	c.text(label, m.font(14, 500, false), ink, 42, 0, w-80, h)
	if id == openApp {
		c.icon(w-29, (h-15)/2, 15, "external", p.secondary)
	}
}

func (m *menuFace) drawHeading(c *canvas) {
	s, p, w := m.status, m.palette, m.layout.width
	name := m.font(19, 600, false)
	if m.theme.FontFamily != "serif" {
		name.name = "Segoe UI Semibold"
	}
	c.text("HypoMux", name, p.ink, 19, 11, 132, 30)
	chip := s.phaseLabel()
	f := m.font(12, 600, false)
	color := p.status(s)
	bg := p.paper.mix(color, .105)
	color = color.readable(bg, 4.5)
	size := c.text(chip, f, color, 0, 0, 0, 0) + 33
	x := w - 18 - size
	c.round(x, 14, size, 24, 12, bg)
	c.round(x+10, 23, 6, 6, 3, color)
	c.text(chip, f, color, x+22, 14, size-28, 24)

	f = m.font(13, 450, false)
	if s.Phase == "repair" {
		c.text(s.text("请先修复配置文件，再启动聚合。", "Repair the configuration before starting."), f, p.secondary, 20, 43, w-40, 21)
		return
	}
	mode := s.modeLabel()
	if s.Mode == "tun" {
		mode = s.text("虚拟网卡 TUN", "Virtual NIC · TUN")
	}
	c.icon(19, 46, 16, "mode", p.focus)
	x = 41 + c.text(mode, f, p.secondary, 41, 43, w/2-28, 21)
	c.round(x+13, 48, 1, 12, 0, p.line)
	c.icon(x+26, 46, 16, "strategy", p.secondary)
	c.text(s.strategyLabel(), f, p.secondary, x+48, 43, w-x-64, 21)
	if !s.live() {
		return
	}
	c.round(16, 76, w-32, 96, m.theme.Radius, p.wash)
	c.round(w/2, 90, 1, 66, 0, p.line)
	for i, down := range []bool{true, false} {
		x0 := 32 + i*(w-32)/2
		color, label, icon, bps := p.download, s.text("下载", "Download"), "down", s.Download
		if !down {
			color, label, icon, bps = p.upload, s.text("上传", "Upload"), "up", s.Upload
		}
		c.icon(x0, 88, 16, icon, color)
		c.text(label, m.font(12, 500, false), p.secondary, x0+21, 86, 90, 20)
		num, unit := rate(bps)
		number := m.font(24, 600, true)
		suffix := fontKey{"Segoe UI", 12, 500}
		width := c.text(num, number, p.ink, 0, 0, 0, 0)
		available := (w-32)/2 - 36
		units := c.text(unit, suffix, p.secondary, 0, 0, 0, 0)
		for width+units+5 > available && number.size > 16 {
			number.size--
			width = c.text(num, number, p.ink, 0, 0, 0, 0)
		}
		width = min(width, available-units-5)
		c.text(num, number, p.ink, x0, 104, width+2, 32)
		c.text(unit, suffix, p.secondary, x0+width+5, 114, units+3, 20)
		m.trace(c, x0, 139, available+3, 22, down, color)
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
	path := pen{&c.raster, 1, 1.75 * c.scale}
	var prevX, prevY float64
	for i, pt := range points {
		a := c.scale + float64(pt.At.Sub(points[0].At))/float64(span)*float64(r.Dx()-c.px(2))
		b := c.scale + (1-value(i)/peak)*float64(r.Dy()-c.px(2))
		if i > 0 && a > prevX && pt.At.Sub(points[i-1].At) <= 2500*time.Millisecond {
			path.line(prevX, prevY, a, b)
		}
		prevX, prevY = a, b
	}
	c.raster.Draw(c.pixels, r, v.brush(), image.Point{})
}

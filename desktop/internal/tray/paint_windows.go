//go:build windows

package tray

import (
	"image"
	"image/draw"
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

func (m *menuFace) paintFrame(c *canvas) {
	p := m.palette
	card := c.pixels.Rect.Inset(c.px(trayGutter))
	radius := min(m.theme.Radius, 20) * c.scale
	clear(c.pixels.Pix)
	c.shadow(card, radius)
	c.roundRect(card, radius, p.line.mix(p.ink, .08))
	c.roundRect(card.Inset(1), max(0, radius-1), p.paper)
	if m.status.enabled(openApp) {
		r := m.layout.bounds(openApp)
		x, y := c.pixels.Rect.Dx()/2, (r.top+r.bottom)/2
		c.roundRect(image.Rect(x, y-c.px(6), x+1, y+c.px(6)), 0, p.line)
	}
}

// Compose the same row for the layered popup and for offscreen previews.
// GDI text fallback can zero the alpha channel. Restore it only inside the
// opaque content rows, never on the rounded outline or shadow.
func (m *menuFace) paintRow(frame *canvas, id itemID, state itemState) bool {
	r := m.layout.bounds(id)
	if r.h() == 0 {
		return true
	}
	row := newCanvas(r.w(), r.h(), m.layout.scale)
	if row == nil {
		return false
	}
	defer row.close()
	m.paint(row, id, state)
	for i := 3; i < len(row.pixels.Pix); i += 4 {
		row.pixels.Pix[i] = 255
	}
	draw.Draw(frame.pixels, image.Rect(r.left, r.top, r.right, r.bottom), row.pixels, image.Point{}, draw.Src)
	return true
}

func (m *menuFace) paint(c *canvas, id itemID, state itemState) {
	p, s, r := m.palette, m.status, m.layout.rows[id]
	c.fill(p.paper)
	if id == heading {
		m.drawHeading(c)
		return
	}
	w, h := r.w(), r.h()
	name, ink, bg := "open", p.secondary, p.paper
	radius := min(m.theme.FormRadius, 9)
	switch id {
	case primary:
		name, ink = "power", p.focus
		radius = min(m.theme.FormRadius, 10)
		switch {
		case !s.enabled(id):
			ink = p.secondary
		case s.Phase == "repair":
			name = "repair"
		case s.CleanupPending:
			name = "retry"
		case s.Phase == "starting" || s.Phase == "waiting_network":
			name = "cancel"
		case s.Phase != "stopped":
			ink = p.danger
		}
	case openApp:
		if state.hover || state.pressed {
			ink = p.focus
		}
	case quitApp:
		name = "exit"
		if state.hover || state.pressed {
			ink = p.danger
		}
	}
	_, option, selected := s.sourceOption(id)
	if id.isSource() {
		bg = p.wash
		if selected {
			bg, ink = p.startFill(state.hover, state.pressed), p.onAccent
		} else if state.hover || state.pressed {
			ink = p.focus
			bg = p.wash.mix(ink, .08)
			if state.pressed {
				bg = bg.mix(ink, .08)
			}
		}
	} else if !s.enabled(id) {
		bg = p.wash
	} else if id == primary && s.Phase == "stopped" && !s.CleanupPending {
		bg, ink = p.startFill(state.hover, state.pressed), p.onAccent
	} else if id == primary || state.hover || state.pressed {
		tint := .08
		if id == primary && state.hover {
			tint = .14
		}
		if state.pressed {
			tint += .08
		}
		bg = p.paper.mix(ink, tint)
	}
	if state.focus {
		c.round(0, 0, w, h, radius, p.focus)
		c.round(2, 2, w-4, h-4, max(radius-2, 0), p.paper)
		c.round(3, 3, w-6, h-6, max(radius-3, 0), bg)
	} else if id == primary && s.enabled(id) && !state.pressed {
		c.round(0, 0, w, h, radius, bg.mix(ink, .12))
		c.roundRect(c.pixels.Rect.Inset(1), max(0, radius*c.scale-1), bg)
	} else if bg != p.paper {
		c.round(0, 0, w, h, radius, bg)
	}
	ink = ink.readable(bg, 4.5)
	if id.isSource() {
		f := m.font(12, 450, false)
		offset := 0
		if selected {
			f, offset = m.font(12, 600, false), 16
		}
		x := (w - c.text(option, f, ink, 0, 0, 0, 0) - offset) / 2
		if selected {
			c.icon(x, (h-14)/2, 14, "check", ink)
		}
		c.text(option, f, ink, x+offset, 0, w-x-offset, h)
		return
	}
	label := s.caption(id)
	f := m.font(13, 450, false)
	size, gap := 16, 7
	switch id {
	case primary:
		f, size, gap = m.font(14, 600, false), 18, 8
	case quitApp:
		label = s.text("停止并退出", "Stop and quit")
		if s.Phase == "repair" || (s.Phase == "stopped" && !s.CleanupPending) {
			label = s.text("退出", "Quit")
		}
	}
	width := c.text(label, f, ink, 0, 0, 0, 0)
	x := max(6, (w-width-size-gap)/2)
	c.icon(x, (h-size)/2, size, name, ink)
	x += size + gap
	c.text(label, f, ink, x, 0, w-x-5, h)
}

func (m *menuFace) drawHeading(c *canvas) {
	s, p, w := m.status, m.palette, m.layout.rows[heading].w()
	const pad = 5
	c.brand(3, 2, 25)
	name := fontKey{menuLatin, 16, 600}
	if m.theme.FontFamily == "serif" {
		name.name = "Georgia"
	}
	c.text("HypoMux", name, p.ink, 36, 0, 116, 28)

	chip := s.phaseLabel()
	f := m.font(12, 600, false)
	tone := p.status(s)
	bg := p.paper.mix(tone, .075)
	color := tone.readable(bg, 4.5)
	size := c.text(chip, f, color, 0, 0, 0, 0) + 30
	x := w - 3 - size
	c.round(x, 3, size, 22, 11, bg)
	c.round(x+9, 11, 6, 6, 3, tone)
	c.text(chip, f, color, x+20, 3, size-26, 22)

	// Keep the divider one physical pixel even at fractional display scales.
	y := c.px(trayHeader)
	c.roundRect(image.Rect(c.px(pad), y, c.px(w-pad), y+1), 0, p.line)
	if s.Phase == "repair" {
		c.icon(pad, trayHeader+19, 18, "repair", p.warning)
		c.text(s.text("请先修复配置文件，再启动聚合。", "Repair the configuration before starting."), m.font(13, 450, false), p.ink, pad+26, trayHeader, w-2*pad-26, 56)
		return
	}

	mode := s.modeLabel()
	if s.Mode == "tun" {
		mode = s.text("虚拟网卡 TUN", "Virtual NIC · TUN")
	}
	info := func(y int, icon, label, value string, tone rgb) {
		c.icon(pad, y-8, 16, icon, tone)
		c.text(label, m.font(13, 450, false), p.secondary, pad+24, y-12, 92, 24)
		f := m.font(13, 600, false)
		width := c.text(value, f, p.ink, 0, 0, 0, 0)
		c.text(value, f, p.ink, w-pad-width, y-12, width+2, 24)
	}
	info(trayHeader+22, "mode", s.text("聚合模式", "Mode"), mode, p.download)
	info(trayHeader+53, "strategy", s.text("调度策略", "Strategy"), s.strategyLabel(), p.upload)
	if s.live() {
		m.drawRates(c, trayHeader+trayInfoHeight, w)
	}
}

func (m *menuFace) drawRates(c *canvas, top, w int) {
	s, p := m.status, m.palette
	c.round(0, top, w, trayRatesHeight-12, min(m.theme.Radius, 10), p.wash)
	download, upload := s.rateHeadings()
	for i, down := range []bool{true, false} {
		left := 12 + i*w/2
		tone, label, icon, bps := p.download, download, "down", s.Download
		if !down {
			tone, label, icon, bps = p.upload, upload, "up", s.Upload
		}
		c.icon(left, top+9, 15, icon, tone)
		c.text(label, m.font(12, 450, false), p.secondary, left+20, top+7, 100, 19)
		num, unit := rate(bps)
		number, suffix := m.font(21, 600, true), fontKey{menuLatin, 12, 450}
		width, available := c.text(num, number, p.ink, 0, 0, 0, 0), w/2-24
		units := c.text(unit, suffix, p.secondary, 0, 0, 0, 0)
		for width+units+5 > available && number.size > 16 {
			number.size--
			width = c.text(num, number, p.ink, 0, 0, 0, 0)
		}
		width = min(width, available-units-5)
		c.text(num, number, p.ink, left, top+24, width+2, 28)
		c.text(unit, suffix, p.secondary, left+width+5, top+31, units+3, 20)
		m.trace(c, left, top+55, available, 20, down, tone)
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
		n := m.status.pointValue(points[i], down)
		if n < 0 || math.IsInf(n, 0) || math.IsNaN(n) {
			return -1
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
	havePrevious := false
	for i, pt := range points {
		n := value(i)
		if n < 0 {
			havePrevious = false
			continue
		}
		a := c.scale + float64(pt.At.Sub(points[0].At))/float64(span)*float64(r.Dx()-c.px(2))
		b := c.scale + (1-n/peak)*float64(r.Dy()-c.px(2))
		if havePrevious && a > prevX && pt.At.Sub(points[i-1].At) <= 2500*time.Millisecond {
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
		havePrevious = true
	}
	c.raster.Draw(c.pixels, r, v.brush(), image.Point{})
}

//go:build windows

package tray

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"unsafe"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/vector"
	"golang.org/x/sys/windows"
)

var (
	gdi               = windows.NewLazySystemDLL("gdi32.dll")
	createDC          = gdi.NewProc("CreateCompatibleDC")
	createDIB         = gdi.NewProc("CreateDIBSection")
	deleteDC          = gdi.NewProc("DeleteDC")
	selectObject      = gdi.NewProc("SelectObject")
	deleteObject      = gdi.NewProc("DeleteObject")
	createFont        = gdi.NewProc("CreateFontW")
	setBackgroundMode = gdi.NewProc("SetBkMode")
	setTextColor      = gdi.NewProc("SetTextColor")
	drawText          = user32.NewProc("DrawTextW")
	flushGDI          = gdi.NewProc("GdiFlush")
)

type rect struct{ left, top, right, bottom int32 }

type bitmapInfo struct {
	size          uint32
	width, height int32
	planes, bits  uint16
	rest          [6]uint32
}

type fontKey struct {
	name         string
	size, weight int
}

// A top-down DIB in premultiplied BGRA. The popup retains its composed
// frame only while open. Temporary row canvases also support GDI text.
type canvas struct {
	dc, bitmap, original uintptr
	pixels               *image.RGBA // Windows DIBs use B,G,R,A byte order.
	scale                float64
	fonts                map[fontKey]uintptr
	faces                map[fontKey]font.Face
	raster               vector.Rasterizer
}

func newCanvas(w, h int, scale float64) *canvas {
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 {
		return nil
	}
	dc, _, _ := createDC.Call(0)
	if dc == 0 {
		return nil
	}
	info := bitmapInfo{size: 40, width: int32(w), height: -int32(h), planes: 1, bits: 32}
	var data unsafe.Pointer
	bmp, _, _ := createDIB.Call(dc, uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&data)), 0, 0)
	if bmp == 0 || data == nil {
		deleteDC.Call(dc)
		return nil
	}
	old, _, _ := selectObject.Call(dc, bmp)
	if old == 0 {
		deleteObject.Call(bmp)
		deleteDC.Call(dc)
		return nil
	}
	setBackgroundMode.Call(dc, 1)
	pixels := &image.RGBA{Rect: image.Rect(0, 0, w, h), Stride: w * 4, Pix: unsafe.Slice((*byte)(data), w*h*4)}
	return &canvas{dc: dc, bitmap: bmp, original: old, scale: scale, pixels: pixels, fonts: make(map[fontKey]uintptr)}
}

func (c *canvas) close() {
	selectObject.Call(c.dc, c.original)
	deleteObject.Call(c.bitmap)
	deleteDC.Call(c.dc)
	for _, f := range c.fonts {
		deleteObject.Call(f)
	}
	for _, face := range c.faces {
		face.Close()
	}
}

func (v rgb) brush() *image.Uniform {
	return image.NewUniform(color.RGBA{R: byte(v), G: byte(v >> 8), B: byte(v >> 16), A: 255})
}

func (v rgb) colorRef() uintptr {
	return uintptr((v&255)<<16 | (v & 0xff00) | (v >> 16))
}

func (c *canvas) px(x int) int { return int(math.Round(float64(x) * c.scale)) }

func (c *canvas) fill(v rgb) {
	draw.Draw(c.pixels, c.pixels.Rect, v.brush(), image.Point{}, draw.Src)
}

// Shadow opacity follows the distance to a rounded rectangle. Paint once
// per open, skipping the opaque center. Both falloffs reach zero inside
// the gutter, so the outermost pixels stay transparent to mouse input.
func (c *canvas) shadow(card image.Rectangle, radius float64) {
	cx, cy := float64(card.Min.X+card.Max.X)/2, float64(card.Min.Y+card.Max.Y)/2
	rx, ry := float64(card.Dx())/2-radius, float64(card.Dy())/2-radius
	inner := card.Inset(int(math.Ceil(radius)) + 1)
	for y := 0; y < c.pixels.Rect.Dy(); y++ {
		dy := max(0, math.Abs(float64(y)+.5-cy-2*c.scale)-ry)
		for x := 0; x < c.pixels.Rect.Dx(); x++ {
			if x == inner.Min.X && y >= inner.Min.Y && y < inner.Max.Y {
				x = inner.Max.X
			}
			dx := max(0, math.Abs(float64(x)+.5-cx)-rx)
			d := max(0, (math.Sqrt(dx*dx+dy*dy)-radius)/c.scale+2)
			ambient, contact := max(0, 1-d/12), max(0, 1-d/4)
			c.pixels.Pix[c.pixels.PixOffset(x, y)+3] = byte(math.Round(42*ambient*ambient + 10*contact*contact))
		}
	}
}

func (c *canvas) round(x, y, w, h int, radius float64, v rgb) {
	c.roundRect(image.Rect(c.px(x), c.px(y), c.px(x+w), c.px(y+h)), radius*c.scale, v)
}

func (c *canvas) roundRect(bounds image.Rectangle, radius float64, v rgb) {
	r := bounds.Intersect(c.pixels.Rect)
	if r.Empty() {
		return
	}
	if radius <= 0 {
		draw.Draw(c.pixels, r, v.brush(), image.Point{}, draw.Src)
		return
	}
	z := &c.raster
	z.Reset(r.Dx(), r.Dy())
	a, b := float32(r.Dx()), float32(r.Dy())
	d := min(float32(radius), a/2, b/2)
	k := d * .44771525
	z.MoveTo(d, 0)
	z.LineTo(a-d, 0)
	z.CubeTo(a-k, 0, a, k, a, d)
	z.LineTo(a, b-d)
	z.CubeTo(a, b-k, a-k, b, a-d, b)
	z.LineTo(d, b)
	z.CubeTo(k, b, 0, b-k, 0, b-d)
	z.LineTo(0, d)
	z.CubeTo(0, k, k, 0, d, 0)
	z.ClosePath()
	z.Draw(c.pixels, r, v.brush(), image.Point{})
}

// All line icons use a 24-unit grid with round caps and joins.
type pen struct {
	z            *vector.Rasterizer
	scale, width float64
}

func (p pen) line(coords ...float64) {
	for i := 2; i < len(coords); i += 2 {
		x, y, u, v := coords[i-2]*p.scale, coords[i-1]*p.scale, coords[i]*p.scale, coords[i+1]*p.scale
		angle := math.Atan2(v-y, u-x)
		for end := range 2 {
			for j := 0; j <= 8; j++ {
				t := angle + math.Pi*(float64(end)+.5+float64(j)/8)
				py, px := math.Sincos(t)
				a, b := float32(x+px*p.width/2), float32(y+py*p.width/2)
				if j == 0 && end == 0 {
					p.z.MoveTo(a, b)
				} else {
					p.z.LineTo(a, b)
				}
			}
			x, y = u, v
		}
		p.z.ClosePath()
	}
}

func (p pen) arc(x, y, r, from, to float64) {
	// A single outline avoids stacking round line caps on every pixel of
	// the small power and slider icons. Only the two open ends need caps.
	const steps = 40
	point := func(i int, offset float64) (float32, float32) {
		angle := from + (to-from)*float64(i)/steps
		s, c := math.Sincos(angle * math.Pi / 180)
		radius := r*p.scale + offset
		return float32(x*p.scale + c*radius), float32(y*p.scale + s*radius)
	}
	p.z.MoveTo(point(0, p.width/2))
	for i := 1; i <= steps; i++ {
		p.z.LineTo(point(i, p.width/2))
	}
	for i := steps; i >= 0; i-- {
		p.z.LineTo(point(i, -p.width/2))
	}
	p.z.ClosePath()
	if to-from < 360 {
		for _, angle := range []float64{from, to} {
			s, c := math.Sincos(angle * math.Pi / 180)
			u, v := x+c*r, y+s*r
			p.line(u, v, u, v)
		}
	}
}

func (c *canvas) icon(x, y, size int, name string, v rgb) {
	r := image.Rect(c.px(x), c.px(y), c.px(x+size), c.px(y+size)).Intersect(c.pixels.Rect)
	if r.Empty() {
		return
	}
	// Resolve tiny stroke joins at a higher resolution before compositing.
	// Only the icons are downsampled. Text stays on its native pixel grid.
	const samples = 3
	glyph := image.NewRGBA(image.Rect(0, 0, r.Dx()*samples, r.Dy()*samples))
	c.raster.Reset(glyph.Rect.Dx(), glyph.Rect.Dy())
	unit := float64(min(glyph.Rect.Dx(), glyph.Rect.Dy())) / 24
	p := pen{&c.raster, unit, 2 * unit}
	switch name {
	case "check":
		p.line(4, 12, 10, 18, 21, 6)
	case "power":
		p.line(12, 2, 12, 12)
		p.arc(12, 12, 9, -54, 234)
	case "cancel":
		p.line(5, 5, 19, 19)
		p.line(19, 5, 5, 19)
	case "retry":
		p.arc(12, 12, 9, -155, 157)
		p.line(3, 3, 3, 9, 9, 9)
	case "open":
		p.line(5, 4, 19, 4, 21, 6, 21, 18, 19, 20, 5, 20, 3, 18, 3, 6, 5, 4)
		p.line(3, 9, 21, 9)
		p.line(9, 9, 9, 20)
	case "exit":
		p.line(9, 3, 5, 3, 3, 5, 3, 19, 5, 21, 9, 21)
		p.line(10, 12, 21, 12)
		p.line(16, 7, 21, 12, 16, 17)
	case "mode":
		p.line(8, 3, 16, 3, 16, 9, 8, 9, 8, 3)
		p.line(12, 9, 12, 12)
		p.line(5, 15, 5, 12, 19, 12, 19, 15)
		p.line(2, 15, 8, 15, 8, 21, 2, 21, 2, 15)
		p.line(16, 15, 22, 15, 22, 21, 16, 21, 16, 15)
	case "strategy":
		p.line(3, 7, 6, 7)
		p.arc(9, 7, 3, 0, 360)
		p.line(12, 7, 21, 7)
		p.line(3, 17, 12, 17)
		p.arc(15, 17, 3, 0, 360)
		p.line(18, 17, 21, 17)
	case "down", "up":
		p.line(12, 3, 12, 21)
		if name == "down" {
			p.line(5, 14, 12, 21, 19, 14)
		} else {
			p.line(5, 10, 12, 3, 19, 10)
		}
	case "repair":
		p.line(12, 2, 21, 6, 20, 14, 17, 19, 12, 22, 7, 19, 4, 14, 3, 6, 12, 2)
		p.line(12, 7, 12, 12)
		p.line(12, 16, 12, 16)
	}
	c.raster.Draw(glyph, glyph.Rect, v.brush(), image.Point{})
	xdraw.CatmullRom.Scale(c.pixels, r, glyph, glyph.Rect, draw.Over, nil)
}

// DrawText performs CJK shaping and font fallback. Return logical width to
// place adjacent units, status pills and glyphs without fixed text offsets.
func (c *canvas) text(s string, font fontKey, ink rgb, x, y, w, h int) int {
	if s == "" {
		return 0
	}
	if font.name == menuSans || font.name == menuLatin {
		if width, ok := c.menuText(s, font, ink, x, y, w, h); ok {
			return width
		}
		if font.name == menuLatin {
			font.name = "Segoe UI"
		} else {
			font.name = "Microsoft YaHei UI"
		}
	}
	f, ok := c.fonts[font]
	if !ok {
		f, _, _ = createFont.Call(uintptr(-c.px(font.size)), 0, 0, 0, uintptr(font.weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(wide(font.name))))
		c.fonts[font] = f
	}
	old, _, _ := selectObject.Call(c.dc, f)
	defer selectObject.Call(c.dc, old)
	value := wide(s)
	area := rect{}
	const line = 0x20 | 0x800 // DT_SINGLELINE | DT_NOPREFIX
	drawText.Call(c.dc, uintptr(unsafe.Pointer(value)), ^uintptr(0), uintptr(unsafe.Pointer(&area)), line|0x400)
	width := int(math.Ceil(float64(area.right-area.left) / c.scale))
	if w > 0 && h > 0 {
		setTextColor.Call(c.dc, ink.colorRef())
		area = rect{int32(c.px(x)), int32(c.px(y)), int32(c.px(x + w)), int32(c.px(y + h))}
		drawText.Call(c.dc, uintptr(unsafe.Pointer(value)), ^uintptr(0), uintptr(unsafe.Pointer(&area)), line|4|0x8000)
		// Synchronize the batched GDI writes before drawing into DIB memory.
		flushGDI.Call()
	}
	return width
}

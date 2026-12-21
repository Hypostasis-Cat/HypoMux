//go:build windows

package tray

import (
	"bytes"
	_ "embed"
	"image"
	"image/draw"
	"image/png"
	"math"
	"sync"

	"github.com/Hypostasis-Cat/HypoMux/desktop/build"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Load once, on the first popup. Keep only the small, premultiplied BGRA
// mark in memory. The full-size source is shared with the desktop build.
var trayMark = sync.OnceValue(func() *image.RGBA {
	src, err := png.Decode(bytes.NewReader(build.Icon))
	if err != nil {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, 128, 128))
	xdraw.CatmullRom.Scale(img, img.Rect, src, src.Bounds(), draw.Src, nil)
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
	}
	return img
})

func (c *canvas) brand(x, y, size int) {
	target := image.Rect(c.px(x), c.px(y), c.px(x+size), c.px(y+size))
	if logo := trayMark(); logo != nil {
		xdraw.CatmullRom.Scale(c.pixels, target, logo, logo.Rect, draw.Over, nil)
	}
}

// Private Inter and Noto Sans SC subsets under the SIL Open Font License. These are
// rasterized in memory, without registering any fonts with the OS.
// See desktop/scripts/subset_ui_fonts.py and frontend/*License.txt.

//go:embed menu-450.ttf
var regularData []byte

//go:embed menu-600.ttf
var semiboldData []byte

//go:embed latin-450.ttf
var latinData []byte

//go:embed latin-600.ttf
var latinSemiboldData []byte

func lazyFont(data []byte) func() (*opentype.Font, error) {
	return sync.OnceValues(func() (*opentype.Font, error) { return opentype.Parse(data) })
}

var (
	regularFont       = lazyFont(regularData)
	semiboldFont      = lazyFont(semiboldData)
	latinFont         = lazyFont(latinData)
	latinSemiboldFont = lazyFont(latinSemiboldData)
)

const menuSans = "HypoMux SC"
const menuLatin = "Inter"

func (c *canvas) menuFace(key fontKey) font.Face {
	if face, ok := c.faces[key]; ok {
		return face
	}
	load, bold := regularFont, semiboldFont
	if key.name == menuLatin {
		load, bold = latinFont, latinSemiboldFont
	}
	if key.weight >= 600 {
		load = bold
	}
	source, err := load()
	if err != nil {
		return nil
	}
	face, err := opentype.NewFace(source, &opentype.FaceOptions{Size: float64(key.size) * c.scale, DPI: 72})
	if err != nil {
		return nil
	}
	if c.faces == nil {
		c.faces = make(map[fontKey]font.Face)
	}
	c.faces[key] = face
	return face
}

// Use one optical baseline for ideographs and mixed CJK/Latin labels.
// A missing glyph delegates the whole string to GDI with system fallback.
func (c *canvas) menuText(s string, key fontKey, ink rgb, x, y, w, h int) (int, bool) {
	face := c.menuFace(key)
	if face == nil {
		return 0, false
	}
	for _, r := range s {
		if _, ok := face.GlyphAdvance(r); !ok {
			return 0, false
		}
	}
	width := font.MeasureString(face, s)
	logical := int(math.Ceil(float64(width) / (64 * c.scale)))
	if w > 0 && h > 0 {
		r := image.Rect(c.px(x), c.px(y), c.px(x+w), c.px(y+h)).Intersect(c.pixels.Rect)
		if r.Empty() || width.Ceil() > r.Dx() {
			return 0, false
		}
		baseline := float64(r.Min.Y+r.Max.Y)/2 + .38*float64(key.size)*c.scale
		if key.name == menuLatin {
			baseline = math.Round(float64(r.Min.Y+r.Max.Y)/2 + .35*float64(key.size)*c.scale)
		}
		d := font.Drawer{
			Dst: c.pixels.SubImage(r).(draw.Image), Src: ink.brush(), Face: face,
			Dot: fixed.Point26_6{X: fixed.I(r.Min.X), Y: fixed.Int26_6(math.Round(baseline * 64))},
		}
		d.DrawString(s)
	}
	return logical, true
}

package tray

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

// Keep the Agent independent of the WebView and wallpaper service. Only
// read the visual choices needed by a popup, once when opening the menu.
type appearance struct {
	Mode, AccentPreset, CustomAccent, UploadColor string
	FontFamily, Density                           string
	BaseChroma, Radius, FormRadius                float64
	MonospaceNumbers                              bool
}

func readAppearance() appearance {
	f, err := os.Open(filepath.Join(storage.Directory(), "appearance.json"))
	if err != nil {
		return defaultAppearance()
	}
	defer f.Close()
	return parseAppearance(f)
}

func defaultAppearance() appearance {
	return appearance{Mode: "light", AccentPreset: "hypomux", UploadColor: "#9055ed", Radius: 14, FormRadius: 12}
}

func parseAppearance(r io.Reader) appearance {
	const limit = 64 << 10
	doc := struct {
		Version  int
		Settings appearance
	}{Settings: defaultAppearance()}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, &doc) != nil || doc.Version != 1 {
		return defaultAppearance()
	}
	p := doc.Settings
	p.Radius = math.Max(0, math.Min(24, p.Radius))
	p.FormRadius = math.Max(0, math.Min(20, p.FormRadius))
	p.BaseChroma = math.Max(0, math.Min(100, p.BaseChroma))
	return p
}

// Colors use the same sRGB order as the desktop CSS variables.
type rgb uint32

type palette struct {
	paper, wash, ink, secondary, line  rgb
	accent, onAccent, download, upload rgb
	success, warning, danger, focus    rgb
	dark                               bool
}

func hex(value string, fallback rgb) rgb {
	if len(value) == 7 && value[0] == '#' {
		if c, err := strconv.ParseUint(value[1:], 16, 24); err == nil {
			return rgb(c)
		}
	}
	return fallback
}

func (c rgb) mix(other rgb, amount float64) rgb {
	var result rgb
	for _, shift := range []uint{0, 8, 16} {
		a, b := float64((c>>shift)&255), float64((other>>shift)&255)
		result |= rgb(math.Round(a+(b-a)*amount)) << shift
	}
	return result
}

func (c rgb) luminance() float64 {
	channel := func(v rgb) float64 {
		x := float64(v&255) / 255
		if x <= .04045 {
			return x / 12.92
		}
		return math.Pow((x+.055)/1.055, 2.4)
	}
	return .2126*channel(c>>16) + .7152*channel(c>>8) + .0722*channel(c)
}

func contrast(a, b rgb) float64 {
	x, y := a.luminance(), b.luminance()
	return (max(x, y) + .05) / (min(x, y) + .05)
}

func (c rgb) readable(background rgb, minimum float64) rgb {
	var target rgb
	if background.luminance() < .18 {
		target = 0xffffff
	}
	for i := range 20 {
		v := c.mix(target, float64(i)/20)
		if contrast(v, background) >= minimum {
			return v
		}
	}
	return target
}

// Mirrors frontend/src/theme/{appearance.presets.ts,hero.css,material.tokens.css}.
func (a appearance) colors(systemDark bool) palette {
	p := palette{
		paper: 0xffffff, wash: 0xf4f6f9, ink: 0x191c23, secondary: 0x505968, line: 0xe6eaf0,
		success: 0x0e805b, warning: 0xa15b0d, danger: 0xc63450,
	}
	if a.Mode == "dark" || (a.Mode == "system" && systemDark) {
		p = palette{
			paper: 0x121315, wash: 0x1c1e21, ink: 0xf0f1f3, secondary: 0xc1c4cb, line: 0x303237,
			success: 0x56d8ac, warning: 0xffc469, danger: 0xff8a9e, dark: true,
		}
	}
	const blue = 0x1674f5
	c, ok := map[string]rgb{
		"jade": 0x097863, "clay": 0xb74e30, "camellia": 0xaf3969, "graphite": 0x424e63,
		"hypomux": blue, "system": 0x0f6cbd, "cyan": 0x087e8b, "purple": 0x7455c3,
		"orange": 0xb95c18, "green": 0x2e7d59, "rose": 0xd63675, "custom": hex(a.CustomAccent, blue),
	}[a.AccentPreset]
	if !ok {
		c = blue
	}
	chroma := a.BaseChroma / 100
	p.paper = p.paper.mix(c, .08*chroma)
	p.wash = p.wash.mix(c, .13*chroma)
	p.line = p.line.mix(c, .18*chroma)
	p.accent = c
	if p.dark && a.AccentPreset == "graphite" {
		p.accent = 0xd3dce9
	} else if p.dark && a.AccentPreset != "custom" {
		p.accent = c.readable(0x292929, 3.1)
	}
	p.onAccent = 0xffffff
	if contrast(p.accent, p.onAccent) < 4.5 {
		p.onAccent = 0x08111f
		if contrast(p.accent, p.onAccent) < 4.5 {
			p.accent = p.accent.readable(0xffffff, 4.5)
			p.onAccent = 0xffffff
		}
	}
	minimum, focusMinimum := 3.25, 4.6
	if p.dark {
		minimum, focusMinimum = 5.5, 6.0
	}
	p.focus = c.readable(p.paper, focusMinimum)
	p.download = c.readable(p.wash, minimum)
	p.upload = hex(a.UploadColor, 0x9055ed).readable(p.wash, minimum)
	return p
}

// Match the start button in the desktop window. Mid-range fills move
// away from the text color, almost black or white ones towards it.
func (p palette) startFill(hover, pressed bool) rgb {
	if !hover && !pressed {
		return p.accent
	}
	amount := .09
	if pressed {
		amount = .16
	}
	var shade rgb
	if tone := p.accent.luminance(); tone < .05 || (p.onAccent == 0x08111f && tone < .6) {
		shade = 0xffffff
	}
	return p.accent.mix(shade, amount)
}

func (p palette) status(s Status) rgb {
	switch s.Phase {
	case "running":
		return p.success
	case "repair", "degraded", "unknown":
		return p.warning
	case "starting", "stopping", "waiting_network":
		return p.focus
	case "failed":
		return p.danger
	default:
		return p.secondary
	}
}

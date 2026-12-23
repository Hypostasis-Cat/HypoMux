//go:build windows

package tray

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

func TestTrayEmbeddedAssets(t *testing.T) {
	if trayMark() == nil {
		t.Fatal("application mark failed to decode")
	}
	for _, english := range []bool{false, true} {
		for _, dpi := range []int{96, 120, 144, 168, 192} {
			s := Status{English: english, Phase: "running", Mode: "tun"}
			face := menuFace{status: s, theme: defaultAppearance()}
			c := &canvas{scale: float64(dpi) / 96}
			l := layout(s, face.theme, dpi, box{0, 0, 1920, 1080})
			width := l.rows[heading].w()
			check := func(text string, key fontKey, limit int) {
				t.Helper()
				actual, ok := c.menuText(text, key, 0, 0, 0, 0, 0)
				if !ok || actual == 0 || actual > limit {
					t.Fatalf("%q at %d DPI: available=%t width=%d limit=%d", text, dpi, ok, actual, limit)
				}
			}
			check("HypoMux", fontKey{menuLatin, 16, 600}, 116)
			check("128.6", face.font(21, 600, true), 80)
			for id := sourceAggregate; id <= sourceNIC; id++ {
				_, label, _ := s.sourceOption(id)
				for _, weight := range []int{450, 600} {
					check(label, face.font(12, weight, false), l.rows[id].w()-24)
				}
			}
			for _, source := range []string{"aggregate", "tun", "nic"} {
				s.source = source
				down, up := s.rateHeadings()
				check(down, face.font(12, 450, false), 100)
				check(up, face.font(12, 450, false), 100)
			}
			for _, phase := range []string{"repair", "stopped", "running", "degraded", "starting", "stopping", "waiting_network", "failed", "unknown"} {
				s.Phase = phase
				// Leave room for the title and the status dot plus padding.
				check(s.phaseLabel(), face.font(12, 600, false), width-36-116-33)
				check(s.caption(primary), face.font(14, 600, false), width-48)
			}
			check(s.caption(openApp), face.font(13, 450, false), l.rows[openApp].w()-35)
			check(s.text("停止并退出", "Stop and quit"), face.font(13, 450, false), l.rows[quitApp].w()-35)
			check(s.text("虚拟网卡 TUN", "Virtual NIC · TUN"), face.font(13, 600, false), width-138)
			for _, strategy := range []string{"weighted", "adaptive-throughput", "latency-first", "round-robin", "unknown"} {
				s.Strategy = strategy
				check(s.strategyLabel(), face.font(13, 600, false), width-138)
			}
			for _, label := range []string{"聚合模式", "调度策略", "下载", "上传", "打开主界面", "停止并退出"} {
				if !english {
					check(label, face.font(13, 450, false), 104)
				}
			}
			for _, f := range c.faces {
				f.Close()
			}
		}
	}
}

func checkFrame(t *testing.T, c *canvas, l menuLayout) {
	t.Helper()
	img := c.pixels
	g := l.px(trayGutter)
	card := img.Rect.Inset(g)
	mid := card.Dx()/2 + g
	if img.RGBAAt(mid, 0).A != 0 || img.RGBAAt(mid, g-1).A == 0 || img.RGBAAt(mid, g).A != 255 {
		t.Fatal("missing shadow, clipped gutter or translucent card border")
	}
	// Reject binary clipping even when the shadow itself has partial alpha.
	for _, corner := range []struct{ x, y, sx, sy int }{
		{card.Min.X, card.Min.Y, 1, 1}, {card.Max.X - 1, card.Min.Y, -1, 1},
		{card.Min.X, card.Max.Y - 1, 1, -1}, {card.Max.X - 1, card.Max.Y - 1, -1, -1},
	} {
		partial := 0
		for dx := range l.px(14) {
			for dy := range l.px(14) {
				v := img.RGBAAt(corner.x+dx*corner.sx, corner.y+dy*corner.sy)
				if v.A > 64 && v.A < 248 {
					partial++
				}
			}
		}
		if partial < 4 {
			t.Fatalf("aliased corner at %d,%d: %d partially covered pixels", corner.x, corner.y, partial)
		}
	}
}

// Render the same DIBs as the live owner-drawn controls. Test data never
// reaches the service or the notification area.
func TestNativeTrayRendering(t *testing.T) {
	pref := defaultAppearance()
	dark := pref
	dark.Mode = "dark"
	purple := pref
	purple.AccentPreset = "purple"
	purple.UploadColor, purple.BaseChroma, purple.Radius = "#008484", 16, 16
	wisteria := purple
	wisteria.Mode = "dark"
	graphite := dark
	graphite.AccentPreset, graphite.UploadColor = "graphite", "#00808A"
	graphite.BaseChroma, graphite.Radius, graphite.FormRadius = 8, 10, 8
	custom := dark
	custom.AccentPreset = "cyan"
	custom.UploadColor = "#878bff"
	custom.BaseChroma = 45
	custom.Radius, custom.FormRadius = 18, 14
	live := Status{Phase: "running", Mode: "tun", Strategy: "adaptive-throughput", Download: 128.6 * (1 << 20), Upload: 7.4 * (1 << 20)}
	for i, n := range []float64{34, 40, 36, 35, 56, 49, 66, 82, 68, 72, 67, 60, 65, 78, 80, 74, 99, 110, 103, 111, 120, 105, 98, 101, 118, 136, 127, 134, 122, 127, 128.6} {
		live.History = append(live.History, observe.Point{At: time.Unix(int64(i), 0), Download: n * (1 << 20), Upload: (n/25 + float64(i%4)) * (1 << 20)})
	}
	en := live
	en.English, en.Mode, en.SystemProxyTakeover, en.Strategy = true, "proxy", true, "round-robin"
	tun, nic := live, en
	tun.source, nic.source = "tun", "nic"
	tunNIC := live
	tunNIC.source = "nic"
	for i := range live.History {
		pt := &live.History[i]
		pt.NIC = &observe.NICRates{Total: &observe.Rate{Download: pt.Download, Upload: pt.Upload}}
		if i != 15 {
			pt.TUN = &observe.Rate{Download: pt.Download, Upload: pt.Upload}
		}
	}
	waiting := FromView(observe.View{Snapshot: observe.EngineSnapshot{Phase: "running", Mode: "tun", RateSource: "tun"}}, false, false)
	directView := observe.View{Snapshot: observe.EngineSnapshot{
		Phase: "running", Mode: "tun", RateSource: "tun", TUN: &observe.Rate{Download: 8 << 20},
	}}
	for i := range 31 {
		directView.History = append(directView.History, observe.Point{At: time.Unix(int64(i), 0), TUN: directView.Snapshot.TUN})
	}
	for _, tc := range []struct {
		name         string
		pref         appearance
		status       Status
		dpi          int
		focus, hover itemID
	}{
		{"idle", pref, Status{Phase: "stopped", Mode: "proxy", SystemProxyTakeover: true}, 96, 0, 0},
		{"tun", pref, Status{Phase: "stopped", Mode: "tun"}, 96, 0, 0},
		{"tun-hidpi", pref, Status{Phase: "stopped", Mode: "tun"}, 192, 0, 0},
		{"tun-dark", dark, Status{Phase: "stopped", Mode: "tun"}, 96, 0, 0},
		{"tun-hover", pref, Status{Phase: "stopped", Mode: "tun"}, 120, 0, primary},
		{"purple", purple, Status{Phase: "stopped", Mode: "tun"}, 96, 0, 0},
		{"purple-hidpi", purple, Status{Phase: "stopped", Mode: "tun"}, 192, 0, 0},
		{"purple-live", purple, live, 120, 0, 0},
		{"wisteria-live", wisteria, live, 120, 0, 0},
		{"graphite", graphite, Status{Phase: "stopped", Mode: "tun"}, 120, 0, 0},
		{"graphite-hover", graphite, Status{Phase: "stopped", Mode: "tun"}, 120, 0, primary},
		{"graphite-live", graphite, live, 120, 0, 0},
		{"graphite-hidpi", graphite, live, 192, openApp, 0},
		{"running", pref, live, 96, 0, 0},
		{"tun-rates", pref, tun, 144, 0, 0},
		{"tun-direct", pref, FromView(directView, false, false), 144, 0, 0},
		{"nic-rates", dark, nic, 144, 0, 0},
		{"nic-selected", pref, tunNIC, 120, 0, 0},
		{"source-focus", dark, tun, 120, sourceNIC, 0},
		{"missing-rates", pref, waiting, 144, 0, 0},
		{"dark", dark, live, 120, 0, 0},
		{"dark-hidpi", dark, live, 192, 0, 0},
		{"english", custom, en, 144, openApp, 0},
		{"waiting", pref, Status{Phase: "waiting_network", Mode: "proxy", English: true, Strategy: "weighted"}, 96, 0, openApp},
		{"repair", dark, Status{Phase: "repair"}, 144, 0, quitApp},
		{"repair-en", pref, Status{Phase: "repair", English: true}, 96, 0, 0},
		{"degraded", pref, Status{Phase: "degraded", Mode: "tun", Strategy: "weighted"}, 168, 0, quitApp},
		{"stopping", dark, Status{Phase: "stopping", Mode: "tun"}, 96, quitApp, 0},
		{"recovery", pref, Status{Phase: "failed", Mode: "tun", CleanupPending: true, English: true}, 120, primary, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			l := layout(tc.status, tc.pref, tc.dpi, box{0, 0, 1920, 1080})
			face := menuFace{tc.status, l, tc.pref, tc.pref.colors(false)}
			c := newCanvas(l.px(l.width), l.px(l.height), l.scale)
			if c == nil {
				t.Fatal("cannot allocate popup surface")
			}
			defer c.close()
			face.paintFrame(c)
			for i := range l.rows {
				id := itemID(i)
				if !face.paintRow(c, id, itemState{focus: tc.focus == id, hover: tc.hover == id}) {
					t.Fatalf("painting row %d failed", id)
				}
			}
			if tc.status.Phase == "stopped" && !tc.status.CleanupPending {
				r := l.bounds(primary)
				// Sample clear of the edge, icon and centered label.
				v := c.pixels.RGBAAt(r.left+l.px(14), (r.top+r.bottom)/2)
				got := rgb(v.R) | rgb(v.G)<<8 | rgb(v.B)<<16
				if want := face.palette.startFill(tc.hover == primary, false); got != want {
					t.Fatalf("start background #%06x, want #%06x", got, want)
				}
			}
			img := image.NewRGBA(c.pixels.Rect)
			checkFrame(t, c, l)
			var ink int
			for y := 0; y < img.Rect.Dy(); y++ {
				for x := 0; x < img.Rect.Dx(); x++ {
					v := c.pixels.RGBAAt(x, y)
					if v.R > v.A || v.G > v.A || v.B > v.A {
						t.Fatalf("non-premultiplied pixel at %d,%d: %+v", x, y, v)
					}
					img.SetRGBA(x, y, color.RGBA{R: v.B, G: v.G, B: v.R, A: v.A})
					if v.A == 255 && rgb(v.R)|rgb(v.G)<<8|rgb(v.B)<<16 != face.palette.paper {
						ink++
					}
				}
			}
			if ink < l.px(l.width)*12 {
				t.Fatal("blank popup")
			}
			if dir := os.Getenv("HYPOMUX_TRAY_RENDER_DIR"); dir != "" {
				out, err := os.Create(filepath.Join(dir, "tray-"+tc.name+".png"))
				if err != nil {
					t.Fatal(err)
				}
				defer out.Close()
				if err := png.Encode(out, img); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

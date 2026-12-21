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
		s := Status{English: english}
		face := menuFace{status: s, theme: defaultAppearance()}
		for _, dpi := range []int{96, 120, 144, 168, 192} {
			c := &canvas{scale: float64(dpi) / 96}
			width := layout(s, face.theme, dpi, box{0, 0, 1920, 1080}).rows[heading].w()
			check := func(text string, key fontKey, limit int) {
				t.Helper()
				actual, ok := c.menuText(text, key, 0, 0, 0, 0, 0)
				if !ok || actual == 0 || actual > limit {
					t.Fatalf("%q at %d DPI: available=%t width=%d limit=%d", text, dpi, ok, actual, limit)
				}
			}
			check("HypoMux", fontKey{menuLatin, 17, 600}, 122)
			check("128.6", face.font(21, 600, true), 80)
			for _, phase := range []string{"repair", "stopped", "running", "degraded", "starting", "stopping", "waiting_network", "failed", "unknown"} {
				s.Phase = phase
				check(s.phaseLabel(), face.font(12, 600, false), width-169)
				check(s.caption(primary), face.font(14, 600, false), width-48)
			}
			for _, strategy := range []string{"weighted", "adaptive-throughput", "latency-first", "round-robin", "unknown"} {
				s.Strategy = strategy
				check(s.strategyLabel(), face.font(13, 600, false), width/2-22)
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

// Render the same DIBs as the live owner-drawn controls. Test data never
// reaches the service or the notification area.
func TestNativeTrayRendering(t *testing.T) {
	pref := defaultAppearance()
	dark := pref
	dark.Mode = "dark"
	purple := pref
	purple.AccentPreset = "purple"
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
	for _, tc := range []struct {
		name         string
		pref         appearance
		status       Status
		dpi          int
		focus, hover itemID
	}{
		{"idle", pref, Status{Phase: "stopped", Mode: "proxy", SystemProxyTakeover: true}, 96, 0, 0},
		{"purple", purple, Status{Phase: "stopped", Mode: "tun"}, 96, 0, 0},
		{"purple-hidpi", purple, Status{Phase: "stopped", Mode: "tun"}, 192, 0, 0},
		{"purple-live", purple, live, 120, 0, 0},
		{"running", pref, live, 96, 0, 0},
		{"dark", dark, live, 120, 0, 0},
		{"english", custom, en, 144, openApp, 0},
		{"waiting", pref, Status{Phase: "waiting_network", Mode: "proxy", English: true, Strategy: "weighted"}, 96, 0, openApp},
		{"repair", dark, Status{Phase: "repair"}, 144, 0, quitApp},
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
			for id := range l.rows {
				r := l.bounds(itemID(id))
				if r.h() == 0 {
					continue
				}
				row := newCanvas(r.w(), r.h(), l.scale)
				if row == nil {
					t.Fatal("cannot allocate menu item")
				}
				face.paint(row, itemID(id), itemState{focus: tc.focus == itemID(id), hover: tc.hover == itemID(id)})
				copied := row.blit(c.dc, r.left, r.top)
				flushGDI.Call()
				row.close()
				if !copied {
					t.Fatalf("copying row %d failed", id)
				}
			}
			img := image.NewRGBA(c.pixels.Rect)
			var ink int
			clip := face.windowRegion()
			if clip != 0 {
				defer deleteObject.Call(clip)
			}
			inside := gdi.NewProc("PtInRegion")
			radius := l.px(face.cornerRadius()) + 1
			for y := 0; y < img.Rect.Dy(); y++ {
				for x := 0; x < img.Rect.Dx(); x++ {
					if clip != 0 && min(x, img.Rect.Dx()-1-x) < radius && min(y, img.Rect.Dy()-1-y) < radius {
						if hit, _, _ := inside.Call(clip, uintptr(x), uintptr(y)); hit == 0 {
							continue
						}
					}
					v := c.pixels.RGBAAt(x, y)
					img.SetRGBA(x, y, color.RGBA{R: v.B, G: v.G, B: v.R, A: 255})
					if rgb(v.R)|rgb(v.G)<<8|rgb(v.B)<<16 != face.palette.paper {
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

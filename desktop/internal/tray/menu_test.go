package tray

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

func TestTrayShowsOnlyLiveAgentHistory(t *testing.T) {
	view := observe.View{Sequence: 42, Snapshot: observe.EngineSnapshot{
		Phase: "running", Mode: "proxy", Weighted: true, DownloadBPS: 1 << 20, UploadBPS: 512,
	}, History: []observe.Point{{At: time.Unix(100, 0)}}}
	s := FromView(view, false, true)
	if len(s.History) != 1 || &s.History[0] != &view.History[0] || s.sequence != 42 ||
		s.caption(heading) != "HypoMux · Local proxy · Running · Schedule by weight · Download 1.0 MB/s · Upload 512 B/s" {
		t.Fatalf("wrong live view: %s", s.caption(heading))
	}
	view.Snapshot.Stale = true
	if s = FromView(view, false, false); len(s.History) != 0 || s.live() || strings.Contains(s.caption(heading), "下载") {
		t.Fatal("stale data must not appear live")
	}
	view.Snapshot = observe.EngineSnapshot{Phase: "starting", BindingRefresh: "reconnecting"}
	if s = FromView(view, false, false); s.caption(primary) != "取消重连" || s.phaseLabel() != "正在重连" || s.History != nil {
		t.Fatal(s)
	}
}

func TestTrayCannotReverseStaleIntent(t *testing.T) {
	base := Status{Phase: "running", Mode: "proxy", Strategy: "weighted", startedAt: time.Unix(80, 0)}
	current := base
	var calls []string
	a := Actions{
		Current: func() Status { return current },
		Command: func(start bool) {
			if start {
				calls = append(calls, "start")
			} else {
				calls = append(calls, "stop")
			}
		},
		Show: func() { calls = append(calls, "show") },
		Quit: func() { calls = append(calls, "quit") },
	}
	for _, change := range []func(*Status){
		func(s *Status) { s.Phase = "stopped" }, func(s *Status) { s.Mode = "tun" },
		func(s *Status) { s.SystemProxyTakeover = true }, func(s *Status) { s.Strategy = "round-robin" },
		func(s *Status) { s.startedAt = time.Unix(160, 0) }, func(s *Status) { s.CleanupPending = true },
	} {
		current = base
		change(&current)
		a.invoke(base, primary)
		a.invoke(base, quitApp)
	}
	current = Status{Phase: "stopped"}
	a.invoke(Status{Phase: "waiting_network"}, primary)
	a.invoke(Status{Phase: "stopping"}, primary)
	a.invoke(Status{Phase: "repair"}, openApp)
	a.invoke(current, heading)
	a.invoke(current, primary)
	current = base
	current.Download = 33000
	current.sequence++
	a.invoke(base, primary)
	a.invoke(base, openApp)
	a.invoke(base, quitApp)
	if got := strings.Join(calls, ","); got != "start,stop,show,quit" {
		t.Fatal(got)
	}
}

func TestTrayFitsMonitorWorkArea(t *testing.T) {
	for _, work := range []box{{0, 0, 1920, 1032}, {-1920, -900, 0, 128}, {48, -1600, 2560, 0}, {0, 72, 800, 600}} {
		for _, dpi := range []int{96, 120, 144, 168, 192, 216, 384} {
			for _, s := range []Status{{Phase: "running", Mode: "tun"}, {Phase: "degraded", Mode: "proxy", English: true}, {Phase: "repair"}, {Phase: "stopped", English: true}} {
				for _, density := range []string{"standard", "compact", "comfortable"} {
					l := layout(s, appearance{Density: density}, dpi, work)
					if l.scale < .85 || l.rows[primary].h() < 38 || (l.rows[openApp].h() == 0) != (s.Phase == "repair") || l.rows[quitApp].bottom > l.height {
						t.Fatal(s, l)
					}
					open, quit := l.bounds(openApp), l.bounds(quitApp)
					if l.bounds(primary).bottom >= quit.top ||
						quit.right != l.bounds(primary).right || quit.bottom >= l.px(l.height) {
						t.Fatalf("action boundary mismatch at %d DPI: %+v", dpi, l)
					}
					first, middle, last := l.bounds(sourceAggregate), l.bounds(sourceTUN), l.bounds(sourceNIC)
					if s.live() {
						if first.top != l.bounds(heading).bottom || first.bottom >= l.bounds(primary).top ||
							first.left != l.bounds(primary).left || last.right != l.bounds(primary).right ||
							first.top != last.top || first.bottom != last.bottom || first.right >= last.left ||
							(middle.h() > 0) != (s.Mode == "tun") || (middle.h() > 0 &&
							(middle.left <= first.right || middle.right >= last.left || middle.top != first.top || middle.bottom != first.bottom)) {
							t.Fatalf("source buttons overlap or drift at %d DPI: %+v", dpi, l)
						}
					} else if first.h()+middle.h()+last.h() != 0 || l.bounds(heading).bottom != l.bounds(primary).top {
						t.Fatalf("inactive menu reserved space for the picker: %+v", l)
					}
					if s.enabled(openApp) && (open.top != quit.top || open.bottom != quit.bottom ||
						open.right >= quit.left || open.left != l.bounds(primary).left || math.Abs(float64(open.w()-quit.w())) > 1) {
						t.Fatalf("footer actions overlap or drift at %d DPI: %+v", dpi, l)
					}
					if !s.enabled(openApp) && quit.left != l.bounds(primary).left {
						t.Fatalf("repair mode left a hole in the footer: %+v", l)
					}
					for _, x := range []int{work.left - 32, work.right + 8} {
						for _, y := range []int{work.top - 20, work.bottom + 20} {
							r := l.position(work, x, y)
							if r.left < work.left+6 || r.top < work.top+6 || r.right > work.right-6 || r.bottom > work.bottom-6 {
								t.Fatal(dpi, work, r)
							}
						}
					}
				}
			}
		}
	}
	if l := layout(Status{Phase: "running"}, defaultAppearance(), 96, box{0, 0, 220, 200}); l.scale >= .85 {
		t.Fatal("tiny work area should use system menu")
	}
}

func TestTrayClearsIconCell(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		work := box{-1920, 0, 0, 1040}
		l := layout(Status{Phase: "stopped"}, defaultAppearance(), dpi, work)
		x, y := -120, 952
		r := l.position(work, x, y)
		if r.bottom > y-l.px(30) || r.right < x || r.left > x {
			t.Fatalf("popup %v covers the overflow icon cell at %d DPI", r, dpi)
		}
	}
}

func TestTrayRateUnitsAndPrecision(t *testing.T) {
	for _, tc := range []struct {
		n           float64
		value, unit string
	}{
		{0, "0.0", "MB/s"}, {17.5, "18", "B/s"}, {1024, "1", "KB/s"}, {2560, "3", "KB/s"},
		{1 << 20, "1.0", "MB/s"}, {(1 << 20) * 12.25, "12.3", "MB/s"}, {1000 << 20, "1000", "MB/s"},
		{1 << 30, "1.00", "GB/s"}, {math.NaN(), "—", ""}, {math.Inf(1), "—", ""}, {-1, "—", ""},
	} {
		if n, u := rate(tc.n); n != tc.value || u != tc.unit {
			t.Errorf("%v: got %q %q", tc.n, n, u)
		}
	}
}

func TestTrayReadsBoundedDesktopAppearance(t *testing.T) {
	for _, bad := range []string{"", `{"version":2,"settings":{"mode":"dark"}}`, `{"version":1,"settings":{"radius":1e800}}`, strings.Repeat(" ", 64<<10) + `{"version":1,"settings":{"mode":"dark"}}`} {
		if got := parseAppearance(strings.NewReader(bad)); got != defaultAppearance() {
			t.Fatal(got)
		}
	}
	p := parseAppearance(strings.NewReader(`{"version":1,"settings":{"accentPreset":"custom","customAccent":"#FFee55","mode":"system","uploadColor":"#5544FF","fontFamily":"deng","monospaceNumbers":true,"baseChroma":333,"formRadius":-1,"radius":111,"density":"compact","backgroundSource":"local"}}`))
	if p.BaseChroma != 100 || p.Radius != 24 || p.FormRadius != 0 || p.FontFamily != "deng" || !p.MonospaceNumbers || p.Density != "compact" ||
		!p.colors(true).dark || p.colors(false).dark || p.colors(true).accent != 0xffee55 || p.colors(false).upload != 0x5544ff {
		t.Fatal(p)
	}
}

func TestGraphiteUsesSilverControlsOnlyInDarkMode(t *testing.T) {
	p := defaultAppearance()
	p.AccentPreset, p.Mode = "graphite", "system"
	if dark := p.colors(true); dark.paper != 0x121315 || dark.accent != 0xd3dce9 || dark.onAccent != 0x08111f {
		t.Fatalf("dark graphite controls: %+v", dark)
	}
	if light := p.colors(false); light.accent != 0x424e63 || light.onAccent != 0xffffff {
		t.Fatalf("light graphite controls: %+v", light)
	}
	p.AccentPreset, p.CustomAccent = "custom", "#424e63"
	if custom := p.colors(true); custom.accent != 0x424e63 {
		t.Fatalf("custom swatch was replaced: %+v", custom)
	}
}

func TestTrayThemeContrast(t *testing.T) {
	for _, mode := range []string{"light", "dark"} {
		for _, accent := range []string{"hypomux", "purple", "jade", "clay", "camellia", "graphite", "cyan", "system", "green", "orange", "rose", "custom", "other"} {
			for _, color := range []string{"#000000", "#FFFFFF", "#787878", "#FEFF00", "#172838", "invalid"} {
				theme := appearance{Mode: mode, AccentPreset: accent, CustomAccent: color, UploadColor: color, BaseChroma: 100}
				p := theme.colors(false)
				for _, fill := range []rgb{p.startFill(false, false), p.startFill(true, false), p.startFill(true, true)} {
					if contrast(fill, p.onAccent) < 4.5 {
						t.Fatalf("start label contrast for %s/%s against #%06x", mode, accent, fill)
					}
				}
				minimum := 3.25
				if p.dark {
					minimum = 4.6
				}
				if contrast(p.onAccent, p.accent) < 4.5 || contrast(p.focus, p.paper) < 4.5 || contrast(p.download, p.wash) < minimum || contrast(p.upload, p.wash) < minimum ||
					contrast(p.secondary, p.paper) < 4.5 || contrast(p.ink, p.wash) < 4.5 {
					t.Fatalf("unreadable theme %+v: %+v", theme, p)
				}
			}
		}
	}
}

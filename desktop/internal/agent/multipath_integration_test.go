//go:build windows && multipathintegration

package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Compile this test next to the freshly built Core. Use the production
// sibling lookup and desktop role without starting a tray, GUI or service.
func TestMultipathDesktopSibling(t *testing.T) {
	t.Setenv("USERPROFILE", t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(exe), "hypomux-engine.exe")); err != nil {
		t.Fatal("build the test beside hypomux-engine.exe")
	}
	dir := t.TempDir()
	const profile = `{"profile_format":"hypomux-profile","profile_version":1,"mode":"proxy","system_proxy_takeover":false,"disable_external_control":true,"close_to_tray":false,"autostart":false,"auto_start_engine":false,"auto_connect_wifi":false}`
	for name, data := range map[string]string{"settings.json": profile, "blocked_domains.json": "{}"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := testAgentInProfile(t, dir, nil)
	cfg := a.Settings.Get()
	if a.RepairRequired() || cfg.SystemProxyTakeover || cfg.AutoStartEngine || !cfg.DisableExternalControl || cfg.Autostart {
		t.Fatal("unsafe lab startup settings")
	}
	for _, mode := range []string{"independent", "shared"} {
		q := reqFor(a, "multipath.start", map[string]string{"mode": mode, "scheduler": "adaptive"})
		s := readMultipath(t, a, q)
		if s.State != "running" {
			t.Fatalf("start %s: %s/%s", mode, s.State, s.Error)
		}
		deadline := time.Now().Add(48 * time.Second)
		for s.State == "running" && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
			s = readMultipath(t, a, reqFor(a, "multipath.status"))
		}
		m := s.Result
		if s.State != "completed" || s.Mode != mode || m == nil || m.Adaptive == nil || len(m.Paths) != 2 || m.Bytes != 1536<<10 {
			t.Fatalf("result %s: %s/%s", mode, s.State, s.Error)
		}
		t.Logf("%s %.3f Mbps: %+v", mode, m.Mbps, *m.Adaptive)
		if m.Adaptive.State != mode || m.Adaptive.Rounds < 2 {
			t.Fatal("check the timing or path selection in the local reference scenario")
		}
		if s := readMultipath(t, a, reqFor(a, "multipath.stop")); s.State != "idle" || s.Result != nil || s.Proxy != nil {
			t.Fatal("status retained after stop")
		}
	}
}

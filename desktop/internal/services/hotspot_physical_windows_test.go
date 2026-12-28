//go:build windows

package services

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"golang.org/x/sys/windows"
)

var physicalHotspotUplink = flag.String("hypomux.hotspot-uplink", "", "opt in to a Windows TUN and hotspot cycle on this physical uplink")

// Run only as an explicitly elevated standalone test, with a matching Core
// and its bundled runtime in bin/. No installed service or user profile is
// used. The same PrepareSharing and ApplySharing path serves approved CLI jobs.
func TestWindowsPhysicalHotspot(t *testing.T) {
	if *physicalHotspotUplink == "" {
		t.Skip("requires explicit -hypomux.hotspot-uplink and Windows elevation")
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("run the standalone Windows test with user-approved elevation")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(exe)
	f, err := os.CreateTemp(root, "hotspot-cycle-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	note := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		t.Log(line)
		fmt.Fprintln(f, line)
		f.Sync()
	}
	// Only fixed categories go to disk. Native errors may name interfaces,
	// paths, system accounts or the test AP.
	must := func(stage string, err error) {
		t.Helper()
		if err == nil {
			return
		}
		reason := "other"
		for _, code := range []string{"预检", "连接验证", "连通性", "配置已", "网卡绑定", "没有可用", "DNS", "WFP", "sing-box", "timeout", "deadline", "Access is denied", "TUN profile discovery", "tethering capability", "hotspot radio selection", "network baseline", "access point configuration", "shared egress verification", "hotspot.inspect", "Windows 热点未准备好", "Internet Connection Sharing", "existing Windows hotspot"} {
			if strings.Contains(err.Error(), code) {
				reason = code
				break
			}
		}
		note("%s failed (%s)", stage, reason)
		t.FailNow()
	}
	nics, err := net.Interfaces()
	must("interfaces", err)
	if slices.ContainsFunc(nics, func(n net.Interface) bool { return strings.EqualFold(n.Name, "HypoMux-Tun") }) {
		note("existing TUN preserved")
		t.FailNow()
	}
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	t.Setenv("HYPOMUX_ENGINE_PATH", filepath.Join(root, "bin", "hypomux-engine.exe"))
	settings := config.New()
	adapters := NewAdapterService(settings)
	rows, err := adapters.List()
	must("inventory", err)
	i := slices.IndexFunc(rows, func(r AdapterView) bool {
		return r.Name == *physicalHotspotUplink && !r.IsVirtual && r.Operational && r.Address != ""
	})
	if i < 0 {
		note("no matching physical uplink")
		t.FailNow()
	}
	must("select", settings.UpdateSelectedAdapters([]string{rows[i].ID}))
	_, err = settings.UpdateFields(config.Settings{}, []string{"strict_route", "system_proxy_takeover"})
	must("profile", err)
	s := NewEngineServiceWithDomainsAndHostPrivilege(settings, adapters, nil, HostPrivilegeCompatibility{Elevated: true})
	defer func() {
		err := s.Close()
		note("TUN cleanup=%t", err == nil)
		if err != nil {
			t.Error("TUN cleanup failed")
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 270*time.Second)
	defer cancel()
	hello, err := s.client.Ensure(ctx)
	must("standalone Core", err)
	if !hello.Elevated || !slices.Contains(hello.Capabilities, "hotspot.inspect") {
		note("independent Core lacks elevation or hotspot inspection")
		t.FailNow()
	}
	radios, err := s.HotspotAdapters()
	must("radios", err)
	if len(radios) != 1 || radios[0].Upstream || !strings.EqualFold(radios[0].Status, "Disconnected") {
		note("expected one idle dedicated radio, count=%d", len(radios))
		t.FailNow()
	}
	prefs := HotspotConfig{SSID: "HypoMux-test-" + rand.Text()[:8], Password: rand.Text(), Band: "auto", AdapterID: radios[0].ID}
	must("save temporary hotspot", s.SaveHotspotPreferences(prefs))
	note("starting isolated TUN")
	_, err = s.StartContext(ctx, "tun")
	must("TUN start", err)
	apply := func(start bool) HotspotStatus {
		t.Helper()
		rows, err := adapters.List()
		must("inventory refresh", err)
		change, _, err := s.PrepareSharing(start)
		must("prepare sharing", err)
		plan := ApprovedPlan{Revisions: settings.Revisions(), Adapters: PinAdapterConsent(rows)}
		status, err := s.ApplySharing(ctx, change, plan)
		note("start=%t state=%s gateway=%t verified=%t check=%s clients=%d", start, status.State, status.GatewayAddress != "", status.SharingVerified, status.SharingCheck, status.Clients)
		must("apply sharing", err)
		return status
	}
	note("TUN running")
	on := apply(true)
	s.mu.Lock()
	worker := s.hotspot
	s.mu.Unlock()
	if worker == nil || on.State != "running" || on.GatewayAddress == "" || on.HotspotAdapterID == "" {
		t.Fatal("radio and gateway not ready")
	}
	time.Sleep(3 * time.Second)
	if s.HotspotStatus().State != "running" {
		t.Fatal("radio did not stay active")
	}
	stopped := apply(false)
	final := worker.snapshot()
	off := final.HotspotOffConfirmed != nil && *final.HotspotOffConfirmed
	restored := final.ConfigurationRestored != nil && *final.ConfigurationRestored
	note("off=%t restored=%t clean=%t idle=%s", off, restored, final.CleanupComplete, final.IdleTimeout)
	if stopped.State != "stopped" || !off || !restored || !final.CleanupComplete || final.CleanupError != "" {
		t.Fatal("incomplete Windows hotspot teardown")
	}
}

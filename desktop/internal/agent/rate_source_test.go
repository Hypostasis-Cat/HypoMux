package agent

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/tray"
)

func TestRateSourceFollowsActiveModeAcrossDesktopTrayAndRestart(t *testing.T) {
	a := testAgent(t, nil)
	a.cancel()
	a.workers.Wait()
	patch := func(key, value string) control.Response {
		return ask(a, control.Desktop, reqFor(a, "config.patch", map[string]string{key: value}, []string{key}))
	}
	stamp := time.Now()
	snap := observe.EngineSnapshot{
		Phase: "running", Mode: "tun", StartedAt: stamp.Add(-time.Minute), SampledAt: stamp,
		TUN: &observe.Rate{Download: 8 << 20, Upload: 1024},
		NIC: &observe.NICRates{Total: &observe.Rate{Download: 12 << 20, Upload: 2048}},
	}
	a.state.Publish(snap)
	first := a.State()
	changed := a.StateChanged()
	rev := a.Settings.Revisions()
	for _, bad := range [][2]string{{"proxy_rate_source", "tun"}, {"tun_rate_source", "auto"}, {"tun_rate_source", ""}} {
		if out := patch(bad[0], bad[1]); out.Error == nil {
			t.Fatal("accepted invalid source", bad)
		}
	}
	if a.State().Sequence != first.Sequence || a.Settings.Revisions() != rev {
		t.Fatal("invalid choice changed the published state")
	}
	if out := patch("tun_rate_source", "tun"); out.Error != nil {
		t.Fatal(out.Error)
	}
	select {
	case <-changed:
	default:
		t.Fatal("open tray did not receive the source change")
	}
	var desktop observe.View
	reply := ask(a, control.Desktop, reqFor(a, "state.wait", first.Sequence))
	if err := json.Unmarshal(reply.Result, &desktop); err != nil || reply.Error != nil {
		t.Fatal(reply.Error, err)
	}
	menu := tray.FromView(a.State(), false, false)
	if desktop.Snapshot.RateSource != "tun" || menu.Download != desktop.Snapshot.TUN.Download || menu.Upload != 1024 ||
		len(desktop.History) != 1 || !desktop.Snapshot.SampledAt.Equal(stamp) || desktop.History[0].Download != 0 {
		t.Fatal("disagreeing sources or synthetic sample", desktop, menu)
	}
	if publicView(a.State()).Download != 0 || a.state.Read().Snapshot.RateSource != "" {
		t.Fatal("display choice leaked into automation or the shared sample")
	}
	if out := patch("proxy_rate_source", "nic"); out.Error != nil {
		t.Fatal(out.Error)
	}
	if a.State().Snapshot.RateSource != "tun" {
		t.Fatal("editing proxy preferences relabeled a TUN session")
	}
	snap.Mode = "proxy"
	a.state.Publish(snap)
	if got := tray.FromView(a.State(), false, false); got.Download != 12<<20 || got.Upload != 2048 {
		t.Fatal("tray did not follow the session without a UI", got)
	}
	rev.Preferences += 2
	if got := a.Settings.Revisions(); got != rev {
		t.Fatal("speed display changed other revisions", got)
	}
	reopened := config.New()
	if reopened.RateSource("tun") != "tun" || reopened.RateSource("proxy") != "nic" {
		t.Fatal("lost saved choices after restart")
	}
}

func TestTraySelectionWakesHomeWithoutSamplingOrOpeningAWindow(t *testing.T) {
	a := testAgent(t, nil)
	a.cancel()
	a.workers.Wait()
	stamp := time.Now()
	snap := observe.EngineSnapshot{
		Phase: "degraded", Mode: "tun", SampledAt: stamp, StartedAt: stamp.Add(-time.Minute),
		TUN: &observe.Rate{Download: 8 << 20}, NIC: &observe.NICRates{Total: &observe.Rate{Download: 12 << 20}},
	}
	a.state.Publish(snap)
	before, changed := a.State(), a.StateChanged()
	rev := a.Settings.Revisions()
	if err := a.SetRateSource("tun", "tun"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	default:
		t.Fatal("source change did not wake observers")
	}
	var home observe.View
	out := ask(a, control.Desktop, reqFor(a, "state.wait", before.Sequence))
	if err := json.Unmarshal(out.Result, &home); err != nil || out.Error != nil {
		t.Fatal(out.Error, err)
	}
	if home.Sequence != before.Sequence+1 || home.Snapshot.RateSource != "tun" ||
		!home.Snapshot.SampledAt.Equal(stamp) || home.Snapshot.DownloadBPS != 0 ||
		len(home.History) != 1 || tray.FromView(a.State(), false, false).Download != 8<<20 {
		t.Fatal("selection or sample mismatch", home)
	}
	if err := a.SetRateSource("tun", "tun"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetRateSource("tun", "auto"); err == nil {
		t.Fatal("accepted an invalid source")
	}
	if err := a.SetRateSource("proxy", "nic"); err != nil {
		t.Fatal(err)
	}
	if a.State().Sequence != home.Sequence || a.Settings.RateSource("proxy") != "" {
		t.Fatal("repeated, invalid or stale clicks changed the displayed source")
	}
	snap.Mode, snap.Phase = "proxy", "running"
	a.state.Publish(snap)
	if err := a.SetRateSource("proxy", "tun"); err == nil {
		t.Fatal("TUN must be unavailable in proxy mode")
	}
	if err := a.SetRateSource("proxy", "nic"); err != nil {
		t.Fatal(err)
	}
	rev.Preferences += 2
	if a.Settings.Revisions() != rev || tray.FromView(a.State(), false, false).Download != 12<<20 {
		t.Fatal("wrong proxy selection or network preferences changed")
	}
	snap.Phase = "stopped"
	a.state.Publish(snap)
	if err := a.SetRateSource("proxy", "aggregate"); err != nil {
		t.Fatal(err)
	}
	saved := config.New()
	if saved.RateSource("tun") != "tun" || saved.RateSource("proxy") != "nic" {
		t.Fatal("inactive menu changed a saved choice or reopening lost the preferences")
	}
}

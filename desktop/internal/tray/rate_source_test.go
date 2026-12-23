package tray

import (
	"slices"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

func TestSourceActionsUseOnlyTheDisplayedLiveMode(t *testing.T) {
	current := Status{Phase: "running", Mode: "tun"}
	var writes []string
	a := Actions{
		Current:       func() Status { return current },
		SetRateSource: func(mode, source string) { writes = append(writes, mode+"/"+source) },
	}
	shown := current
	if shown.caption(sourceAggregate) != "聚合速率 · 已选中" || shown.caption(sourceNIC) != "网卡实际速率" {
		t.Fatal("missing accessible selection")
	}
	a.invoke(shown, sourceTUN)
	current.source = "tun"
	current.sequence++
	a.invoke(shown, sourceNIC)
	current.Mode = "proxy"
	a.invoke(shown, sourceAggregate) // late TUN menu click
	a.invoke(current, sourceTUN)     // hidden control
	a.invoke(current, sourceNIC)
	current.Phase = "degraded"
	a.invoke(current, sourceAggregate)
	for _, phase := range []string{"starting", "stopping", "unknown", "repair", "stopped"} {
		current.Phase = phase
		a.invoke(current, sourceNIC)
	}
	if !slices.Equal(writes, []string{"tun/tun", "tun/nic", "proxy/nic", "proxy/aggregate"}) {
		t.Fatal(writes)
	}
}

func TestManualRateSourceAppliesToLabelsAndHistory(t *testing.T) {
	tun := &observe.Rate{Download: 8 << 20, Upload: 1024}
	nic := &observe.NICRates{Total: &observe.Rate{Download: 12 << 20, Upload: 2048}}
	v := observe.View{Sequence: 7, Snapshot: observe.EngineSnapshot{
		Phase: "degraded", Mode: "tun", RateSource: "tun", TUN: tun, NIC: nic,
	}, History: []observe.Point{{Download: 34, Upload: 12, NIC: nic}, {TUN: tun, NIC: nic}}}
	s := FromView(v, false, false)
	if s.rateLabel() != "TUN 下载 8.0 MB/s · TUN 上传 1 KB/s" || s.pointValue(s.History[0], true) >= 0 ||
		s.pointValue(s.History[1], false) != 1024 {
		t.Fatal(s)
	}
	v.Snapshot.RateSource = "nic"
	n := FromView(v, false, false)
	if n.rateLabel() != "网卡下载 12.0 MB/s · 网卡上传 2 KB/s" || !n.sameActions(s) ||
		n.pointValue(n.History[0], true) != 12<<20 || n.pointValue(n.History[1], false) != 2048 {
		t.Fatal(n)
	}
	v.Snapshot.NIC = &observe.NICRates{}
	if missing := FromView(v, false, false); missing.History != nil || missing.rateLabel() != "网卡下载 — · 网卡上传 —" {
		t.Fatal("incomplete adapter rates must stay unavailable", missing)
	}
	v.Snapshot.RateSource, v.Snapshot.TUN = "tun", nil
	if missing := FromView(v, false, false); missing.History != nil || missing.rateLabel() != "TUN 下载 — · TUN 上传 —" {
		t.Fatal("missing TUN must stay unavailable", missing)
	}
	v.Snapshot.TUN = &observe.Rate{}
	if idle := FromView(v, false, false); idle.Download != 0 || idle.Upload != 0 || idle.History == nil {
		t.Fatal("a measured zero is valid", idle)
	}
	v.Snapshot.Mode, v.Snapshot.TUN = "proxy", tun
	if core := FromView(v, false, false); core.Download != 0 || core.pointValue(core.History[0], true) != 34 {
		t.Fatal("stale TUN choice in proxy mode or mutated history", core)
	}
}

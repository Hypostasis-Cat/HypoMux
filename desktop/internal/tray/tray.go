// Package tray is the Agent's native control surface. It must work without
// WebView2, a browser event loop, or a connected UI.
package tray

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

type Status struct {
	CleanupPending      bool
	Phase               string
	Mode                string
	SystemProxyTakeover bool
	English             bool
	Strategy            string
	Reconnecting        bool
	Download, Upload    float64
	History             []observe.Point
	source              string
	startedAt           time.Time
	sequence            uint64
}

// Tray reads are projections of the Agent's immutable view. Opening a menu
// never takes a subscription or starts another telemetry request.
func FromView(view observe.View, takeover, english bool) Status {
	s := FromSnapshot(view.Snapshot, takeover, english)
	if s.live() {
		if s.Download >= 0 && s.Upload >= 0 {
			s.History = view.History
		}
		s.sequence = view.Sequence
	}
	return s
}

// FromSnapshot uses the same committed proxy scope as the desktop. Editing
// next-launch preferences must not relabel the session that is still running.
func FromSnapshot(snapshot observe.EngineSnapshot, takeover, english bool) Status {
	phase := snapshot.Phase
	if (phase == "running" || phase == "degraded") && snapshot.ActiveProxy != nil {
		takeover = snapshot.ActiveProxy.SystemProxyTakeover
	}
	if snapshot.Stale {
		phase = "unknown"
	}
	strategy := snapshot.Strategy
	if strategy == "" && snapshot.Weighted {
		strategy = "weighted"
	}
	source := snapshot.RateSource
	if source != "nic" && !(source == "tun" && snapshot.Mode == "tun") {
		source = "aggregate"
	}
	down, up := displayRates(source, snapshot.DownloadBPS, snapshot.UploadBPS, snapshot.TUN, snapshot.NIC)
	return Status{
		Phase: phase, Mode: snapshot.Mode, CleanupPending: snapshot.CleanupPending,
		SystemProxyTakeover: takeover, English: english,
		Strategy: strategy, Reconnecting: snapshot.BindingRefresh != "",
		source: source, Download: down, Upload: up, startedAt: snapshot.StartedAt,
	}
}

// Resolve the same source for both the numbers and every historical point.
// Negative values are unavailable to rate() and break the sparkline.
func displayRates(source string, down, up float64, tun *observe.Rate, nic *observe.NICRates) (float64, float64) {
	switch source {
	case "tun":
		if tun != nil {
			return tun.Download, tun.Upload
		}
	case "nic":
		if nic != nil && nic.Total != nil {
			return nic.Total.Download, nic.Total.Upload
		}
	default:
		return down, up
	}
	return -1, -1
}

func (s Status) pointValue(pt observe.Point, down bool) float64 {
	d, u := displayRates(s.source, pt.Download, pt.Upload, pt.TUN, pt.NIC)
	if down {
		return d
	}
	return u
}

type Actions struct {
	Current       func() Status
	Changed       func() <-chan struct{}
	Show          func()
	Command       func(start bool)
	SetRateSource func(mode, source string)
	Quit          func()
	EndSession    func()
}

func (a Actions) endSession() {
	if a.EndSession != nil {
		a.EndSession()
	} else {
		a.Quit()
	}
}

func (s Status) text(zh, en string) string {
	if s.English {
		return en
	}
	return zh
}

func (s Status) live() bool { return s.Phase == "running" || s.Phase == "degraded" }

func (s Status) modeLabel() string {
	if s.Mode == "tun" {
		return "TUN"
	}
	if s.SystemProxyTakeover {
		return s.text("系统代理", "System proxy")
	}
	return s.text("本地代理", "Local proxy")
}

func (s Status) strategyLabel() string {
	switch s.Strategy {
	case "weighted":
		return s.text("按照权重调度", "Schedule by weight")
	case "elastic-throughput":
		return s.text("弹性聚合", "Elastic aggregation")
	case "adaptive-throughput":
		return s.text("自适应速度", "Adaptive speed")
	case "latency-first":
		return s.text("低延迟优先", "Low latency first")
	case "round-robin", "":
		return s.text("最大速度优先", "Maximum speed first")
	}
	return s.text("策略待确认", "Unknown strategy")
}

func (s Status) phaseLabel() string {
	switch s.Phase {
	case "repair":
		return s.text("配置只读", "Read-only")
	case "running":
		return s.text("运行中", "Running")
	case "degraded":
		return s.text("部分链路异常", "Degraded")
	case "starting":
		if s.Reconnecting {
			return s.text("正在重连", "Reconnecting")
		}
		return s.text("正在连接", "Connecting")
	case "stopping":
		return s.text("正在停止", "Stopping")
	case "waiting_network":
		return s.text("等待网络", "Waiting for network")
	case "stopped":
		return s.text("未启动", "Idle")
	case "failed":
		if s.CleanupPending {
			return s.text("网络待恢复", "Recovery needed")
		}
		return s.text("连接失败", "Connection failed")
	}
	return s.text("状态待确认", "Status unknown")
}

func (s Status) label() (status, command string, start, enabled bool) {
	if s.Phase == "repair" {
		return s.text("HypoMux · 配置只读", "HypoMux · Read-only configuration"),
			s.text("查看修复说明", "View repair instructions"), false, true
	}
	status = fmt.Sprintf("HypoMux · %s · %s", s.modeLabel(), s.phaseLabel())
	start = s.Phase == "stopped" && !s.CleanupPending
	command = s.text("停止聚合", "Stop aggregation")
	if start {
		command = s.text("启动聚合", "Start aggregation")
	}
	switch s.Phase {
	case "starting":
		command = s.text("取消启动", "Cancel start")
		if s.Reconnecting {
			command = s.text("取消重连", "Cancel reconnection")
		}
	case "stopping":
		command = s.text("正在停止", "Stopping")
	case "waiting_network":
		command = s.text("取消等待", "Cancel wait")
	}
	if s.CleanupPending {
		command = s.text("重试恢复网络", "Retry network cleanup")
	}
	return status, command, start, s.Phase != "stopping"
}

func (s Status) quitLabel() string {
	if s.Phase == "repair" || (s.Phase == "stopped" && !s.CleanupPending) {
		return s.text("退出 HypoMux", "Quit HypoMux")
	}
	return s.text("停止并退出 HypoMux", "Stop and quit HypoMux")
}

// Match the home page's binary thresholds, units and precision.
func rate(bps float64) (string, string) {
	if math.IsInf(bps, 0) || math.IsNaN(bps) || bps < 0 {
		return "—", ""
	}
	value, unit, digits := bps, "B/s", 0
	switch {
	case bps == 0:
		return "0.0", "MB/s"
	case bps >= 1<<30:
		value, unit, digits = bps/(1<<30), "GB/s", 2
	case bps >= 1<<20:
		value, unit = bps/(1<<20), "MB/s"
		if value < 1000 {
			digits = 1
		}
	case bps >= 1<<10:
		value, unit = bps/(1<<10), "KB/s"
	}
	// Match the desktop's toFixed rounding on half-unit samples.
	scale := math.Pow10(digits)
	return strconv.FormatFloat(math.Round(value*scale)/scale, 'f', digits, 64), unit
}

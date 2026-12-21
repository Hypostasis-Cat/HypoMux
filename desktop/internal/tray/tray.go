// Package tray is the Agent's native control surface. It must work without
// WebView2, a browser event loop, or a connected UI.
package tray

import "fmt"

type Status struct {
	CleanupPending bool
	Phase          string
	Mode           string
	English        bool
}

type Actions struct {
	Current    func() Status
	Show       func()
	Command    func(start bool)
	Quit       func()
	EndSession func()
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

func (s Status) label() (status, command string, start, enabled bool) {
	switch s.Phase {
	case "running":
		status = s.text("聚合中", "Running")
	case "degraded":
		status = s.text("降级运行", "Degraded")
	case "starting":
		status = s.text("正在启动", "Starting")
	case "stopping":
		status = s.text("正在停止", "Stopping")
	case "waiting_network":
		status = s.text("等待网络", "Waiting for network")
	case "failed", "unknown":
		status = s.text("需要检查", "Needs attention")
	default:
		status = s.text("未启动", "Idle")
		start = true
	}
	mode := s.text("系统代理", "Proxy")
	if s.Mode == "tun" {
		mode = "TUN"
	}
	status = fmt.Sprintf("HypoMux · %s · %s", mode, status)
	command = s.text("停止聚合", "Stop aggregation")
	if start {
		command = s.text("启动聚合", "Start aggregation")
	}
	if s.CleanupPending && s.Phase == "failed" {
		command = s.text("重试恢复网络", "Retry network cleanup")
	}
	return status, command, start, s.Phase != "stopping"
}

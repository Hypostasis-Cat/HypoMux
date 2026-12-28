package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/releaseversion"
)

func errorHint(code string) string {
	switch code {
	case "offline":
		return "请在安装目录执行 hypomux-cli agent start，再查询状态"
	case "version", "protocol":
		return "请核对 CLI 和后台版本，使用同一安装包中的程序"
	case "peer", "transport":
		return "请使用同目录的 hypomux-cli.exe 原文件，并核对 Windows 用户和登录会话"
	case "forbidden":
		return "请检查后台和 CLI 的权限级别、配置修复提示及设置中的「允许外部工具连接」"
	case "denied", "approval_required":
		return "请在本机查看 HypoMux 确认提示"
	case "pending", "unknown", "stale":
		return "先核对原操作及 hypomux-cli status，不要重复提交"
	case "cleanup":
		return "请重试 hypomux-cli stop --wait，并确认网络已恢复"
	case "timeout":
		return "请检查后台是否响应，必要时用 --timeout 调整等待时间"
	}
	return ""
}

type versionData struct {
	Version     string `json:"version"`
	CLI         string `json:"cli_version"`
	Protocol    int    `json:"protocol_version"`
	AgentStatus string `json:"agent_status,omitempty"`
	*control.AgentVersion
}

type doctorData struct {
	versionData
	Ready  bool              `json:"ready"`
	Checks []control.Finding `json:"checks"`
}

func (v versionData) text() string {
	agent, core := "不可用（"+v.AgentStatus+"）", "未知"
	if v.AgentVersion != nil {
		agent = v.Agent
		if v.Core != "" {
			core = v.Core
		} else if !v.CoreConnected {
			core = "未连接"
		}
	}
	return fmt.Sprintf("HypoMux CLI %s · 控制协议 v%d · Agent %s · Core %s\n", v.CLI, v.Protocol, agent, core)
}

func (d doctorData) text() string {
	var b strings.Builder
	b.WriteString(d.versionData.text())
	for _, item := range d.Checks {
		fmt.Fprintf(&b, "[%s] %s  %s\n", item.Level, item.Code, item.Hint)
	}
	return b.String()
}

func (d *doctorData) check(code, level, hint string) {
	d.Checks = append(d.Checks, control.Finding{Code: code, Level: level, Hint: hint})
}

func regularFile(dir, name string) bool {
	info, err := os.Lstat(filepath.Join(dir, name))
	return err == nil && info.Mode().IsRegular()
}

func (d *doctorData) inspectFiles(path string) {
	dir := filepath.Dir(path)
	if path == "" || !strings.EqualFold(filepath.Base(path), "hypomux-cli.exe") {
		d.check("cli_name", "warning", "请使用安装目录中的 hypomux-cli.exe 原文件")
	} else {
		d.check("cli_name", "pass", "CLI 文件名正确")
	}
	if path != "" && regularFile(dir, "hypomux.exe") {
		d.check("agent_file", "pass", "同目录已找到 hypomux.exe")
	} else {
		d.check("agent_file", "warning", "未找到同目录后台，请核对安装位置或修复安装")
	}
	for _, name := range []string{"hypomux-engine.exe", "sing-box.exe", "wintun.dll"} {
		if path == "" || (!regularFile(dir, name) && !regularFile(dir, filepath.Join("bin", name))) {
			d.check("runtime_file", "warning", "未找到 "+name+"，请检查完整安装包")
		} else {
			d.check("runtime_file", "pass", "已找到 "+name)
		}
	}
}

func readAgentVersion(ctx context.Context, app agentclient.Application) (*control.AgentVersion, error) {
	req, _ := control.NewRequest("version")
	raw, err := app.Invoke(ctx, req)
	if err != nil {
		return nil, err
	}
	info, err := decode[control.AgentVersion](raw, "core_connected")
	if err != nil || strings.TrimSpace(info.Agent) == "" || (!info.CoreConnected && info.Core != "") {
		return nil, control.Failure("protocol", "后台版本响应无效")
	}
	return &info, nil
}

func localVersion() versionData {
	return versionData{Version: version, CLI: releaseversion.CurrentVersion, Protocol: control.Version}
}

func inspectInstallation(ctx context.Context, mode commandMode, app agentclient.Application, hello control.Hello, err error) output {
	v := localVersion()
	v.AgentStatus = "connected"
	if err == nil {
		if slices.Contains(hello.Methods, "version") {
			v.AgentVersion, err = readAgentVersion(ctx, app)
		} else {
			v.AgentStatus = "unsupported"
		}
	}
	if err != nil {
		v.AgentStatus = connectionFailure(err).Error.Code
	}
	// The local build version remains useful even without a reachable Agent.
	if mode == versionInfo {
		return output{Status: "ok", AgentID: app.AgentID, Data: v}
	}
	d := doctorData{versionData: v}
	exe, _ := os.Executable()
	d.inspectFiles(exe)
	failure := func(err error) output {
		out := connectionFailure(err)
		d.check(out.Error.Code, "error", out.Error.Message)
		out.AgentID, out.Data = app.AgentID, d
		return out
	}
	if err != nil {
		return failure(err)
	}
	d.check("handshake", "pass", "已通过本机身份、外部授权和协议检查")
	if v.AgentVersion == nil {
		d.check("agent_version", "warning", "当前后台不提供版本信息，请核对安装版本")
	} else if v.CLI != v.Agent {
		return failure(control.Failure("version", "CLI 和后台发行版本不同"))
	} else {
		d.check("agent_version", "pass", "CLI 和后台版本一致")
	}
	if !slices.Contains(hello.Methods, "status") {
		return failure(control.Failure("forbidden", "后台未提供状态查询"))
	}
	req, _ := control.NewRequest("status")
	raw, err := app.Invoke(ctx, req)
	if err != nil {
		return failure(err)
	}
	state, err := decode[statusData](raw)
	if err != nil {
		return failure(control.Failure("protocol", err.Error()))
	}
	if state.CleanupPending {
		return failure(control.Failure("cleanup", "网络清理尚未完成"))
	}
	if state.Stale {
		return failure(control.Failure("stale", "后台采样已过期"))
	}
	if state.Phase == "failed" {
		return failure(errors.New("聚合会话异常，请在 HypoMux 查看诊断"))
	}
	d.check("status", "pass", "可读取聚合状态 · "+state.Phase)
	if state.Connectivity == "unverified" {
		d.check("connectivity", "warning", "TUN 已启动，联网探测未通过")
	}
	d.Ready = true
	return output{Status: "ok", AgentID: app.AgentID, Data: d}
}

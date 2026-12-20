package agent

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func external(role control.Role) bool { return role == control.CLI || role == control.MCP }

// Public data is projected, never derived by trying to redact serialized
// desktop responses. In particular do not disclose endpoints, command lines,
// subscription URLs, IPs, connection targets or hotspot credentials.
type status struct {
	Phase        string    `json:"phase"`
	Mode         string    `json:"mode"`
	Strategy     string    `json:"strategy"`
	Connected    bool      `json:"core_connected"`
	Stale        bool      `json:"stale"`
	Download     float64   `json:"download_bps"`
	Upload       float64   `json:"upload_bps"`
	Connections  int       `json:"connections"`
	SessionBytes int64     `json:"session_bytes,string"`
	SampledAt    time.Time `json:"sampled_at"`
}

func publicStatus(s services.EngineSnapshot) status {
	return status{Phase: s.Phase, Mode: s.Mode, Strategy: s.Strategy, Connected: s.CoreConnected, Stale: s.Stale, Download: s.DownloadBPS, Upload: s.UploadBPS, Connections: s.Connections, SessionBytes: s.SessionBytes, SampledAt: s.SampledAt}
}

type link struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	Selected    bool    `json:"selected"`
	Weight      int     `json:"weight"`
	Download    float64 `json:"download_bps"`
	Upload      float64 `json:"upload_bps"`
	Connections int     `json:"connections"`
}

func (a *Agent) publicLinks() ([]link, error) {
	adapters, err := a.Adapters.List()
	if err != nil {
		return nil, err
	}
	current := a.State().Snapshot
	result := make([]link, 0, len(adapters))
	for _, adapter := range adapters {
		l := link{ID: adapter.ID, Kind: adapter.Kind, Selected: adapter.Selected, Weight: adapter.Weight}
		for _, runtime := range current.Adapters {
			if runtime.ID == adapter.ID || runtime.ID == adapter.Name {
				l.Download = runtime.DownloadBPS
				l.Upload = runtime.UploadBPS
				l.Connections = runtime.Connections
				break
			}
		}
		result = append(result, l)
	}
	return result, nil
}

func (a *Agent) approve(ctx context.Context, p control.Peer, action string, expected services.AppSettings) error {
	if a.host.Approve == nil {
		return control.Failure("approval_required", "没有可用的确认界面")
	}
	if !a.approving.CompareAndSwap(false, true) {
		return control.Failure("busy", "已有外部请求等待确认")
	}
	defer a.approving.Store(false)
	wait, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	text := fmt.Sprintf("来源 %s · PID %d\n\n%s\n\n仅允许本次操作？", p.Role, p.PID, action)
	if !a.host.Approve(wait, text) || wait.Err() != nil {
		return control.Failure("denied", "用户未批准此次操作或确认已过期")
	}
	if !reflect.DeepEqual(expected, a.Settings.Cached()) {
		return control.Failure("stale", "确认期间设置已改变，请重新查询后再试")
	}
	return nil
}

func (a *Agent) registerAutomation() {
	on := a.router.register
	on("status", get(func() status { return publicStatus(a.State().Snapshot) }), control.CLI, control.MCP)
	on("links", zero(a.publicLinks), control.CLI, control.MCP)
	on("scheduling.set", func(ctx context.Context, p control.Peer, r control.Request) (any, error) {
		var strategy string
		var preview bool
		if err := params(r, &strategy, &preview); err != nil {
			return nil, err
		}
		if !slices.Contains([]string{"round-robin", "weighted", "adaptive-throughput", "latency-first"}, strategy) {
			return nil, control.Failure("invalid", "不支持的调度策略")
		}
		settings := a.Settings.Cached()
		if preview {
			return map[string]any{"strategy": strategy, "current": a.State().Snapshot.Strategy, "requires_approval": true, "existing_connections": "retained"}, nil
		}
		if r.AgentID != a.router.id {
			return nil, control.Failure("stale", "后台已更换，请重新查询")
		}
		if prior, ok, err := a.operations.Lookup(p.Role, r); ok {
			return prior, err
		}
		if err := a.approve(ctx, p, "将新聚合连接的调度策略改为 "+strategy, settings); err != nil {
			return nil, err
		}
		return a.operations.Submit(p.Role, r, func(ctx context.Context) (any, error) {
			adapters, err := a.Adapters.List()
			if err != nil {
				return nil, err
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if _, err = a.Engine.SaveScheduling(settings.Mode, strategy, adapters); err != nil {
				return nil, err
			}
			return map[string]string{"strategy": strategy}, nil
		})
	}, control.CLI, control.MCP)
}

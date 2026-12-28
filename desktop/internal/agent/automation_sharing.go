package agent

import (
	"context"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func (a *Agent) changeHotspot(ctx context.Context, p control.Peer, r control.Request) (any, error) {
	if r.AgentID != a.router.id {
		return nil, control.Failure("stale", "后台已更换，请重新查询热点状态")
	}
	var dry bool
	if err := params(r, &dry); err != nil {
		return nil, err
	}
	if op, ok, err := a.operations.Lookup(p.Role, r); ok {
		return projectOperation(p.Role, op), err
	}
	start := r.Method == "sharing.start"
	prefs, rev := a.Settings.ObserveWithRevisions()
	if start {
		s := a.State().Snapshot
		if !activeSample(s) || s.Mode != "tun" {
			return nil, control.Failure("conflict", "请先启动 TUN 聚合并确认状态")
		}
	}
	change, status, err := a.Engine.PrepareSharing(start)
	if err != nil {
		return nil, control.Failure("conflict", err.Error())
	}
	if dry {
		return control.HotspotPreview{Action: r.Method, Current: hotspotSummary(status), RequiresApproval: true}, nil
	}
	op, err := a.withApproval(ctx, p, change.Prompt(status), rev, prefs.Mode, r.Method, func(approved services.ApprovedPlan) (control.Operation, error) {
		return a.operations.Submit(p.Role, r, func(ctx context.Context) (any, error) {
			final, err := a.Engine.ApplySharing(ctx, change, approved)
			if err != nil {
				return nil, operationFailure(err)
			}
			return hotspotSummary(final), nil
		})
	})
	return projectOperation(p.Role, op), err
}

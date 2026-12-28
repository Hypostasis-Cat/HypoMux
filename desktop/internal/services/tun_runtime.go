package services

import (
	"context"
	"time"
)

// A launch prepares one complete TUN session. After commit the lifecycle
// mutex protects its diagnostics and cancellation. Saved preferences for a
// later launch must not change the active session's probing policy.
type tunRuntime struct {
	clash                    clashAPIConfig
	routes                   *tunRoutes
	traffic                  *tunTraffic
	endpoint                 string
	dns                      dnsResolveResult
	outbound                 string
	bypass, ipv4OnlyFallback bool

	notice, networkFingerprint string
	connectivity               string
	lastCheck                  time.Time
	cancelProbe                context.CancelFunc
}

func (t *tunRuntime) cancelObservers() {
	if t.traffic != nil {
		t.traffic.cancel()
		t.traffic = nil
	}
	if t.cancelProbe != nil {
		t.cancelProbe()
		t.cancelProbe = nil
	}
}

func (t *tunRuntime) setConnectivityOutcome(err error) string {
	t.notice = ""
	t.connectivity = "verified"
	if err != nil {
		t.connectivity = "unverified"
		t.notice = "提示：虚拟网卡已启动，但外部联网探测未通过。探测站点可能受限，请以实际访问为准；若无法联网，请手动停止并查看网络诊断。"
	}
	return t.notice
}

func (t *tunRuntime) connectivityState() string {
	if t.bypass {
		return "skipped"
	}
	if t.connectivity == "" {
		return "unknown"
	}
	return t.connectivity
}

type tunProbe struct {
	ctx                context.Context
	cancel             context.CancelFunc
	generation         uint64
	endpoint, outbound string
	dns                dnsResolveResult
}

func (s *EngineService) beginTUNProbe(parent context.Context, now time.Time) (tunProbe, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := &s.activeTUN
	if parent.Err() != nil || s.closing || s.transitionPhase != "" || !s.runtimeBindingEnabled ||
		s.runtimeBindingMode != "tun" || t.endpoint == "" || t.bypass || t.cancelProbe != nil || now.Sub(t.lastCheck) < 30*time.Second {
		return tunProbe{}, false
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	t.lastCheck, t.cancelProbe = now, cancel
	return tunProbe{ctx: ctx, cancel: cancel, generation: s.runtimeGeneration,
		endpoint: t.endpoint, dns: t.dns, outbound: t.outbound}, true
}

func (s *EngineService) finishTUNProbe(p tunProbe, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runtimeGeneration != p.generation || s.activeTUN.endpoint != p.endpoint {
		return false
	}
	s.activeTUN.cancelProbe = nil
	if s.closing || !s.runtimeBindingEnabled || s.transitionPhase != "" || p.ctx.Err() == context.Canceled {
		return false
	}
	// A failed external check is advisory. It must never stop user traffic.
	s.activeTUN.setConnectivityOutcome(err)
	return true
}

// Only the Agent scheduler calls CheckConnectivity. Snapshot readers never
// perform a probe or hold the lifecycle gate across the network request.
func (s *EngineService) CheckConnectivity(ctx context.Context) {
	p, ok := s.beginTUNProbe(ctx, time.Now())
	if !ok {
		return
	}
	defer p.cancel()
	s.recordTUNNetworkEnvironment(false, p.generation)
	if p.ctx.Err() != nil {
		s.finishTUNProbe(p, p.ctx.Err())
		return
	}
	report, err := probeTUNConnectivityThroughChannels(p.ctx, p.endpoint, p.dns, s.resolveConnectivityDNS)
	report, err = discountRejectedTUNDataPath(report, err, p.outbound)
	if !s.finishTUNProbe(p, err) || ctx.Err() != nil {
		return
	}
	if s.logs != nil && len(report.Checks) > 0 {
		s.logs.RecordEvent("tun_connectivity", "watchdog_check", map[string]any{
			"checks": report.Checks, "error": errorText(err),
		})
	}
}

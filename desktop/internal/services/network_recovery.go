package services

import (
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

// Protected by EngineService.mu. A lost connection with a clean rollback
// can restart normally. A partial rollback must remain retryable even when
// Core is offline or the UI reattaches to the Agent.
type networkRecovery struct {
	// Ownership and the optional startup retry are serialized by lifecycleGate.
	guard             proxyGuard
	retryProxyStartup func() (string, error)
	protectionNotice  string
	disconnected      string
	notice            string
	pending           string
}

func (r *networkRecovery) proxyNotice() string {
	if r.notice == "" {
		return ""
	}
	return "提示：" + r.notice
}

func markCleanupPending(snapshot *EngineSnapshot, detail string) {
	snapshot.Phase = "failed"
	snapshot.CleanupPending = true
	snapshot.Reason = "网络设置尚未恢复，请重试恢复网络。"
	if detail != "" {
		snapshot.Reason += " " + detail
	}
}

func cleanupSnapshot(settings config.Observation, hello engineclient.Hello, detail string) EngineSnapshot {
	snapshot := EngineSnapshot{
		Mode: settings.Mode, Weighted: settings.Weighted, Strategy: settings.Strategy,
		CoreConnected: hello.ProtocolVersion != 0, CoreVersion: hello.EngineVersion, CoreElevated: hello.Elevated,
		SampledAt: time.Now(),
	}
	markCleanupPending(&snapshot, detail)
	return snapshot
}

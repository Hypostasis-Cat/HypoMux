package services

import (
	"context"
	"errors"
	"time"
)

// A Core can exit while the UI is closed. Recover its owned resources even
// when no telemetry client is polling. Intentional rotations, stale transport
// notifications and automatic recovery attempts must not undo a new session.
func (s *EngineService) reconcileCoreLoss() {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return
	}
	defer s.releaseLifecycle()
	if s.client.Hello().ProtocolVersion != 0 {
		return
	}
	s.mu.Lock()
	if !s.runtimeBindingEnabled || s.closing || s.runtimeBindingRecovery != nil {
		s.mu.Unlock()
		return
	}
	s.beginTransitionLocked("stopping")
	s.mu.Unlock()
	defer s.clearTransition("stopping")
	s.cancelRuntimeBindingRefresh()
	// Never leave an owned system proxy pointing to a listener that is gone
	// while waiting for a hotspot worker to exit.
	proxyErr := s.restoreOwnedProxy()
	hotspotCtx, stop := context.WithTimeout(ctx, 30*time.Second)
	hotspotErr := s.stopHotspot(hotspotCtx)
	stop()
	reason := "聚合核心意外断开，已停止本次聚合。请重新启动。"
	cleanupErr := errors.Join(proxyErr, hotspotErr)
	if cleanupErr != nil {
		reason = "聚合核心意外断开，恢复网络设置未完成：" + cleanupErr.Error()
	}
	s.mu.Lock()
	if s.recovery.notice != "" {
		reason += " " + s.recovery.notice
	}
	s.recovery.disconnected = reason
	s.recovery.pending = errorText(cleanupErr)
	s.runtimeBindings = nil
	s.runtimePool = nil
	s.runtimeFixedCount = 0
	s.runtimeBindingMode = ""
	s.runtimeProxy = nil
	s.runtimeDomainIsolation = false
	s.runtimeBindingNotice = ""
	s.throughput.Reset()
	routes := s.clearTUNResourcesLocked()
	s.mu.Unlock()
	routes.close()
	if s.logs != nil {
		s.logs.RecordEvent("engine", "core_disconnected", map[string]any{"message": reason})
		s.logs.Finish("core_disconnected")
	}
}

package services

import (
	"context"
	"errors"
	"fmt"
)

func (s *EngineService) acquireLifecycle(ctx context.Context) error {
	select {
	case s.lifecycleGate <- struct{}{}:
		if ctx.Err() == nil {
			return nil
		}
		s.releaseLifecycle()
	case <-ctx.Done():
	}
	return fmt.Errorf("等待 Core 生命周期操作已取消或超时：%w", ctx.Err())
}

func (s *EngineService) releaseLifecycle() {
	<-s.lifecycleGate
}

func (s *EngineService) currentTransition() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	phase, _ := s.transitionLocked()
	return phase
}

func (s *EngineService) isCurrentGeneration(generation uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return generation == s.runtimeGeneration
}

// Invalidate telemetry and watchdog probes even if an automatic restart
// reuses the same ports and adapter identities.
func (s *EngineService) beginTransitionLocked(phase string) {
	s.activeTUN.cancelObservers()
	s.runtimeGeneration++
	s.runtimeSession = ""
	s.transitionPhase = phase
}

func (s *EngineService) clearTransition(expected string) {
	s.mu.Lock()
	if s.transitionPhase == expected {
		s.transitionPhase = ""
	}
	s.mu.Unlock()
}

// An exclusive network test needs a confirmed idle engine for its entire duration.
func (s *EngineService) acquireIdle(ctx context.Context) (func(), error) {
	if err := s.acquireLifecycle(ctx); err != nil {
		return nil, err
	}
	release := s.releaseLifecycle
	s.mu.Lock()
	closing := s.closing
	// A slow TUN inspection lends its gate to Stop. It does not make the
	// network available for an MTU, NAT, WFP or profile replacement job.
	active := s.runtimeBindingEnabled || s.runtimeBindingRecovery != nil || s.recovery.pending != "" ||
		s.transitionPhase != "" || s.preflightCancel != nil
	s.mu.Unlock()
	if closing {
		release()
		return nil, errors.New("HypoMux 正在退出")
	}
	if active {
		release()
		return nil, errors.New("请先停止聚合并完成网络恢复")
	}
	if s.client.Hello().ProtocolVersion != 0 {
		var status engineStatusResult
		if err := s.client.Request(ctx, "engine.status", nil, &status); err != nil {
			release()
			return nil, err
		}
		if status.CleanupPending || (status.Engine.State != "stopped" && status.Engine.State != "failed") {
			release()
			return nil, errors.New("请先停止聚合，再检测或修改网络")
		}
	}
	return release, nil
}

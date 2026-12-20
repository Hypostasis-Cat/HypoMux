package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

type requestCore func(context.Context, string, any, any) error

// coreLaunch represents exactly one launch on a private, single-owner Core.
// Never roll back a pre-existing session, including when status is unknown.
type coreLaunch struct {
	request      requestCore
	mode         string
	restoreProxy func() error
}

func (tx *coreLaunch) run(ctx context.Context, payload any, activate func(engineStartResult) error) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	var status engineStatusResult
	if err = tx.request(ctx, "engine.status", nil, &status); err != nil {
		return fmt.Errorf("读取聚合核心启动状态失败：%w", err)
	}
	switch status.Engine.State {
	case "stopped":
	case "failed":
		if err = tx.request(ctx, "engine.stop", nil, nil); err != nil {
			return fmt.Errorf("清理上次聚合状态失败：%w", err)
		}
	default:
		return fmt.Errorf("核心当前处于 %s 状态，请稍后再试", status.Engine.State)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	defer func() {
		if err == nil {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if cleanupErr := releaseNetwork(cleanupCtx, tx.request, tx.mode == "tun", tx.restoreProxy); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("启动失败后的网络回滚不完整：%w", cleanupErr))
		}
	}()
	var started engineStartResult
	if err = tx.request(ctx, "engine.start", payload, &started); err != nil {
		return fmt.Errorf("启动聚合核心失败：%w", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return activate(started)
}

// Release a claimed system proxy before removing its listener. A TUN cleanup
// failure cannot prevent a subsequent Core stop. Each request gets a bounded
// portion of the recovery budget and every actionable error is preserved.
func releaseNetwork(ctx context.Context, request requestCore, tun bool, restore func() error) error {
	var failures []error
	if restore != nil {
		if err := restore(); err != nil {
			failures = append(failures, fmt.Errorf("恢复系统代理失败：%w", err))
		}
	}
	if request != nil {
		attempt := func(method, label string, budget time.Duration) {
			step, cancel := context.WithTimeout(ctx, budget)
			defer cancel()
			err := request(step, method, nil, nil)
			var remote *engineclient.RemoteError
			if err != nil && !(errors.As(err, &remote) && remote.Code == "invalid_state") {
				failures = append(failures, fmt.Errorf("%s：%w", label, err))
			}
		}
		if tun {
			attempt("tun.deactivate", "停止虚拟网卡失败", 15*time.Second)
		}
		attempt("engine.stop", "停止聚合核心失败", 10*time.Second)
	}
	return errors.Join(failures...)
}

func (s *EngineService) restoreOwnedProxy() error {
	notice, err := restoreSystemProxyDetailed()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.proxyRecoveryError = errorText(err)
	if notice != "" {
		s.proxyRecoveryNotice = notice
	}
	return err
}

func (s *EngineService) resetTUNResources() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearTUNResourcesLocked()
}

func (s *EngineService) clearTUNResourcesLocked() {
	s.clashAPI = clashAPIConfig{}
	s.tunAggregationEndpoint = ""
	s.tunDNSBootstrap = dnsResolveResult{}
	s.tunDefaultOutbound = ""
	s.ipv4OnlyFallback = false
}

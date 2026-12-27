package services

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
)

type requestCore func(context.Context, string, any, any) error

// coreLaunch represents exactly one launch on a private, single-owner Core.
// Never roll back a pre-existing session, including when status is unknown.
type coreLaunch struct {
	cleanupErr   error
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
			tx.cleanupErr = err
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
			tx.cleanupErr = cleanupErr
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

// Validate the reply inside the launch transaction, before claiming Windows
// proxy settings, probing DNS or handing any address to the TUN process.
func (a *startAttempt) confirmListeners(started engineStartResult) error {
	if started.State.State != "running" {
		return errors.New("聚合核心未确认监听就绪")
	}
	endpoints := started.Endpoints
	if a.mode == "proxy" {
		http, socks := a.settings.HTTPPort, a.settings.SOCKSPort
		if started.Mode != "proxy" || len(endpoints.Channels) != 0 ||
			http <= 0 || http > 65535 || socks <= 0 || socks > 65535 || http == socks ||
			endpoints.HTTP != fmt.Sprintf("127.0.0.1:%d", http) || endpoints.SOCKS != fmt.Sprintf("127.0.0.1:%d", socks) {
			return errors.New("聚合核心返回的代理监听地址与启动配置不一致")
		}
		return nil
	}
	// Channel ports are assigned dynamically by Core. Their names, host
	// and one-to-one mapping must still match the compiled network plan.
	if a.mode != "tun" || started.Mode != "tun_tcp_pool" || endpoints.HTTP != "" || endpoints.SOCKS != "" ||
		len(endpoints.Channels) != len(a.network.Channels) || endpoints.Channels[networkplan.Aggregation] == "" {
		return errors.New("聚合核心返回的 TUN 通道与启动配置不一致")
	}
	seen := make(map[uint16]bool, len(a.network.Channels))
	for _, ch := range a.network.Channels {
		addr, err := netip.ParseAddrPort(endpoints.Channels[ch.Name])
		if err != nil || addr.Addr() != netip.AddrFrom4([4]byte{127, 0, 0, 1}) || addr.Port() == 0 || seen[addr.Port()] {
			return fmt.Errorf("聚合核心返回的 TUN 通道 %s 监听地址无效或端口重复", ch.Name)
		}
		seen[addr.Port()] = true
	}
	return nil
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
			if err != nil && !(method == "tun.deactivate" && errors.As(err, &remote) && remote.Code == "invalid_state") {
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

// Reap any private route workers after releasing the lifecycle state lock.
func (s *EngineService) clearTUNResourcesLocked() *tunRoutes {
	routes := s.activeTUN.routes
	if routes != nil {
		routes.cancel()
	}
	s.activeTUN.cancelObservers()
	s.activeTUN = tunRuntime{}
	return routes
}

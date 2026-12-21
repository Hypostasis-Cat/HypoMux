package control

import (
	"context"
	"errors"
	"strings"
	"time"

	engineRuntime "github.com/Hypostasis-Cat/HypoMux/engine/internal/runtime"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/tun"
)

type Activation struct {
	Status                tun.Status
	RecoveredStaleAdapter bool
	IPv4OnlyFallback      bool
}

func (c *Controller) ReadyForTun() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readyForTun()
}

func (c *Controller) readyForTun() bool {
	return c.Snapshot().State == engineRuntime.StateRunning && c.proxy != nil &&
		c.mode == "tun_tcp_pool" && !c.tunOwned && !c.exemption.owned()
}

// Activate accepts only executable paths already authorized by the host.
func (c *Controller) Activate(ctx context.Context, primary, fallback tun.Config, strictRoute bool) (Activation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.readyForTun() {
		return Activation{}, ErrInvalidState
	}
	if strictRoute {
		if err := c.exemption.install(c.adapters); err != nil {
			return Activation{}, err
		}
	}
	var result Activation
	status, err := c.activate(ctx, primary)
	if isStaleTunAdapterError(err) {
		status, err = c.retryActivation(ctx, primary, "stale TUN adapter")
		result.RecoveredStaleAdapter = err == nil
	}
	if fallback.ConfigPath != "" && isIPv6AddressSetupError(err) {
		status, err = c.retryActivation(ctx, fallback, "IPv4-only TUN")
		result.IPv4OnlyFallback = err == nil
	}
	if err != nil {
		cleanupErr := c.release()
		_, _ = c.runtime.Transition(engineRuntime.StateFailed, "TUN activation failed")
		return Activation{}, errors.Join(err, cleanupErr)
	}
	c.activeTunGeneration = status.Generation
	result.Status = status
	return result, nil
}

func (c *Controller) activate(ctx context.Context, cfg tun.Config) (tun.Status, error) {
	c.tunOwned = true
	return c.tun.Activate(ctx, cfg)
}

func (c *Controller) retryActivation(ctx context.Context, cfg tun.Config, label string) (tun.Status, error) {
	// A failed activation may have partially created a Wintun device.
	if err := c.stopTun(); err != nil {
		return tun.Status{}, errors.Join(errors.New(label+" retry cleanup failed"), err)
	}
	status, err := c.activate(ctx, cfg)
	if err != nil {
		return status, errors.Join(errors.New(label+" retry failed"), err)
	}
	return status, nil
}

func (c *Controller) stopTun() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := c.stopSidecar(ctx)
	return err
}

func (c *Controller) stopSidecar(ctx context.Context) (tun.Status, error) {
	status, err := c.tun.Stop(ctx)
	if err == nil {
		c.tunOwned = false
		c.activeTunGeneration = 0
	}
	return status, err
}

func (c *Controller) Deactivate(ctx context.Context) (tun.Status, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	before := c.tun.Status()
	status, err := c.stopSidecar(ctx)
	return status, before.State != tun.StateStopped, errors.Join(err, c.exemption.close())
}

func (c *Controller) unexpectedExit(status tun.Status) {
	c.mu.Lock()
	if status.Generation == 0 || status.Generation != c.activeTunGeneration {
		c.mu.Unlock()
		return
	}
	// The supervisor delivers this callback after its own cleanup attempt.
	// Retain ownership until Stop confirms completion, without recursively
	// calling the supervisor from its exit handler.
	c.activeTunGeneration = 0
	if err := c.releasePool(); err != nil {
		status.LastError = strings.TrimSpace(status.LastError + "\n" + err.Error())
	}
	_, _ = c.runtime.Transition(engineRuntime.StateFailed, "managed TUN sidecar exited unexpectedly")
	state := c.Snapshot()
	c.mu.Unlock()
	if c.events.TunExit != nil {
		c.events.TunExit(status, state)
	}
}

func isIPv6AddressSetupError(err error) bool {
	if err == nil {
		return false
	}
	value := strings.ToLower(err.Error())
	return strings.Contains(value, "set ipv6 address") ||
		(strings.Contains(value, "ipv6") && strings.Contains(value, "element not found"))
}

func isStaleTunAdapterError(err error) bool {
	if err == nil {
		return false
	}
	value := strings.ToLower(err.Error())
	return strings.Contains(value, "cannot create a file when that file already exists") ||
		(strings.Contains(value, "create adapter") &&
			strings.Contains(value, "open existing adapter") &&
			strings.Contains(value, "element not found")) ||
		strings.Contains(value, "stale hypomux-tun device still exists")
}

// Package control owns the resources of one Core client session. The protocol
// server supplies validated configuration and translates results to wire types.
package control

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/dns"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/proxy"
	engineRuntime "github.com/Hypostasis-Cat/HypoMux/engine/internal/runtime"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/tun"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/wfp"
)

var ErrInvalidState = errors.New("operation unavailable in the current engine state")

type TunController interface {
	Activate(context.Context, tun.Config) (tun.Status, error)
	Stop(context.Context) (tun.Status, error)
	Status() tun.Status
	SetHandlers(func(string), func(tun.Status))
}

type Events struct {
	TunLog         func(string)
	TunExit        func(tun.Status, engineRuntime.Snapshot)
	DNSFallback    func(dns.FallbackEvent)
	ConnectFailure func(string)
}

// Proxy exposes live queries and policy changes, never resource ownership.
type Proxy interface {
	Running() bool
	Snapshot(bool) proxy.TelemetrySnapshot
	ResolveDNS(context.Context, string, string, dns.RecordType, ...bool) (dns.Result, error)
	StartDNSDoHRelay(string, dns.Endpoint) (string, error)
	DNSStatus() (dns.Status, bool)
	ConfigureSteamCDN(*bool, bool, *proxy.SteamRegionHint) proxy.SteamCDNStatus
	UpdateDomainQuarantines(proxy.DomainQuarantineUpdate)
}

type Controller struct {
	mu                  sync.Mutex
	runtime             *engineRuntime.Runtime
	events              Events
	proxy               *proxy.Server
	tun                 TunController
	mode                string
	adapters            []wfp.Adapter
	exemption           exemptions
	tunOwned            bool
	activeTunGeneration uint64
}

func New(sidecar TunController, events Events) *Controller {
	if sidecar == nil {
		sidecar = tun.NewSupervisor()
	}
	c := &Controller{runtime: engineRuntime.New(time.Now), tun: sidecar, events: events}
	c.tun.SetHandlers(events.TunLog, c.unexpectedExit)
	return c
}

func (c *Controller) Snapshot() engineRuntime.Snapshot { return c.runtime.Snapshot() }
func (c *Controller) TunStatus() tun.Status            { return c.tun.Status() }

// Status captures the engine state and proxy details under the same lock.
type Status struct {
	CleanupPending bool
	Engine         engineRuntime.Snapshot
	Tun            tun.Status
	Mode           string
	Running        bool
	Endpoints      proxy.Endpoints
	Telemetry      proxy.TelemetrySnapshot
}

func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := Status{Engine: c.Snapshot(), Tun: c.TunStatus()}
	result.CleanupPending = result.Engine.State == engineRuntime.StateFailed && !c.idle()
	if c.proxy != nil {
		result.Mode = c.mode
		result.Running = c.proxy.Running()
		result.Endpoints = c.proxy.Endpoints()
		result.Telemetry = c.proxy.Snapshot(false)
	}
	return result
}

// A proxy instance belongs to a single run. DNS lookups must not keep the
// lifecycle lock held while the sidecar exit handler needs to cancel them.
func (c *Controller) Proxy() Proxy {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proxy == nil || !c.proxy.Running() {
		return nil
	}
	return c.proxy
}

func (c *Controller) Idle() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.idle()
}

func (c *Controller) idle() bool {
	state := c.Snapshot().State
	return (state == engineRuntime.StateStopped || state == engineRuntime.StateFailed) &&
		c.proxy == nil && !c.tunOwned && !c.exemption.owned()
}

// StartResult belongs to a single run. Capture it before releasing the
// lifecycle lock so a concurrent Stop cannot change an accepted reply.
type StartResult struct {
	State     engineRuntime.Snapshot
	StartedAt time.Time
	Endpoints proxy.Endpoints
}

func (c *Controller) Start(config proxy.Config) (StartResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.idle() {
		return StartResult{}, ErrInvalidState
	}
	mode := "proxy"
	if len(config.Channels) != 0 {
		mode = "tun_tcp_pool"
	}
	if _, err := c.runtime.Transition(engineRuntime.StateStarting, mode+" start requested"); err != nil {
		return StartResult{}, errors.Join(ErrInvalidState, err)
	}
	pool, err := proxy.New(config)
	if err == nil {
		pool.SetDNSFallbackHandler(c.events.DNSFallback)
		pool.SetConnectFailureHandler(c.events.ConnectFailure)
		var endpoints proxy.Endpoints
		endpoints, err = pool.Start()
		if err == nil {
			c.proxy = pool
			c.mode = mode
			c.adapters = mergeDNSBindings(nil, pool.InitialBindings())
			_, _ = c.runtime.Transition(engineRuntime.StateRunning, mode+" listeners ready")
			return StartResult{State: c.Snapshot(), StartedAt: pool.StartedAt(), Endpoints: endpoints}, nil
		}
	}
	_, _ = c.runtime.Transition(engineRuntime.StateFailed, "proxy start failed")
	return StartResult{}, err
}

// Stop is shared by explicit stops, shutdown and transport loss. Keep failed
// resources until a later Stop confirms their release. Successful operations
// are not repeated when another part of the transaction fails.
func (c *Controller) Stop() (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.Snapshot().State {
	case engineRuntime.StateStopped:
		return false, nil
	case engineRuntime.StateRunning, engineRuntime.StateDegraded:
		_, _ = c.runtime.Transition(engineRuntime.StateStopping, "proxy stop requested")
	case engineRuntime.StateFailed:
		// Retry pending work without publishing an intermediate stopped state.
	default:
		return false, ErrInvalidState
	}
	if err := c.release(); err != nil {
		_, _ = c.runtime.Transition(engineRuntime.StateFailed, "engine stop failed")
		return false, err
	}
	_, err := c.runtime.Transition(engineRuntime.StateStopped, "proxy stopped")
	return err == nil, err
}

func (c *Controller) release() error {
	var tunErr error
	if c.tunOwned {
		tunErr = c.stopTun()
	}
	return errors.Join(tunErr, c.releasePool())
}

func (c *Controller) releasePool() error {
	wfpErr := c.exemption.close()
	var proxyErr error
	if c.proxy != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		proxyErr = c.proxy.Stop(ctx)
		cancel()
		if proxyErr == nil {
			c.proxy = nil
			c.mode = ""
			c.adapters = nil
		}
	}
	return errors.Join(wfpErr, proxyErr)
}

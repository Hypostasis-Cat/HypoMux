package control

import (
	"errors"
	"fmt"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/proxy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/wfp"
)

var (
	ErrExemption         = errors.New("dynamic WFP DNS exemption unavailable")
	ErrInvalidScheduling = errors.New("invalid scheduling configuration")
)

func (c *Controller) UpdateScheduling(config proxy.SchedulingConfig) (proxy.SchedulingConfig, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proxy == nil || !c.proxy.Running() {
		return proxy.SchedulingConfig{}, ErrInvalidState
	}
	if config.Exhausted != nil {
		if err := c.proxy.NoteExhaustion(config); err != nil {
			return proxy.SchedulingConfig{}, fmt.Errorf("%w: %w", ErrInvalidScheduling, err)
		}
		return proxy.SchedulingConfig{}, nil
	}
	if config.Limits != nil {
		old, err := c.proxy.UpdateLimits(config)
		if err != nil {
			return proxy.SchedulingConfig{}, fmt.Errorf("%w: %w", ErrInvalidScheduling, err)
		}
		return old, nil
	}
	next, err := proxy.ValidateScheduling(config)
	if err != nil {
		return proxy.SchedulingConfig{}, fmt.Errorf("%w: %w", ErrInvalidScheduling, err)
	}
	// Retain old bindings for established flows and explicit NIC routes.
	bindings := mergeDNSBindings(c.adapters, next.Adapters)
	if c.exemption.active != nil && len(bindings) != len(c.adapters) {
		if err := c.exemption.install(bindings); err != nil {
			return proxy.SchedulingConfig{}, err
		}
	}
	previous, err := c.proxy.UpdateScheduling(next)
	if err == nil {
		c.adapters = bindings
	}
	return previous, err
}

// If retiring the previous exemption and rolling back its replacement both
// fail, both handles remain owned. Bound this to one pending rollback.
type exemptions struct {
	active   wfp.DNSExemption
	rollback wfp.DNSExemption
}

func (e *exemptions) owned() bool {
	return e.active != nil || e.rollback != nil
}

func (e *exemptions) install(bindings []wfp.Adapter) error {
	if err := closeExemption(&e.rollback); err != nil {
		return fmt.Errorf("%w: %w", ErrExemption, err)
	}
	candidate, err := wfp.OpenDNSExemption("", bindings)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrExemption, err)
	}
	return e.replace(candidate)
}

func (e *exemptions) replace(candidate wfp.DNSExemption) error {
	if err := closeExemption(&e.active); err != nil {
		e.rollback = candidate
		return fmt.Errorf("%w: %w", ErrExemption, errors.Join(err, closeExemption(&e.rollback)))
	}
	e.active = candidate
	return nil
}

func (e *exemptions) close() error {
	return errors.Join(closeExemption(&e.rollback), closeExemption(&e.active))
}

func closeExemption(handle *wfp.DNSExemption) error {
	if *handle == nil {
		return nil
	}
	if err := (*handle).Close(); err != nil {
		return err
	}
	*handle = nil
	return nil
}

// Keep startup and live scheduling identical for IPv6-only and dual-stack
// links. Neither the previous list nor the candidate may be mutated before
// the new DNS exemption and scheduler have both committed.
func mergeDNSBindings(active []wfp.Adapter, requested []proxy.Adapter) []wfp.Adapter {
	result := append([]wfp.Adapter(nil), active...)
	seen := make(map[wfp.Adapter]bool, len(active)+len(requested))
	for _, existing := range active {
		seen[existing] = true
	}
	for _, link := range requested {
		if link.SourceIPv6 != "" && link.IPv6IfIndex == 0 {
			link.IPv6IfIndex = link.IfIndex
		}
		if link.IfIndex <= 0 && link.IPv6IfIndex <= 0 {
			continue
		}
		binding := wfp.Adapter{Name: link.Name, SourceIP: link.SourceIP, IfIndex: uint32(link.IfIndex), SourceIPv6: link.SourceIPv6, IPv6IfIndex: uint32(link.IPv6IfIndex)}
		if !seen[binding] {
			result = append(result, binding)
			seen[binding] = true
		}
	}
	return result
}

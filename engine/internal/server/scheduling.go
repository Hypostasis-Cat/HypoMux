package server

import (
	"encoding/json"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/protocol"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/proxy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/wfp"
)

func (s *Server) updateScheduling(request protocol.Request) protocol.Response {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.proxy == nil || !s.proxy.Running() {
		return protocol.Failure(request.ID, "invalid_state", "engine must be running", nil)
	}
	var params proxy.SchedulingConfig
	if err := json.Unmarshal(request.Params, &params); err != nil {
		return protocol.Failure(request.ID, "invalid_params", err.Error(), nil)
	}
	next, err := proxy.ValidateScheduling(params)
	if err != nil {
		return protocol.Failure(request.ID, "invalid_params", err.Error(), nil)
	}
	// Retain old bindings for established flows and explicit NIC routes. Install
	// the union before publishing the new pool so newly added NIC DNS works too.
	bindings := mergeDNSBindings(s.adapters, next.Adapters)
	if s.dnsExemption != nil && len(bindings) != len(s.adapters) {
		exemption, openErr := wfp.OpenDNSExemption("", bindings)
		if openErr != nil {
			return protocol.Failure(request.ID, "wfp_unavailable", openErr.Error(), nil)
		}
		if closeErr := s.closeDNSExemption(); closeErr != nil {
			_ = exemption.Close()
			return protocol.Failure(request.ID, "wfp_unavailable", closeErr.Error(), nil)
		}
		s.dnsExemption = exemption
	}
	previous, err := s.proxy.UpdateScheduling(next)
	if err != nil {
		return protocol.Failure(request.ID, "update_failed", err.Error(), nil)
	}
	s.adapters = bindings
	return protocol.Result(request.ID, previous)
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

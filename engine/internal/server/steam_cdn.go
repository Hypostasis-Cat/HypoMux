package server

import (
	"encoding/json"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/protocol"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/proxy"
)

func (s *Server) configureSteamCDN(request protocol.Request) protocol.Response {
	var params struct {
		Enabled *bool                  `json:"enabled"`
		Reset   bool                   `json:"reset"`
		Region  *proxy.SteamRegionHint `json:"region"`
	}
	if err := json.Unmarshal(request.Params, &params); err != nil || params.Region != nil && (params.Enabled != nil || params.Reset || len(params.Region.Peers) > 32 || params.Region.StartedAt.IsZero()) {
		return protocol.Failure(request.ID, "invalid_params", "invalid Steam CDN settings", nil)
	}
	pool := s.core.Proxy()
	if pool == nil {
		return protocol.Result(request.ID, proxy.SteamCDNStatus{Entries: []proxy.SteamCDNEntry{}})
	}
	return protocol.Result(request.ID, pool.ConfigureSteamCDN(params.Enabled, params.Reset, params.Region))
}

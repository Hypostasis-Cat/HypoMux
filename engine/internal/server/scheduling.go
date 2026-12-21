package server

import (
	"encoding/json"
	"errors"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/protocol"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/proxy"
)

func (s *Server) updateScheduling(request protocol.Request) protocol.Response {
	var params proxy.SchedulingConfig
	if err := json.Unmarshal(request.Params, &params); err != nil {
		return protocol.Failure(request.ID, "invalid_params", err.Error(), nil)
	}
	previous, err := s.core.UpdateScheduling(params)
	switch {
	case errors.Is(err, control.ErrInvalidState):
		return protocol.Failure(request.ID, "invalid_state", "engine must be running", nil)
	case errors.Is(err, control.ErrInvalidScheduling):
		return protocol.Failure(request.ID, "invalid_params", err.Error(), nil)
	case errors.Is(err, control.ErrExemption):
		return protocol.Failure(request.ID, "wfp_unavailable", err.Error(), nil)
	case err != nil:
		return protocol.Failure(request.ID, "update_failed", err.Error(), nil)
	}
	return protocol.Result(request.ID, previous)
}

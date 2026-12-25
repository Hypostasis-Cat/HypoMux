package server

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/proxy"
)

func TestSteamCDNRuntimeToggleProtocol(t *testing.T) {
	s := New(strings.NewReader(""), io.Discard, Metadata{})
	response, _ := s.handle(context.Background(), []byte(`{"protocol":1,"id":"start","method":"engine.start","params":{"adapters":[{"name":"test","source_ip":"127.0.0.1"}]}}`))
	if response.Error != nil {
		t.Fatal(response.Error)
	}
	defer s.stopProxy("stop")
	for _, test := range []struct {
		value   string
		enabled bool
	}{{`{"enabled":true}`, true}, {`{"reset":true}`, true}, {`{"enabled":false}`, false}, {`{}`, false}} {
		response, _ := s.handle(context.Background(), []byte(`{"protocol":1,"id":"cdn","method":"steam_cdn.configure","params":`+test.value+`}`))
		if response.Error != nil {
			t.Fatal(response.Error)
		}
		status, ok := response.Result.(proxy.SteamCDNStatus)
		if !ok || status.Enabled != test.enabled {
			t.Fatal(response.Result)
		}
	}
	response, _ = s.handle(context.Background(), []byte(`{"protocol":1,"id":"cdn","method":"steam_cdn.configure","params":{"enabled":"yes"}}`))
	if response.Error == nil || response.Error.Code != "invalid_params" {
		t.Fatal(response)
	}
	status := s.core.Proxy().ConfigureSteamCDN(new(true), false, nil)
	hint := proxy.SteamRegionHint{StartedAt: status.StartedAt, Cell: 33, Target: 170}
	for _, invalid := range []bool{false, true} {
		params := map[string]any{"region": hint}
		if invalid {
			params["reset"] = true
		}
		wire, _ := json.Marshal(map[string]any{"protocol": 1, "method": "steam_cdn.configure", "id": "regional", "params": params})
		got, _ := s.handle(context.Background(), wire)
		if invalid {
			if got.Error == nil || got.Error.Code != "invalid_params" {
				t.Fatal(got)
			}
		} else if got.Error != nil || got.Result.(proxy.SteamCDNStatus).RegionTarget != 170 {
			t.Fatal(got)
		}
	}
}

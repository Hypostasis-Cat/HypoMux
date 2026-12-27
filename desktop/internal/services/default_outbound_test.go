package services

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestDefaultOutboundPreflight(t *testing.T) {
	s := testTunService(t, tunPlatformSnapshot{PrivilegeBrokerAvailable: true, WFPReady: true})
	if _, err := s.settings.UpdateFields(config.Settings{DefaultOutbound: "nic_wlan"}, []string{"default_outbound"}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := s.Preflight([]string{"ethernet"})
	if err != nil || snapshot.Ready || !hasTunIssue(snapshot, "default_outbound_unavailable") {
		t.Fatalf("missing default adapter was not blocked: %+v %v", snapshot, err)
	}
	if _, err := s.settings.UpdateFields(config.Settings{DefaultOutbound: "direct"}, []string{"default_outbound"}); err != nil {
		t.Fatal(err)
	}
	adapters, _ := s.listAdapters()
	if _, reused := s.consumeRecentPreflight(adapters[:1], nil); reused {
		t.Fatal("preflight with an old default exit was reused")
	}
	if snapshot, err := s.Preflight([]string{"ethernet"}); err != nil || !snapshot.Ready {
		t.Fatalf("direct default should pass preflight: %+v %v", snapshot, err)
	}
}

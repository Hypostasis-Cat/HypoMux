package services

import (
	"testing"
)

func TestTunPreflightUsesRememberedWFPCompatibilityMode(t *testing.T) {

	service := testTunService(t, tunPlatformSnapshot{
		PrivilegeBrokerAvailable: true,
		WFPReady:                 true,
	})
	if err := service.settings.RememberWFPCompatibilityFailure("BFE unavailable"); err != nil {
		t.Fatal(err)
	}
	probedWFP := true
	service.inspectPlatform = func(checkWFP bool) tunPlatformSnapshot {
		probedWFP = checkWFP
		return tunPlatformSnapshot{
			PrivilegeBrokerAvailable: true,
			WFPReady:                 true,
		}
	}
	snapshot, err := service.Preflight([]string{"ethernet"})
	if err != nil {
		t.Fatal(err)
	}
	if probedWFP {
		t.Fatal("remembered device failure repeated the WFP probe")
	}
	if snapshot.EffectiveStrictRoute || !hasTunIssue(snapshot, "wfp_compatibility") {
		t.Fatalf("remembered compatibility snapshot = %#v", snapshot)
	}
}

package services

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestProxySessionRemainsBoundToCommittedLaunch(t *testing.T) {
	s := &EngineService{}
	a := startAttempt{
		service: s, mode: "proxy", takeover: true,
		settings: config.Profile{Settings: config.Settings{HTTPPort: 8030, SOCKSPort: 8040, SystemProxyTakeover: true}},
	}
	snap, err := a.publish(t.Context())
	if err != nil || snap.ActiveProxy == nil || s.runtimeProxy == nil {
		t.Fatalf("proxy state was not published: %+v %v", snap, err)
	}
	a.settings.HTTPPort = 8031
	a.settings.SystemProxyTakeover = false
	want := ProxySession{HTTPPort: 8030, SOCKSPort: 8040, SystemProxyTakeover: true}
	if *snap.ActiveProxy != want || *s.runtimeProxy != want {
		t.Fatal("saved preferences changed active listeners")
	}
	snap.ActiveProxy.HTTPPort++
	if *s.runtimeProxy != want {
		t.Fatal("mutable snapshot shared with service")
	}
	a.mode, a.takeover = "tun", false
	tun, err := a.publish(t.Context())
	if err != nil || tun.ActiveProxy != nil || s.runtimeProxy != nil {
		t.Fatal("TUN inherited old proxy listeners")
	}
}

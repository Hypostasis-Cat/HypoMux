package services

import (
	"testing"
	"time"
)

func TestProxyConnectionsKeepOriginalFlowAndUnrelatedClients(t *testing.T) {
	h := &liveProxies{}
	h.current.Store(&proxyTable{routes: map[string]proxyRouteInfo{
		"slot": {id: "server", name: "Office", base: "aggregation"},
	}})
	now := time.Now()
	relay := connectionTelemetry{
		ID: 1, Protocol: "socks5-tcp", Channel: "aggregation", Client: "127.0.0.1:61001",
		Target: "192.168.1.5:1080", Adapter: "Ethernet", StartedAt: now, BytesUp: 900,
	}
	h.legs.Store(proxySocket{client: relay.Client}, "slot")
	other := relay
	other.ID, other.Client = 2, "127.0.0.1:61002"
	flow := clashConnection{
		ID: "original", Chains: []string{"unknown", "slot"}, Start: now.Add(-time.Second), Upload: 30, Download: 60,
		Metadata: clashConnectionMetadata{
			Network: "tcp", SourceIP: "10.1.0.1", SourcePort: "9300", Host: "App.Example.",
			DestinationIP: "192.0.2.1", DestinationPort: "443", ProcessPath: "C:/应用/App.EXE (DOMAIN\\username)",
		},
	}
	views := connectionViews([]connectionTelemetry{relay, other}, map[uint64]string{2: "other.exe"}, []clashConnection{flow}, h, nil)
	if len(views) != 2 || views[1].ID != other.ID || views[1].Process != "other.exe" || views[1].ProxyName != "" {
		t.Fatal("lost another client of the same endpoint or counted the relay twice", views)
	}
	got := views[0]
	if got.Process != "App.EXE" || got.ProxyName != "Office" || got.Outbound != "aggregation" || got.Adapter != "Ethernet" ||
		got.Client != "10.1.0.1:9300" || got.Target != "app.example:443" || got.RemoteIP != "192.0.2.1" ||
		got.BytesUp != 30 || got.BytesDown != 60 || got.ID < 1<<52 || got.ID >= 1<<53 {
		t.Fatal("wrong application flow", got)
	}
	other.Adapter = "Wi-Fi"
	h.legs.Store(proxySocket{client: other.Client}, "slot")
	views = connectionViews([]connectionTelemetry{relay, other}, nil, []clashConnection{flow}, h, map[string]string{"server": "Renamed"})
	if len(views) != 1 || views[0].Adapter != "" || views[0].ID != got.ID || views[0].ProxyName != "Renamed" {
		t.Fatal("ambiguous shared pool, stale name or unstable ID", views)
	}
	if views := connectionViews([]connectionTelemetry{relay}, nil, nil, h, nil); len(views) != 1 || views[0].ID != relay.ID {
		t.Fatal("lost Core telemetry when TUN metadata was unavailable", views)
	}
	flow.Chains = []string{"unknown"}
	if views := connectionViews(nil, nil, []clashConnection{flow}, h, nil); len(views) != 0 {
		t.Fatal("unrecognized outbound produced an extra row", views)
	}
}

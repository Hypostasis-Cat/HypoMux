package server

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/proxy"
)

func TestSchedulingRPCPreservesLifecycle(t *testing.T) {
	s := New(strings.NewReader(""), io.Discard, Metadata{Name: "test"})
	ctx := context.Background()
	request := []byte(`{"protocol":1,"id":"edit","method":"engine.scheduling","params":{"weighted":true,"adapters":[{"name":"b","source_ip":"127.0.0.2","weight":3}]}}`)
	response, _ := s.handle(ctx, request)
	if response.Error == nil {
		t.Fatal("update succeeded while stopped")
	}
	response, _ = s.handle(ctx, []byte(`{"protocol":1,"id":"start","method":"engine.start","params":{"adapters":[{"name":"a","source_ip":"127.0.0.1","weight":1}]}}`))
	if response.Error != nil {
		t.Fatal(response.Error)
	}
	defer s.stopProxy("stop")
	state := s.runtime.Snapshot()
	proxy := s.proxy
	response, _ = s.handle(ctx, request)
	if response.Error != nil {
		t.Fatal(response.Error)
	}
	if s.proxy != proxy || s.runtime.Snapshot() != state {
		t.Fatal("live update restarted the engine")
	}
	response, _ = s.handle(ctx, []byte(`{"protocol":1,"id":"invalid","method":"engine.scheduling","params":{"adapters":[]}}`))
	if response.Error == nil {
		t.Fatal("empty pool accepted")
	}
}

func TestColdAndLiveDNSBindingsUseBothInterfaceIndices(t *testing.T) {
	requested := []proxy.Adapter{
		{Name: "a", SourceIP: "192.0.2.3", IfIndex: 3, SourceIPv6: "2001:db8::3", IPv6IfIndex: 31},
		{Name: "b", SourceIPv6: "2001:db8::4", IPv6IfIndex: 41},
		{Name: "c", SourceIPv6: "2001:db8::5", IfIndex: 5},
	}
	cold := mergeDNSBindings(nil, requested[:1])
	live := mergeDNSBindings(cold, requested)
	if len(live) != 3 || live[0].IPv6IfIndex != 31 || live[0].IfIndex != 3 || live[1].SourceIPv6 != requested[1].SourceIPv6 || live[1].IPv6IfIndex != 41 || live[2].IPv6IfIndex != 5 {
		t.Fatalf("lost dual-stack binding: %+v", live)
	}
	live[0].Name = "other"
	if cold[0].Name != "a" {
		t.Fatal("candidate mutated committed state")
	}
}

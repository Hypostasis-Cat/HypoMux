package control

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/proxy"
)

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

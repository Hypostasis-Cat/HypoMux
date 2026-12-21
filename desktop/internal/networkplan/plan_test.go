package networkplan

import (
	"slices"
	"strings"
	"testing"
)

func TestLiveIdentitiesKeepReservedNamesUntilRestart(t *testing.T) {
	bound := []Link{{ID: "id-1", Name: "Ethernet"}, {ID: "id-2", Name: "USB"}}
	if err := ValidateLiveIdentities(bound, []Link{bound[1], {ID: "id-3", Name: "LAN"}}); err != nil {
		t.Fatal(err)
	}
	for _, links := range [][]Link{
		{{ID: "new", Name: "etherNet"}},
		{{ID: "id-1", Name: "LAN"}},
		{{ID: "id-1", Name: "ETHERNET"}},
		{{ID: "x", Name: "LAN"}, {ID: "y", Name: "lan"}},
		{{ID: "x", Name: "LAN"}, {ID: "X", Name: "WLAN"}},
		{{ID: "x"}},
	} {
		if err := ValidateLiveIdentities(bound, links); err == nil {
			t.Fatalf("accepted ambiguous links %+v", links)
		}
	}
}

func TestDedicatedExitSurvivesRemovalFromPool(t *testing.T) {
	links := []Link{
		{ID: "eth", Name: "Ethernet", Kind: "ethernet", Ready: true, Member: true},
		{ID: "wifi-1", Name: "WLAN", Kind: "wifi", Ready: true, Allowed: true},
		{ID: "vpn", Name: "Unused", Kind: "ethernet", Ready: true, Allowed: true},
	}
	refs := []Reference{{"nic_wifi-1", "DNS"}, {"nic_wifi-1", "game"}}
	plan, err := Compile(links, refs, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.Members, []string{"eth"}) || !slices.Equal(plan.Bindings, []string{"eth", "wifi-1"}) {
		t.Fatalf("wrong plan: %+v", plan)
	}
	channels := map[string][]string{}
	for _, channel := range plan.Channels {
		channels[channel.Name] = channel.Adapters
	}
	if !slices.Equal(channels[Aggregation], []string{"Ethernet"}) || !slices.Equal(channels[Wireless], []string{"WLAN"}) || !slices.Equal(channels["nic_wifi-1"], []string{"WLAN"}) {
		t.Fatalf("wrong channels: %v", channels)
	}
	links[1].Allowed = false
	if _, err = Compile(links, refs, true); err == nil || !strings.Contains(err.Error(), "DNS") || !strings.Contains(err.Error(), "game") {
		t.Fatalf("missing dependency: %v", err)
	}
	proxy, err := Compile(links, refs, false)
	if err != nil || len(proxy.Channels) != 0 || !slices.Equal(proxy.Bindings, []string{"eth"}) {
		t.Fatalf("proxy should not acquire TUN dependencies: %v %v", proxy, err)
	}
}

func TestNoPlaceholderOrIdentityFallback(t *testing.T) {
	active := Link{ID: "wired", Name: "Home", Kind: "ethernet", Ready: true, Member: true}
	absent := Link{ID: "wireless", Name: "Travel", Kind: "wifi", Allowed: true}
	plan, err := Compile([]Link{active, absent}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range plan.Channels {
		if ch.Name == Wireless || ch.Name == "nic_wireless" {
			t.Fatalf("phantom exit: %v", ch)
		}
	}
	if _, err := Compile([]Link{active, absent}, []Reference{{Wireless, "legacy rule"}}, true); err == nil {
		t.Fatal("borrowed wired exit")
	}
	if _, err := Compile([]Link{absent}, nil, true); err == nil {
		t.Fatal("empty pool")
	}
	for _, ambiguous := range []Link{{ID: "other", Name: "HOME", Ready: true, Member: true}, {ID: "WIRED", Name: "other", Ready: true, Member: true}} {
		if _, err := Compile([]Link{active, ambiguous}, nil, true); err == nil {
			t.Fatal("ambiguous identity")
		}
	}
}

func TestGroupReferenceBindsOnlyApprovedMembersOfItsMedium(t *testing.T) {
	links := []Link{
		{ID: "a", Name: "a", Kind: "ethernet", Ready: true, Member: true},
		{ID: "b", Name: "b", Kind: "wifi", Ready: true, Allowed: true},
		{ID: "c", Name: "c", Kind: "wifi", Ready: true},
	}
	result, err := Compile(links, []Reference{{Wireless, "subscription"}}, true)
	if err != nil || !slices.Equal(result.Bindings, []string{"a", "b"}) {
		t.Fatalf("%v %v", result, err)
	}
}

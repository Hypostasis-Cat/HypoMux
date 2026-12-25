package services

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestAutoDNSDefaultChannels(t *testing.T) {
	const wired = "{3b59a6c2-b4e7-4a7d-bd08-17e147820dd0}"
	const wifi = "{687f4da9-3f75-4bc4-9a4d-36b5f78bbe03}"
	links := []AdapterView{
		{ID: wired, Name: "Local LAN", Address: "192.0.2.10", Kind: "ethernet", Operational: true, Selected: true, Allowed: true, Metric: 5},
		{ID: wifi, Name: "Office WLAN", Address: "192.0.2.11", Kind: "wifi", Operational: true, Selected: true, Allowed: true, Metric: 25},
	}
	for _, tc := range []struct {
		name, global, cidr, outbound, system, mode, want string
	}{
		{"ipv4-wifi-group", "aggregation", "0.0.0.0/0", "nic_wifi", "Local LAN", "auto", wifi},
		{"ipv6-wired-group", "aggregation", "::/0", "nic_ethernet", "Office WLAN", "auto", wired},
		{"global-member", "nic_" + wifi, "", "", "Local LAN", "auto", wifi},
		{"global-group", "nic_wifi", "", "", "Local LAN", "auto", wifi},
		{"manual-before-global", "nic_" + wired, "0.0.0.0/0", "nic_" + wifi, "Local LAN", "auto", wifi},
		{"aggregation-before-global", "nic_" + wifi, "0.0.0.0/0", "aggregation", "Local LAN", "auto", wired},
		{"explicit-adapter", "nic_" + wifi, "0.0.0.0/0", "nic_wifi", "Office WLAN", "adapter", wired},
		{"explicit-system", "nic_" + wifi, "0.0.0.0/0", "nic_wifi", "Local LAN", "system", wired},
		{"specific-stays-local", "aggregation", "192.0.2.0/24", "nic_wifi", "Local LAN", "auto", wired},
		{"direct", "direct", "", "", "Local LAN", "auto", wired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := config.Defaults()
			settings.DefaultOutbound, settings.DNSEgressMode = tc.global, tc.mode
			if tc.mode == "adapter" {
				settings.DNSAdapterID = wired
			}
			if tc.cidr != "" {
				settings.RoutingRules = []routing.Rule{{MatchType: routing.MatchIP, Value: tc.cidr, Outbound: tc.outbound}}
			}
			plan, err := compileNetwork(settings, links, true, tc.system, nil)
			if err != nil {
				t.Fatal(err)
			}
			if plan.dns.Adapter.ID != tc.want || plan.bypass.Adapter.Name != tc.system {
				t.Fatalf("DNS=%s (%s), want %s, self bypass=%s", plan.dns.Adapter.Name, plan.dns.Source, tc.want, plan.bypass.Adapter.Name)
			}
		})
	}
}

func TestAutoDNSGroupUsesOtherMemberBeforeUnrelatedLink(t *testing.T) {
	settings, links := testLinkPlan()
	settings.DefaultOutbound = "aggregation"
	settings.RoutingRules = []routing.Rule{{MatchType: routing.MatchIP, Value: "0.0.0.0/0", Outbound: "nic_wifi"}}
	links[1].Selected = true
	links[1].Metric = 50
	links[2].Kind = "wifi"
	links[2].Selected = true
	links[2].Metric = 40
	plan, err := compileNetwork(settings, links, true, "Office", nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.dns.Adapter.ID != "{B}" {
		t.Fatal("wrong preferred group member", plan.dns)
	}
	var attempts []string
	_, _, err = prepareTUNDNSEgress(context.Background(), plan.dns, plan.bindings, func(_ context.Context, adapter AdapterView) (preparedTUNDNS, error) {
		attempts = append(attempts, adapter.ID)
		if adapter.ID == "{B}" {
			return preparedTUNDNS{}, errors.New("offline")
		}
		return preparedTUNDNS{}, nil
	}, nil)
	if err != nil || !slices.Equal(attempts, []string{"{B}", "{C}"}) {
		t.Fatalf("attempts=%v error=%v", attempts, err)
	}
}

//go:build windows

package services

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/app"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestRejectRoutingSaveAndBackup(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	service := app.NewRouting(settings, NewAdapterService(settings), testPublisher())
	rules := []routing.Rule{
		{MatchType: routing.MatchProcess, Value: "blocked.exe", Outbound: routing.OutboundReject},
		{MatchType: routing.MatchDomain, Value: "example.com", Outbound: routing.OutboundReject},
		{MatchType: routing.MatchIP, Value: "203.0.113.0/24", Outbound: routing.OutboundReject},
	}
	before, err := service.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := service.SaveOrderedChecked(rules, before.MatchOrder, before.Revision)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, outbound := range snapshot.Outbounds {
		found = found || outbound.ID == routing.OutboundReject
	}
	if !found {
		t.Fatal("reject missing from available choices")
	}
	data, err := json.Marshal(map[string]any{
		"format": routing.RoutingBackupFormat, "version": routing.RoutingBackupVersion,
		"rules": config.New().Get().RoutingRules,
	})
	if err != nil {
		t.Fatal(err)
	}
	restored, err := routing.ParseBackup(data)
	if err != nil || len(restored.Rules) != 3 {
		t.Fatalf("restore = %v, %v", restored, err)
	}
	for _, rule := range restored.Rules {
		if rule.Outbound != routing.OutboundReject {
			t.Fatalf("lost reject: %+v", rule)
		}
	}
}

func TestRejectRoutingOldManifestRequiresRestart(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	if _, err := testPublisher().WritePlan(nil, nil, []string{"aggregation", "direct"}, "auto", nil); err != nil {
		t.Fatal(err)
	}
	rules := []routing.Rule{{MatchType: routing.MatchProcess, Value: "app.exe", Outbound: routing.OutboundReject}}
	if err := refreshRules(rules, nil); err != nil {
		t.Fatal(err)
	}
	if restart, reason := testPublisher().RestartRequirement(rules, nil); !restart || reason != "outbound_changed" {
		t.Fatalf("old configuration must require restart: %v %s", restart, reason)
	}
}

func TestRejectRoutingPriorityAndHotReload(t *testing.T) {
	for _, policy := range []string{"auto", "off", "system"} {
		t.Run(policy, func(t *testing.T) {
			t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
			exe, path, _, err := writeSingBoxConfigWithOptions(
				map[string]string{"nic_ethernet": "127.0.0.1:19101", "nic_wifi": "127.0.0.1:19102", "aggregation": "127.0.0.1:19103"},
				AdapterView{}, dnsResolveResult{Transport: "udp", Server: "1.1.1.1"}, nil,
				compatibilityPlan{ProcessNames: []string{"proxy.exe"}}, true, tunConfigOptions{DNSPolicy: policy},
			)
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			rules := []routing.Rule{
				{MatchType: routing.MatchProcess, Value: "blocked.exe", Outbound: routing.OutboundReject},
				{MatchType: routing.MatchProcess, Value: "allowed.exe", Outbound: "direct"},
				{MatchType: routing.MatchDomain, Value: "example.com", Outbound: routing.OutboundReject},
				{MatchType: routing.MatchDomain, Value: "allowed.example.com", Outbound: "direct"},
				{MatchType: routing.MatchIP, Value: "203.0.113.0/24", Outbound: routing.OutboundReject, Priority: 10},
				{MatchType: routing.MatchIP, Value: "2001:db8::/32", Outbound: routing.OutboundReject, Priority: 10},
				{MatchType: routing.MatchIP, Value: "203.0.113.7/32", Outbound: "direct", Priority: 20},
			}
			if err := refreshRules(rules, nil); err != nil {
				t.Fatal(err)
			}
			checkSingBoxConfig(t, exe, path)
			// Domain additions can still require enabling FakeIP under DNS off;
			// adding the reserved reject action itself never requires a restart.
			if restart, reason := testPublisher().RestartRequirement(rules, nil); restart && reason != "enable_fakeip" {
				t.Fatalf("unexpected restart: %s", reason)
			}
			cases := []struct {
				flow priorityFlow
				want string
			}{
				{priorityFlow{process: "blocked.exe", ip: "192.0.2.1"}, routing.OutboundReject},
				{priorityFlow{domain: "sub.example.com", ip: "192.0.2.1"}, routing.OutboundReject},
				{priorityFlow{process: "allowed.exe", domain: "example.com", ip: "192.0.2.1"}, "direct"},
				{priorityFlow{domain: "allowed.example.com", ip: "192.0.2.1"}, "direct"},
				{priorityFlow{process: "proxy.exe", domain: "example.com", ip: "192.0.2.1"}, routing.OutboundReject},
				{priorityFlow{process: "proxy.exe", ip: "203.0.113.8"}, routing.OutboundReject},
				{priorityFlow{ip: "2001:db8::1"}, routing.OutboundReject},
				{priorityFlow{ip: "203.0.113.7"}, "direct"},
				{priorityFlow{ip: "192.0.2.1"}, "aggregation"},
			}
			for _, tc := range cases {
				if got := priorityRouteFor(t, path, tc.flow); got != tc.want {
					t.Errorf("%+v: got %s, want %s", tc.flow, got, tc.want)
				}
			}
			rules[0].Disabled = true
			if err := refreshRules(rules, nil); err != nil {
				t.Fatal(err)
			}
			if got := priorityRouteFor(t, path, cases[0].flow); got != "aggregation" {
				t.Fatalf("disabled reject: %s", got)
			}
			if err := refreshRules(nil, nil); err != nil {
				t.Fatal(err)
			}
			if got := priorityRouteFor(t, path, cases[4].flow); got != "system-direct" {
				t.Fatalf("removed reject: %s", got)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Fatal("hot reload rewrote main config")
			}
			checkSingBoxConfig(t, exe, path)
		})
	}
}

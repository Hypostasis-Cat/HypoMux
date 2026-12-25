package services

import (
	"reflect"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestLocalApplicationRoutesRespectFinalAction(t *testing.T) {
	policy := config.LocalPolicy{Apps: []config.LocalApp{{Process: "launcher.exe", Port: 443, Domain: "download.example", Download: 512}, {Process: "chat.exe"}}}
	for _, tc := range []struct {
		fallback      string
		only, invalid bool
		extra         int
	}{
		{"aggregation", false, false, 3}, {"aggregation", true, false, 3}, {"direct", true, false, 3}, {"direct", false, false, 0},
		{"reject", false, false, 0}, {"nic_LAN", false, false, 0}, {"reject", true, true, 0}, {"nic_LAN", true, true, 0},
	} {
		policy.OnlyApps = tc.only
		apps, _, err := localApplicationRoutes(policy, tc.fallback, 18080)
		if tc.invalid {
			if err == nil {
				t.Fatal("allowlist changed protected default", tc)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, set := range []any{[]string{"manual"}, []any{"subscription"}} {
			routes := []any{
				map[string]any{"rule_set": []string{"blocked"}, "action": "reject"},
				map[string]any{"rule_set": []string{"vpn"}, "outbound": "direct"},
				map[string]any{"rule_set": []string{"pinned"}, "outbound": "nic_LAN"},
				map[string]any{"rule_set": set, "outbound": "aggregation"},
				map[string]any{"outbound": "system-direct", "process_name": []string{"local.exe"}},
			}
			got := applyApplicationRoutes(routes, apps, tc.fallback, tc.only)
			if len(got) != len(routes)+1+tc.extra || !reflect.DeepEqual(got[:3], routes[:3]) || !reflect.DeepEqual(got[4:6], routes[3:]) {
				t.Fatalf("%+v actions reordered: %#v", tc, got)
			}
			want := map[string]any{"type": "logical", "mode": "and", "outbound": "app-0", "rules": []any{
				map[string]any{"rule_set": set},
				map[string]any{"process_name": []string{"launcher.exe"}, "domain": []string{"download.example"}, "port": []int{443}, "network": "tcp"},
			}}
			if !reflect.DeepEqual(got[3], want) || routes[3].(map[string]any)["outbound"] != "aggregation" || apps[0].(map[string]any)["outbound"] != "app-0" {
				t.Fatalf("matcher lost an operand or mutated shared plan: %+v", got[3])
			}
		}
	}
}

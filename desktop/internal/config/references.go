package config

import (
	"fmt"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func ExitReferences(settings Profile) []networkplan.Reference {
	var refs []networkplan.Reference
	add := func(target, label string) {
		if strings.HasPrefix(target, "nic_") {
			refs = append(refs, networkplan.Reference{Target: target, Label: label})
		}
	}
	add(routing.BaseOutbound(settings.DefaultOutbound), "全局默认规则")
	for i, r := range settings.RoutingRules {
		if !r.Disabled {
			add(routing.BaseOutbound(r.Outbound), fmt.Sprintf("第 %d 条分流规则", i+1))
		}
	}
	for i, set := range settings.RuleSets {
		if !set.Disabled {
			add(set.Outbound, fmt.Sprintf("第 %d 个规则集", i+1))
		}
	}
	if settings.DNSEgressMode == DNSEgressAdapter {
		add("nic_"+settings.DNSAdapterID, "指定 DNS 出口")
	}
	return refs
}

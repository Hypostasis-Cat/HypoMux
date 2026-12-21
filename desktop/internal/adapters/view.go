// Package adapters interprets interface facts from a single OS scan. It never
// enumerates devices or accesses the settings store, the UI or the Core.
package adapters

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
)

const (
	WeightMin     = 1
	WeightMax     = 100
	WeightDefault = 1
)

// View preserves stable identity, current bindings and current user intent.
type View struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Address        string   `json:"address"`
	PrefixLength   int      `json:"prefix_length"`
	SourceIPv6     string   `json:"source_ipv6,omitempty"`
	IfIndex        int      `json:"if_index"`
	IPv6IfIndex    int      `json:"ipv6_if_index,omitempty"`
	Gateway        string   `json:"gateway,omitempty"`
	IPv6Gateway    string   `json:"ipv6_gateway,omitempty"`
	IPv6Metric     int      `json:"ipv6_metric,omitempty"`
	IPv6AutoMetric bool     `json:"ipv6_automatic_metric,omitempty"`
	DNSServers     []string `json:"dns_servers"`
	Metric         int      `json:"metric"`
	AutoMetric     bool     `json:"automatic_metric"`
	Selected       bool     `json:"selected"`
	Allowed        bool     `json:"allowed"`
	Weight         int      `json:"weight"`
	Kind           string   `json:"kind"`
	Operational    bool     `json:"operational"`
	IsVirtual      bool     `json:"is_virtual,omitempty"`
}

// Preferences is a read-only projection of the profile. Applying or editing
// it never modifies the input inventory, slices or weight map.
type Preferences struct {
	Selected, Allowed []string
	Weights           map[string]int
}

func (v View) Usable() bool {
	return v.Operational && (v.Address != "" || v.SourceIPv6 != "")
}

func (v View) Clone() View {
	v.DNSServers = slices.Clone(v.DNSServers)
	return v
}

func Clone(inventory []View) []View {
	result := slices.Clone(inventory)
	for i := range result {
		result[i] = result[i].Clone()
	}
	return result
}

// Use the inventory that was actually validated for a transaction. A second
// OS scan after commit could fail or describe a different set of devices.
func (p Preferences) Apply(inventory []View) []View {
	result := Clone(inventory)
	selected := make(map[string]bool, len(p.Selected))
	allowed := make(map[string]bool, len(p.Allowed))
	for _, id := range p.Selected {
		selected[id] = true
	}
	for _, id := range p.Allowed {
		allowed[id] = true
	}
	for i := range result {
		a := &result[i]
		a.Selected = selected[a.ID]
		a.Allowed = a.Selected || allowed[a.ID]
		a.Weight = p.Weights[a.ID]
		if a.Weight < WeightMin || a.Weight > WeightMax {
			a.Weight = WeightDefault
		}
	}
	return result
}

// Validate every row, including unchecked rows, before changing live bindings.
func (p Preferences) Selection(adapters []View) ([]string, map[string]int, error) {
	// A disconnected device does not appear in the edit form. Preserve
	// its intent and weight until the user explicitly revokes its use.
	selected := make([]string, 0, len(adapters))
	weights := maps.Clone(p.Weights)
	if weights == nil {
		weights = make(map[string]int)
	}
	seen := make(map[string]bool, len(adapters))
	for _, adapter := range adapters {
		if strings.TrimSpace(adapter.ID) == "" || seen[adapter.ID] {
			return nil, nil, fmt.Errorf("网卡标识为空或重复，请刷新网卡列表")
		}
		if adapter.Weight < WeightMin || adapter.Weight > WeightMax {
			return nil, nil, fmt.Errorf("%s 的调度权重必须在 %d–%d 之间", adapter.Name, WeightMin, WeightMax)
		}
		seen[adapter.ID] = true
		weights[adapter.ID] = adapter.Weight
		if adapter.Selected {
			selected = append(selected, adapter.ID)
		}
	}
	for _, id := range p.Selected {
		if !seen[id] {
			selected = append(selected, id)
		}
	}
	return selected, weights, nil
}

// ValidateSources rejects multiple bindings for the same address, including
// equivalent IPv6 spellings and IPv4-mapped addresses.
func ValidateSources(adapters []View) error {
	seen := make(map[netip.Addr]View, len(adapters))
	for _, adapter := range adapters {
		for _, address := range []string{adapter.Address, adapter.SourceIPv6} {
			ip, err := netip.ParseAddr(strings.TrimSpace(address))
			if err != nil {
				continue
			}
			key := ip.Unmap()
			if previous, exists := seen[key]; exists {
				return fmt.Errorf("%s（接口 %d）与 %s（接口 %d）使用相同的源 IP %s，无法同时参与聚合。请先只选择其中一张网卡；若 Windows 显示的地址不同，请重新扫描网卡并导出支持日志", previous.Name, previous.IfIndex, adapter.Name, adapter.IfIndex, key)
			}
			seen[key] = adapter
		}
	}
	return nil
}

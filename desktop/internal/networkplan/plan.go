// Package networkplan compiles link permissions, pool membership and explicit
// dependencies into one deterministic plan. It has no access to the OS, Core,
// settings or UI. IDs name devices. Names are used only at the Core boundary.
package networkplan

import (
	"errors"
	"fmt"
	"strings"
)

type Link struct {
	ID, Name, Kind         string
	Ready, Member, Allowed bool
}

// Reference points to a device or a compatibility group. The label belongs
// to the caller (DNS, default, numbered rule or subscription).
type Reference struct {
	Target string
	Label  string
}

type Channel struct {
	Name     string   `json:"name"`
	Adapters []string `json:"adapter_names"`
}

type Plan struct {
	Members  []string
	Bindings []string
	Channels []Channel
}

const (
	Aggregation = "aggregation"
	Direct      = "direct"
	Wired       = "nic_ethernet"
	Wireless    = "nic_wifi"
)

// Targets enumerates only real destinations. Selection grants permission
// implicitly, so a legacy profile with no explicit allow-list still works.
func Targets(links []Link) map[string][]string {
	targets := make(map[string][]string)
	for _, link := range links {
		if !link.Ready || !(link.Member || link.Allowed) {
			continue
		}
		target := "nic_" + link.ID
		if target != Wired && target != Wireless {
			targets[target] = []string{link.ID}
		}
		switch link.Kind {
		case "wifi":
			targets[Wireless] = append(targets[Wireless], link.ID)
		case "ethernet":
			targets[Wired] = append(targets[Wired], link.ID)
		}
	}
	return targets
}

// Unavailable includes every reference needing attention, even if multiple
// unrelated rules reference the same device. It can also be used while idle.
func Unavailable(links []Link, refs []Reference) []Reference {
	targets := Targets(links)
	var missing []Reference
	for _, ref := range refs {
		if len(targets[ref.Target]) == 0 {
			missing = append(missing, ref)
		}
	}
	return missing
}

func DescribeMissing(missing []Reference) error {
	if len(missing) == 0 {
		return nil
	}
	var parts []string
	for _, ref := range missing {
		if len(parts) == 5 {
			parts = append(parts, fmt.Sprintf("另有 %d 项", len(missing)-5))
			break
		}
		parts = append(parts, fmt.Sprintf("%s → %s", ref.Label, ref.Target))
	}
	return fmt.Errorf("网卡出口未获允许或当前不可用：%s", strings.Join(parts, "，"))
}

// Core retains per-name counters and explicit channels for the whole session,
// even after a device leaves the pool. Never reassign an existing name to a
// different device or silently rename the device behind an active channel.
func ValidateLiveIdentities(bound, selected []Link) error {
	byID := make(map[string]string, len(bound))
	byName := make(map[string]string, len(bound))
	for _, link := range bound {
		byID[strings.ToLower(link.ID)] = link.Name
		byName[strings.ToLower(link.Name)] = link.ID
	}
	seen := make(map[string]bool, len(selected))
	seenIDs := make(map[string]bool, len(selected))
	for _, link := range selected {
		id, name := strings.ToLower(link.ID), strings.ToLower(link.Name)
		if id == "" || name == "" || seen[name] || seenIDs[id] {
			return fmt.Errorf("网卡身份不明确：%s", link.Name)
		}
		seen[name], seenIDs[id] = true, true
		oldName, knownID := byID[id]
		oldID, knownName := byName[name]
		if (knownID && oldName != link.Name) || (knownName && oldID != link.ID) {
			return fmt.Errorf("网卡 %s 的名称或设备标识已更换，请停止聚合并刷新网卡列表后再选择", link.Name)
		}
	}
	return nil
}

// Compile keeps authorized but unused links unbound. Only the aggregation
// channel can receive new pool flows. Explicit egress cannot join it merely
// because it is needed by a route, a subscription or a DNS resolver.
func Compile(links []Link, refs []Reference, tun bool) (Plan, error) {
	var plan Plan
	bound := make(map[string]bool)
	ids := make(map[string]bool)
	names := make(map[string]bool)
	var pool []string
	for _, link := range links {
		if !link.Ready || !(link.Member || link.Allowed) {
			continue
		}
		id, name := strings.ToLower(link.ID), strings.ToLower(link.Name)
		if id == "" || name == "" || ids[id] || names[name] {
			return Plan{}, fmt.Errorf("网卡身份不明确：%s", link.Name)
		}
		ids[id], names[name] = true, true
		if link.Member {
			plan.Members = append(plan.Members, link.ID)
			pool = append(pool, link.Name)
			bound[link.ID] = true
		}
	}
	if len(pool) == 0 {
		return Plan{}, errors.New("请至少选择一张活动网卡参与聚合")
	}
	if tun {
		if err := DescribeMissing(Unavailable(links, refs)); err != nil {
			return Plan{}, err
		}
		targets := Targets(links)
		for _, ref := range refs {
			for _, id := range targets[ref.Target] {
				bound[id] = true
			}
		}
	}
	var wired, wireless []string
	for _, link := range links {
		if !bound[link.ID] || !link.Ready || !(link.Member || link.Allowed) {
			continue
		}
		plan.Bindings = append(plan.Bindings, link.ID)
		if !tun {
			continue
		}
		switch link.Kind {
		case "wifi":
			wireless = append(wireless, link.Name)
		case "ethernet":
			wired = append(wired, link.Name)
		}
		target := "nic_" + link.ID
		if target != Wired && target != Wireless {
			plan.Channels = append(plan.Channels, Channel{Name: target, Adapters: []string{link.Name}})
		}
	}
	if tun {
		if len(wired) > 0 {
			plan.Channels = append(plan.Channels, Channel{Wired, wired})
		}
		if len(wireless) > 0 {
			plan.Channels = append(plan.Channels, Channel{Wireless, wireless})
		}
		plan.Channels = append(plan.Channels, Channel{Aggregation, pool}, Channel{Direct, []string{}})
	}
	return plan, nil
}

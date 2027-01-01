package adapters

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Logged with each automatic restart. Addresses are reduced to set/empty and
// DNS lists to counts so a support log never needs values to name the trigger.
type BindingChange struct {
	Adapter string `json:"adapter"`
	Field   string `json:"field"`
	Before  string `json:"before"`
	After   string `json:"after"`
}

// BindingDelta compares actual values in memory. Only the redacted Changes
// projection is suitable for diagnostics. Keep each field independent so that
// a rotating DNS list cannot hide a stable address replacement on the same NIC.
type BindingDelta struct{ edits []bindingEdit }
type bindingKey struct{ id, field, before, after string }
type bindingEdit struct {
	key    bindingKey
	change BindingChange
	urgent bool
}

func (d BindingDelta) Empty() bool { return len(d.edits) == 0 }

// Changes on another link must not delay a returning member whose binding
// still matches the current session.
func (d BindingDelta) Affects(id string) bool {
	return slices.ContainsFunc(d.edits, func(edit bindingEdit) bool { return edit.key.id == id })
}

func (d BindingDelta) Changes() []BindingChange {
	var changes []BindingChange
	for _, edit := range d.edits {
		changes = append(changes, edit.change)
	}
	return changes
}

// Split returns the transitions also present in other, and the rest.
// Both results retain the current inventory order and urgency.
func (d BindingDelta) Split(other BindingDelta) (matched, rest BindingDelta) {
	if d.Empty() || other.Empty() {
		return matched, d
	}
	keys := make(map[bindingKey]bool, len(other.edits))
	for _, edit := range other.edits {
		keys[edit.key] = true
	}
	for _, edit := range d.edits {
		if keys[edit.key] {
			matched.edits = append(matched.edits, edit)
		} else {
			rest.edits = append(rest.edits, edit)
		}
	}
	return matched, rest
}

// Losing every usable source on a changed link invalidates the Core binding
// immediately. When one family still works, confirm the change next scan.
func (d BindingDelta) NeedsConfirmation() bool {
	return !slices.ContainsFunc(d.edits, func(e bindingEdit) bool { return e.urgent })
}

func (d *BindingDelta) add(next View, change BindingChange, before, after string, urgent bool) {
	change.Adapter = next.Name
	d.edits = append(d.edits, bindingEdit{bindingKey{next.ID, change.Field, before, after}, change, urgent})
}

func BindingChanges(previous, available []View) ([]BindingChange, error) {
	delta, err := DiffBindings(previous, available)
	return delta.Changes(), err
}

func DiffBindings(previous, available []View) (BindingDelta, error) {
	current := make(map[string]View, len(available))
	for _, adapter := range available {
		current[adapter.ID] = adapter
	}
	var delta BindingDelta
	var missing error
	installed := make(map[string]bool, len(previous))
	for _, old := range previous {
		installed[old.ID] = true
		next, ok := current[old.ID]
		if !ok || !next.Usable() {
			// Disconnection alone must not interrupt the remaining working NICs.
			missing = fmt.Errorf("等待网卡 %s 恢复可用地址", old.Name)
			continue
		}
		delta.record(old, next)
	}
	// A restart may have omitted a disconnected NIC. Its persisted selection
	// still matters even if it returns with exactly the same address/index.
	for _, next := range available {
		if next.Selected && next.Usable() && !installed[next.ID] {
			target := strings.Join([]string{next.Name, next.Address, next.SourceIPv6, strconv.Itoa(next.IfIndex), strconv.Itoa(next.IPv6IfIndex)}, "\x00")
			delta.add(next, BindingChange{Field: "selection", Before: "absent", After: "usable"}, "", target, true)
		}
	}
	if delta.Empty() {
		return delta, missing
	}
	return delta, nil
}

func (d *BindingDelta) record(old, next View) {
	keeps4 := old.Address != "" && next.Address == old.Address && next.IfIndex == old.IfIndex
	keeps6 := old.SourceIPv6 != "" && next.SourceIPv6 == old.SourceIPv6 && next.IPv6IfIndex == old.IPv6IfIndex
	urgent := old.Name != next.Name || (!keeps4 && !keeps6)
	add := func(field, before, after string) {
		if before == after {
			return
		}
		change := BindingChange{Field: field, Before: before, After: after}
		if field == "ipv4" || field == "ipv6" {
			change.Before, change.After = bindingAddressState(before), bindingAddressState(after)
		}
		d.add(next, change, before, after, urgent)
	}
	add("name", old.Name, next.Name)
	add("ipv4", old.Address, next.Address)
	add("ipv6", old.SourceIPv6, next.SourceIPv6)
	add("if_index", strconv.Itoa(old.IfIndex), strconv.Itoa(next.IfIndex))
	add("ipv6_if_index", strconv.Itoa(old.IPv6IfIndex), strconv.Itoa(next.IPv6IfIndex))
	addDNS := func(field string, before, after []string) {
		if !dnsFamilyChanged(before, after) {
			return
		}
		change := BindingChange{Field: field, Before: strconv.Itoa(len(before)), After: strconv.Itoa(len(after))}
		d.add(next, change, strings.Join(before, "\x00"), strings.Join(after, "\x00"), urgent)
	}
	oldDNS4, oldDNS6 := dnsServersByFamily(old.DNSServers)
	nextDNS4, nextDNS6 := dnsServersByFamily(next.DNSServers)
	addDNS("dns_ipv4", oldDNS4, nextDNS4)
	addDNS("dns_ipv6", oldDNS6, nextDNS6)
}

func bindingAddressState(address string) string {
	if address == "" {
		return "empty"
	}
	return "set"
}

func dnsServersByFamily(servers []string) (ipv4, ipv6 []string) {
	for _, server := range servers {
		if ip, err := netip.ParseAddr(server); err == nil && ip.Unmap().Is4() {
			ipv4 = append(ipv4, server)
		} else {
			ipv6 = append(ipv6, server)
		}
	}
	return ipv4, ipv6
}

// Windows can report an empty per-family DNS list while the TUN is up and
// restore it once the TUN stops, even though the NIC's addresses never changed
// (phone hotspots advertising IPv6 DNS, #109). Restarting removes the TUN, so
// the next snapshot holds the list again and the restart repeats indefinitely.
// An empty list names no replacement server, so only a new list is a change.
func dnsFamilyChanged(before, after []string) bool {
	return len(after) > 0 && !slices.Equal(before, after)
}

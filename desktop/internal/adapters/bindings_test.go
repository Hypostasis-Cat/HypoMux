package adapters

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func runtimeBindingFixture() View {
	return View{ID: "wifi", Name: "WLAN", SourceIPv6: "2001:db8::1", IPv6IfIndex: 7,
		DNSServers: []string{"fe80::1%7"}, Operational: true, Selected: true, Weight: 1}
}

func runtimeBindingsChanged(previous, available []View) (bool, error) {
	changes, err := BindingChanges(previous, available)
	return len(changes) > 0, err
}

func TestRuntimeBindingDNSFamilyLossIsNotAChange(t *testing.T) {
	const v4, v4b, v6, v6b = "192.0.2.53", "192.0.2.54", "2001:db8::53", "2001:db8::54"
	for name, test := range map[string]struct {
		before, after []string
		want          []string
	}{
		"ipv6 list emptied while tun is up": {before: []string{v4, v6}, after: []string{v4}},
		"ipv4 list emptied":                 {before: []string{v4, v6}, after: []string{v6}},
		"both lists emptied":                {before: []string{v4, v6}, after: nil},
		"unchanged":                         {before: []string{v4, v6}, after: []string{v4, v6}},
		"ipv6 replaced":                     {before: []string{v6}, after: []string{v6b}, want: []string{"dns_ipv6"}},
		"ipv4 replaced":                     {before: []string{v4}, after: []string{v4b}, want: []string{"dns_ipv4"}},
		"ipv6 reordered":                    {before: []string{v6, v6b}, after: []string{v6b, v6}, want: []string{"dns_ipv6"}},
		"ipv6 gained":                       {before: []string{v4}, after: []string{v4, v6}, want: []string{"dns_ipv6"}},
		"ipv6 lost while ipv4 replaced":     {before: []string{v4, v6}, after: []string{v4b}, want: []string{"dns_ipv4"}},
		"zoned ipv6 is not ipv4":            {before: []string{"fe80::1%7"}, after: []string{v4}, want: []string{"dns_ipv4"}},
	} {
		t.Run(name, func(t *testing.T) {
			old, next := runtimeBindingFixture(), runtimeBindingFixture()
			old.DNSServers, next.DNSServers = test.before, test.after
			changes, err := BindingChanges([]View{old}, []View{next})
			if err != nil {
				t.Fatal(err)
			}
			var fields []string
			for _, change := range changes {
				fields = append(fields, change.Field)
			}
			if !reflect.DeepEqual(fields, test.want) {
				t.Fatal(fields, test.want)
			}
		})
	}
}

func TestRuntimeBindingChangesNameTheTriggerWithoutAddresses(t *testing.T) {
	old := runtimeBindingFixture()
	old.Address, old.IfIndex = "192.0.2.1", 6
	old.DNSServers = []string{"2001:db8::53"}
	next := old
	next.Address, next.SourceIPv6, next.IfIndex = "192.0.2.2", "", 8
	next.DNSServers = []string{"2001:db8::54", "2001:db8::55"}
	returning := View{ID: "eth", Name: "Ethernet", Address: "192.0.2.9", Operational: true, Selected: true}
	changes, err := BindingChanges([]View{old}, []View{next, returning})
	if err != nil {
		t.Fatal(err)
	}
	want := []BindingChange{
		{Adapter: "WLAN", Field: "ipv4", Before: "set", After: "set"},
		{Adapter: "WLAN", Field: "ipv6", Before: "set", After: "empty"},
		{Adapter: "WLAN", Field: "if_index", Before: "6", After: "8"},
		{Adapter: "WLAN", Field: "dns_ipv6", Before: "1", After: "2"},
		{Adapter: "Ethernet", Field: "selection", Before: "absent", After: "usable"},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Fatal(changes)
	}
}

func TestRuntimeBindingChangeIncludesBothFamiliesIndicesAndDNS(t *testing.T) {
	old := runtimeBindingFixture()
	old.Address, old.IfIndex = "192.0.2.1", 6
	for _, field := range []string{"ipv6", "ipv4", "index6", "index4", "dns", "lost_v4", "lost_v6"} {
		t.Run(field, func(t *testing.T) {
			next := old.Clone()
			switch field {
			case "ipv6":
				next.SourceIPv6 = "2001:db8::2"
			case "ipv4":
				next.Address = "192.0.2.2"
			case "index6":
				next.IPv6IfIndex++
			case "index4":
				next.IfIndex++
			case "dns":
				next.DNSServers[0] = "2001:db8::53"
			case "lost_v4":
				next.Address = ""
			case "lost_v6":
				next.SourceIPv6 = ""
			}
			changed, err := runtimeBindingsChanged([]View{old}, []View{next})
			if !changed || err != nil {
				t.Fatal(changed, err)
			}
		})
	}
	old.DNSServers = nil
	next := old
	next.Weight, next.IPv6Metric, next.Description = 5, 30, "renamed description"
	next.DNSServers = []string{}
	changed, err := runtimeBindingsChanged([]View{old}, []View{next, {ID: "other", SourceIPv6: "2001:db8::99"}})
	if changed || err != nil {
		t.Fatal("unrelated metadata or nil/empty DNS triggered recovery", changed, err)
	}
	if changed, err = runtimeBindingsChanged([]View{old}, nil); changed || err == nil {
		t.Fatal("missing NIC must wait for a usable binding", changed, err)
	}
	peer := old
	peer.ID, peer.Name = "peer", "peer"
	next.SourceIPv6 = "2001:db8::2"
	if changed, err = runtimeBindingsChanged([]View{peer, old}, []View{next}); !changed || err != nil {
		t.Fatal("missing peer blocked recovery of the still-selected usable NIC", changed, err)
	}
}

func TestRuntimeBindingReturningSelectionIgnoresUnselectedOrUnusableNICs(t *testing.T) {
	old := runtimeBindingFixture()
	for _, scenario := range []string{"selected", "unselected", "down", "no_address"} {
		t.Run(scenario, func(t *testing.T) {
			next := old
			next.ID, next.Name = "returning", "returning"
			switch scenario {
			case "unselected":
				next.Selected = false
			case "down":
				next.Operational = false
			case "no_address":
				next.SourceIPv6 = ""
			}
			changed, err := runtimeBindingsChanged([]View{old}, []View{old, next})
			if err != nil || changed != (scenario == "selected") {
				t.Fatal(changed, err)
			}
		})
	}
}

func TestBindingDeltaMatchesActualTargetsWithoutLoggingThem(t *testing.T) {
	old := runtimeBindingFixture()
	old.Address = "192.0.2.1"
	next := old.Clone()
	next.SourceIPv6 = "2001:db8::2"
	next.DNSServers = []string{"2001:db8::53"}
	diff := func(v View) BindingDelta {
		d, err := DiffBindings([]View{old}, []View{v})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	first := diff(next)
	next.DNSServers = []string{"2001:db8::54"}
	second := diff(next)
	matching, other := second.Split(first)
	if changes := matching.Changes(); len(changes) != 1 || changes[0].Field != "ipv6" {
		t.Fatal(changes)
	}
	if changes := other.Changes(); len(changes) != 1 || changes[0].Field != "dns_ipv6" {
		t.Fatal(changes)
	}
	for _, v := range []any{first, second, matching.Changes(), other.Changes()} {
		data, err := json.Marshal(v)
		if err != nil || strings.Contains(string(data), "2001:db8") || strings.Contains(string(data), "fe80:") {
			t.Fatal(string(data), err)
		}
	}
}

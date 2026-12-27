// Package mpcatalog projects only the non-secret, explicitly granted
// destinations of a local pairing plan. Core rechecks the complete plan,
// credentials and live bindings before opening any listener.
package mpcatalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

type plan struct {
	Version int    `json:"version"`
	Manager string `json:"managed_by,omitempty"`
	Nodes   []struct {
		ID       string         `json:"id"`
		Name     string         `json:"name,omitempty"`
		Endpoint netip.AddrPort `json:"endpoint"`
		Identity string         `json:"identity"`
		Peer     string         `json:"peer"`
	} `json:"nodes"`
	Adapters []struct {
		ID        string     `json:"id"`
		Index     int        `json:"if_index"`
		Source    netip.Addr `json:"source_ipv4"`
		Allow     []string   `json:"allow_nodes"`
		Transport string     `json:"transport,omitempty"`
	} `json:"adapters"`
	Exits []struct {
		BondingMode     string   `json:"bonding_mode,omitempty"`
		ServerSelection string   `json:"server_selection,omitempty"`
		FallbackIDs     []string `json:"fallback_ids,omitempty"`
		ID              string   `json:"id"`
		Node            string   `json:"node_id"`
		Adapters        []string `json:"adapter_ids"`
		Target          string   `json:"target"`
	} `json:"remote_exits"`
}

// Missing and malformed plans offer no choices. An enabled rule referring
// to a missing destination is always rejected during save and preflight.
func Targets(directory string, inventory []adapters.View) map[string]string {
	targets, _ := Snapshot(directory, inventory)
	return targets
}

// Snapshot ties the permission check to exactly the bytes opened by Core.
func Snapshot(directory string, inventory []adapters.View) (map[string]string, string) {
	targets, _, digest := SnapshotWithSlots(directory, inventory)
	return targets, digest
}

// SnapshotWithSlots returns a route-private mask derived from the same plan
// bytes and live inventory as the public list of available targets.
func SnapshotWithSlots(directory string, inventory []adapters.View) (targets, slots map[string]string, digest string) {
	p, digest := readPlan(directory)
	if p == nil {
		return nil, nil, ""
	}
	targets, slots = p.available(inventory)
	return targets, slots, digest
}

func ValidGatewayName(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) <= 40 && strings.TrimSpace(name) == name &&
		strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// Labels and grants must describe the same plan snapshot. Display names
// never enter routing rules, which retain the approved remote exit ID.
func Choices(directory string, inventory []adapters.View) (targets, labels map[string]string) {
	p, _ := readPlan(directory)
	if p == nil {
		return nil, nil
	}
	targets, _ = p.available(inventory)
	labels = make(map[string]string, len(targets))
	for _, e := range p.Exits {
		if _, ok := targets[e.ID]; !ok {
			continue
		}
		for _, n := range p.Nodes {
			if n.ID == e.Node && e.ID == "remote_"+n.ID && strings.HasPrefix(n.ID, "gw_") {
				label := n.Endpoint.String()
				if n.Name != "" {
					label = n.Name + " · " + label
				}
				labels[e.ID] = label
			}
		}
	}
	return targets, labels
}

func readPlan(directory string) (*plan, string) {
	dir := filepath.Join(directory, "multipath")
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, ""
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ""
	}
	defer root.Close()
	const maxSize = 64 << 10
	info, err := root.Lstat("plan.json")
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil, ""
	}
	f, err := root.Open("plan.json")
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(actual, info) {
		return nil, ""
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(raw) > maxSize {
		return nil, ""
	}
	fields, err := jsonobject.Fields(raw)
	if err != nil || (len(fields) != 4 && (len(fields) != 5 || fields["managed_by"] == nil)) || fields["version"] == nil {
		return nil, ""
	}
	for _, key := range []string{"nodes", "adapters", "remote_exits"} {
		var rows []json.RawMessage
		if json.Unmarshal(fields[key], &rows) != nil {
			return nil, ""
		}
		for _, row := range rows {
			if _, err := jsonobject.Fields(row); err != nil {
				return nil, ""
			}
		}
	}
	var p plan
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil || p.Version != 1 || len(p.Nodes) > 16 || len(p.Adapters) > 64 || len(p.Exits) > 64 ||
		(p.Manager != "gateway-v1" && (p.Manager != "" || len(p.Adapters) > 16)) {
		return nil, ""
	}
	digest := sha256.Sum256(raw)
	return &p, hex.EncodeToString(digest[:])
}

func (p plan) available(inventory []adapters.View) (map[string]string, map[string]string) {
	nodes := make(map[string]netip.AddrPort)
	for _, n := range p.Nodes {
		if n.ID == "" || !ValidGatewayName(n.Name) || nodes[n.ID].IsValid() || !n.Endpoint.Addr().Is4() || n.Endpoint.Port() == 0 || !filepath.IsLocal(n.Identity) || !filepath.IsLocal(n.Peer) {
			return nil, nil
		}
		nodes[n.ID] = n.Endpoint
	}
	// A pairing file grants remote use only. Never add an interface to
	// the ordinary aggregation pool or to the user's local NIC outbounds.
	type grant struct {
		index       int
		ip          netip.Addr
		nodes       []string
		split, live bool
	}
	grants := make(map[string]grant)
	for _, a := range p.Adapters {
		switch a.Transport {
		case "", "auto", "quic", "tcp", "split":
		default:
			return nil, nil
		}
		if _, exists := grants[a.ID]; exists || a.ID == "" || a.Index <= 0 || !a.Source.Is4() || !a.Source.IsGlobalUnicast() ||
			len(a.Allow) == 0 || p.Manager == "gateway-v1" && len(a.Allow) != 1 {
			return nil, nil
		}
		live := slices.ContainsFunc(inventory, func(v adapters.View) bool {
			return v.Operational && !v.IsVirtual && (v.Selected || v.Allowed) && v.IfIndex == a.Index && v.Address == a.Source.String()
		})
		grants[a.ID] = grant{a.Index, a.Source, a.Allow, a.Transport == "split", live}
	}
	seen := make(map[string]bool)
	out := make(map[string]string)
	direct := make(map[string]byte)
	for _, e := range p.Exits {
		if !routing.Remote(e.ID) || seen[e.ID] || !ValidOptions(e.Node, e.Target, e.BondingMode, e.ServerSelection, e.FallbackIDs) {
			return nil, nil
		}
		seen[e.ID] = true
		if e.Target == "" || len(e.Adapters) < 1 || len(e.Adapters) > 4 {
			continue
		}
		node := nodes[e.Node]
		if routing.DynamicTarget(e.Target) {
			if !ValidPublicEndpoint(node) {
				continue
			}
		} else {
			dst, err := netip.ParseAddrPort(e.Target)
			if err != nil || dst.String() != e.Target || !ValidGatewayTarget(node.Addr(), dst) {
				continue
			}
		}
		// A zero bit represents a legitimate but unavailable slot. A
		// malformed grant must never be treated as an offline adapter.
		var mask byte
		indices := make(map[int]bool)
		addresses := make(map[netip.Addr]bool)
		for i, name := range e.Adapters {
			g, ok := grants[name]
			if !ok || !slices.Contains(g.nodes, e.Node) || indices[g.index] || addresses[g.ip] || g.split && !routing.DynamicTarget(e.Target) {
				return nil, nil
			}
			indices[g.index], addresses[g.ip] = true, true
			if g.live {
				mask |= 1 << i
			}
		}
		if e.Target == routing.DualTarget && e.ID == "remote_"+e.Node && gatewayNode.MatchString(e.Node) {
			direct[e.Node] = mask
		}
		if mask == (1<<len(e.Adapters))-1 {
			out[e.ID] = e.Target
		}
	}
	// One hex digit per member in user order. Never inherit a fallback's
	// own group. A single unnamed wizard server has no manager marker.
	const digits = "0123456789abcdef"
	slots := make(map[string]string)
	for _, e := range p.Exits {
		primary, named := direct[e.Node]
		named = named && e.ID == "remote_"+e.Node
		if len(e.FallbackIDs) == 0 && !(named && e.BondingMode == "failover") {
			continue
		}
		if !named || len(e.FallbackIDs) > 0 && p.Manager != "gateway-v1" {
			return nil, nil
		}
		masks := []byte{digits[primary]}
		anyLive := primary != 0
		for _, id := range e.FallbackIDs {
			mask, ok := direct[id]
			if !ok {
				return nil, nil
			}
			masks = append(masks, digits[mask])
			anyLive = anyLive || mask != 0
		}
		if anyLive {
			out[e.ID], slots[e.ID] = routing.DualTarget, string(masks)
		}
	}
	return out, slots
}

var gatewayNode = regexp.MustCompile("^gw_[a-f0-9]{20}$")

func ValidOptions(node, target, mode, selection string, peers []string) bool {
	switch mode {
	case "", "auto":
	case "speed", "latency", "redundant", "failover":
		if target != routing.DualTarget {
			return false
		}
	default:
		return false
	}
	switch selection {
	case "", "fixed":
		return len(peers) == 0
	case "smart", "failover":
		if target != routing.DualTarget || len(peers) < 1 || len(peers) > 3 {
			return false
		}
		for i, id := range peers {
			if !gatewayNode.MatchString(id) || id == node || slices.Contains(peers[:i], id) {
				return false
			}
		}
		return true
	}
	return false
}

func ValidPublicEndpoint(node netip.AddrPort) bool {
	return public(node.Addr()) && node.Port() >= 1024
}

// ValidGatewayTarget applies the same public address policy to the setup
// wizard and the destinations offered by the routing editor.
func ValidGatewayTarget(node netip.Addr, dst netip.AddrPort) bool {
	return public(node) && public(dst.Addr()) && node != dst.Addr() &&
		(dst.Port() == 80 || dst.Port() == 443 || dst.Port() >= 1024)
}

// Match the fixed public service policy before offering an exit in the UI.
// The worker additionally rejects addresses assigned to this machine.
var special = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"), netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("224.0.0.0/3"),
}

func public(a netip.Addr) bool {
	if !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() || a.String() == "168.63.129.16" {
		return false
	}
	for _, prefix := range special {
		if prefix.Contains(a) {
			return false
		}
	}
	return true
}

func Referenced(rules []routing.Rule) bool {
	for _, r := range rules {
		if !r.Disabled && strings.HasPrefix(r.Outbound, "remote_") {
			return true
		}
	}
	return false
}

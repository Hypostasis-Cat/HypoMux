// Package mpcatalog projects only the non-secret, explicitly pinned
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
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

type plan struct {
	Version int `json:"version"`
	Nodes   []struct {
		ID       string         `json:"id"`
		Endpoint netip.AddrPort `json:"endpoint"`
		Identity string         `json:"identity"`
		Peer     string         `json:"peer"`
	} `json:"nodes"`
	Adapters []struct {
		ID     string     `json:"id"`
		Index  int        `json:"if_index"`
		Source netip.Addr `json:"source_ipv4"`
		Allow  []string   `json:"allow_nodes"`
	} `json:"adapters"`
	Exits []struct {
		ID       string   `json:"id"`
		Node     string   `json:"node_id"`
		Adapters []string `json:"adapter_ids"`
		Target   string   `json:"target"`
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
	if err != nil || len(fields) != 4 || fields["version"] == nil {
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
	if dec.Decode(&p) != nil || p.Version != 1 || len(p.Nodes) > 16 || len(p.Adapters) > 16 || len(p.Exits) > 64 {
		return nil, ""
	}
	digest := sha256.Sum256(raw)
	return p.available(inventory), hex.EncodeToString(digest[:])
}

func (p plan) available(inventory []adapters.View) map[string]string {
	nodes := make(map[string]netip.Addr)
	for _, n := range p.Nodes {
		if n.ID == "" || nodes[n.ID].IsValid() || !n.Endpoint.Addr().Is4() || n.Endpoint.Port() == 0 || !filepath.IsLocal(n.Identity) || !filepath.IsLocal(n.Peer) {
			return nil
		}
		nodes[n.ID] = n.Endpoint.Addr()
	}
	// A pairing file grants remote use only. Never add an interface to
	// the ordinary aggregation pool or to the user's local NIC outbounds.
	allowed := make(map[string]map[string]int)
	for _, a := range p.Adapters {
		if a.ID == "" || allowed[a.ID] != nil {
			return nil
		}
		allowed[a.ID] = make(map[string]int)
		for _, v := range inventory {
			if v.Operational && !v.IsVirtual && (v.Selected || v.Allowed) && v.IfIndex > 0 && v.IfIndex == a.Index && v.Address == a.Source.String() {
				for _, node := range a.Allow {
					allowed[a.ID][node] = a.Index
				}
			}
		}
	}
	seen := make(map[string]bool)
	out := make(map[string]string)
	for _, e := range p.Exits {
		if !routing.Remote(e.ID) || seen[e.ID] {
			return nil
		}
		seen[e.ID] = true
		if e.Target == "" {
			continue
		}
		dst, err := netip.ParseAddrPort(e.Target)
		node := nodes[e.Node]
		if err != nil || dst.String() != e.Target || !public(dst.Addr()) || !public(node) || node == dst.Addr() ||
			(dst.Port() != 80 && dst.Port() != 443 && dst.Port() < 1024) || len(e.Adapters) < 1 || len(e.Adapters) > 4 {
			continue
		}
		bound := make(map[int]bool)
		for _, name := range e.Adapters {
			bound[allowed[name][e.Node]] = true
		}
		if !bound[0] && len(bound) == len(e.Adapters) {
			out[e.ID] = e.Target
		}
	}
	return out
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

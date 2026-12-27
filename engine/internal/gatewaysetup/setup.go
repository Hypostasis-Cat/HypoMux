// Package gatewaysetup handles one private setup request. Only an explicit
// verify or save contacts the node. No operation starts a proxy or changes TUN.
package gatewaysetup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

type profile struct {
	Version     int    `json:"version"`
	Endpoint    string `json:"endpoint"`
	Target      string `json:"target"`
	Certificate string `json:"certificate"`
}

type adapter struct {
	Index     int        `json:"if_index"`
	Source    netip.Addr `json:"source_ipv4"`
	Transport string     `json:"transport"`
}

type request struct {
	BondingMode     string    `json:"bonding_mode,omitempty"`
	ServerSelection string    `json:"server_selection,omitempty"`
	FallbackIDs     []string  `json:"fallback_ids,omitempty"`
	Action          string    `json:"action"`
	PlanPath        string    `json:"plan_path"`
	Profile         *profile  `json:"profile,omitempty"`
	Adapters        []adapter `json:"adapters,omitempty"`
	Revision        string    `json:"revision,omitempty"`
	ServerID        string    `json:"server_id,omitempty"`
	Name            *string   `json:"name,omitempty"`
}

type server struct {
	BondingMode     string    `json:"bonding_mode,omitempty"`
	ServerSelection string    `json:"server_selection,omitempty"`
	FallbackIDs     []string  `json:"fallback_ids,omitempty"`
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Profile         profile   `json:"profile"`
	Adapters        []adapter `json:"adapters"`
	Exit            string    `json:"exit_id"`
	Error           string    `json:"error,omitempty"`
}

type pathResult struct {
	Index     int    `json:"if_index"`
	Transport string `json:"transport"`
	RTT       int64  `json:"rtt_ms"`
	Kbps      int64  `json:"kbps"`
	QUICReady bool   `json:"quic_ready,omitempty"`
}

type reply struct {
	State    string       `json:"state"`
	Error    string       `json:"error,omitempty"`
	Revision string       `json:"revision,omitempty"`
	Profile  *profile     `json:"profile,omitempty"`
	Exit     string       `json:"exit_id,omitempty"`
	Device   string       `json:"device,omitempty"`
	Adapters []adapter    `json:"adapters,omitempty"`
	Paths    []pathResult `json:"paths,omitempty"`
	Servers  []server     `json:"servers,omitempty"`
}

func fail(code string) reply { return reply{State: "error", Error: code} }

type probeFunc func(context.Context, carrier.Source, netip.AddrPort, *tls.Config, string, netip.AddrPort) (remoteclient.ProbeResult, error)

func Run(ctx context.Context, in io.Reader, out io.Writer) int {
	const limit = 16 << 10
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	var q request
	result := fail("invalid_request")
	if err == nil && len(data) <= limit && strictDecode(data, &q) &&
		(q.Action != "clear_fallbacks" || clearRequestKeys(data)) {
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		result = run(ctx, q, remoteclient.Probe)
	}
	if json.NewEncoder(out).Encode(result) != nil {
		return 1
	}
	return 0
}

// Even empty or null optional fields are not part of an offline reset.
// The Agent supplies plan_path in addition to the three desktop fields.
func clearRequestKeys(data []byte) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(data, &fields) == nil && len(fields) == 4 &&
		fields["action"] != nil && fields["plan_path"] != nil &&
		fields["server_id"] != nil && fields["revision"] != nil
}

func strictDecode(data []byte, v any) bool {
	if remoteclient.ValidateObject(data) != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil
}

func (p profile) addresses() (netip.AddrPort, netip.AddrPort, bool) {
	node, e := netip.ParseAddrPort(p.Endpoint)
	if p.Version == 2 || p.Version == 3 {
		marker, grant := netip.AddrPort{}, remoteclient.PublicGrant
		if p.Version == 3 {
			marker, grant = remoteclient.DualProbe(), remoteclient.DualGrant
		}
		return node, marker, p.Target == grant && e == nil &&
			node.String() == p.Endpoint && node.Port() >= 1024 && policy.PublicNode(node.Addr()) &&
			len(p.Certificate) <= 4096 && identity.ValidatePeer([]byte(p.Certificate), true) == nil
	}
	target, t := netip.ParseAddrPort(p.Target)
	return node, target, p.Version == 1 && e == nil && t == nil && node.String() == p.Endpoint && target.String() == p.Target &&
		node.Port() != 0 && len(p.Certificate) <= 4096 && policy.PublicTarget(node.Addr(), target) == nil &&
		identity.ValidatePeer([]byte(p.Certificate), true) == nil
}

// A new server identity or address cannot silently take over the ID used
// by a routing rule for the previous server.
func (p profile) id() string {
	scope := ""
	if p.Version == 2 || p.Version == 3 {
		scope = p.Target + "\x00"
	}
	sum := sha256.Sum256([]byte(scope + p.Endpoint + "\x00" + p.Certificate))
	return fmt.Sprintf("gw_%x", sum[:10])
}

func sources(adapters []adapter, node netip.AddrPort) []carrier.Source {
	var out []carrier.Source
	for _, a := range adapters {
		if a.Index <= 0 || (a.Transport != "auto" && a.Transport != "quic" && a.Transport != "tcp" && a.Transport != remoteclient.Split) {
			return nil
		}
		out = append(out, carrier.Source{Index: a.Index, IP: a.Source})
	}
	if carrier.Validate(out, node) != nil {
		return nil
	}
	return out
}

func run(ctx context.Context, q request, probe probeFunc) reply {
	if q.Action != "save" && (q.BondingMode != "" || q.ServerSelection != "" || q.FallbackIDs != nil) {
		return fail("invalid_request")
	}
	dir := filepath.Dir(q.PlanPath)
	if !filepath.IsAbs(q.PlanPath) || filepath.Base(q.PlanPath) != "plan.json" || filepath.Base(dir) != "multipath" ||
		filepath.Clean(q.PlanPath) != q.PlanPath || strings.HasPrefix(filepath.ToSlash(dir), "//") ||
		strings.Contains(dir[len(filepath.VolumeName(dir)):], ":") {
		return fail("invalid_request")
	}
	if q.Name != nil {
		name := strings.TrimSpace(*q.Name)
		if !remoteclient.ValidGatewayName(name) || (q.Action != "rename" && q.Action != "save") {
			return fail("invalid_request")
		}
		q.Name = &name
	}
	if q.ServerID != "" && (!serverID.MatchString(q.ServerID) ||
		(q.Action != "rename" && q.Action != "delete" && q.Action != "clear_fallbacks" && q.Action != "save")) {
		return fail("invalid_request")
	}
	switch q.Action {
	case "inspect":
		if q.Profile != nil || q.Revision != "" || len(q.Adapters) != 0 {
			return fail("invalid_request")
		}
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			return empty()
		}
		root, err := openDir(dir)
		if err != nil {
			return fail("plan")
		}
		defer root.Close()
		return inspect(root)
	case "rename", "delete", "clear_fallbacks":
		if q.Profile != nil || len(q.Adapters) != 0 || q.ServerID == "" || q.Revision == "" ||
			q.Revision == "empty" || q.Action == "rename" && q.Name == nil ||
			q.Action == "clear_fallbacks" && (q.Adapters != nil || !planRevision.MatchString(q.Revision)) {
			return fail("invalid_request")
		}
		root, err := openDir(dir)
		if err != nil {
			return fail("plan")
		}
		defer root.Close()
		current := inspect(root)
		if current.Revision != q.Revision {
			return fail("conflict")
		}
		i := serverIndex(current.Servers, q.ServerID)
		if i < 0 {
			return fail("conflict")
		}
		servers := current.Servers
		switch q.Action {
		case "rename":
			servers[i].Name = *q.Name
		case "clear_fallbacks":
			// Removing a grant needs no working link or current certificate.
			// Keep the original peer, interface order and bonding mode intact.
			if len(servers[i].FallbackIDs) == 0 {
				return fail("conflict")
			}
			servers[i].ServerSelection, servers[i].FallbackIDs = "fixed", nil
		case "delete":
			for _, other := range servers {
				if slices.Contains(other.FallbackIDs, q.ServerID) {
					return fail("in_use")
				}
			}
			servers = slices.Delete(servers, i, i+1)
		}
		return commit(ctx, root, q.Revision, servers, reply{State: "ok"})
	case "identity":
		if len(q.Adapters) != 0 || q.Revision != "" {
			return fail("invalid_request")
		}
	case "verify":
		if q.Revision != "" {
			return fail("invalid_request")
		}
	case "save":
		if q.Revision == "" {
			return fail("invalid_request")
		}
	default:
		return fail("invalid_request")
	}
	if q.Profile == nil {
		return fail("profile")
	}
	p := *q.Profile
	node, target, ok := p.addresses()
	if !ok {
		return fail("profile")
	}
	if q.Action == "identity" {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return fail("identity")
		}
	}
	root, err := openDir(dir)
	if err != nil {
		return fail("identity")
	}
	defer root.Close()
	if q.Action == "identity" {
		current := inspect(root)
		if current.State != "ok" {
			return fail("plan")
		}
		if serverIndex(current.Servers, p.id()) >= 0 {
			return fail("duplicate")
		}
		if len(current.Servers) >= maxServers {
			return fail("limit")
		}
		if !prepare(root, dir, p) {
			return fail("identity")
		}
	}
	pair, err := identity.LoadRoot(root, p.id(), peerName(p.id()), false)
	if err != nil || !samePeer(root, p) {
		return fail("identity")
	}
	if q.Action == "identity" {
		device, ok := readFile(root, filepath.Join(p.id(), identity.Certificate), 4096)
		if !ok || identity.ValidatePeer(device, false) != nil {
			return fail("identity")
		}
		return reply{State: "ok", Device: base64.StdEncoding.EncodeToString(device)}
	}
	paths := sources(q.Adapters, node)
	if p.Version == 1 {
		for _, a := range q.Adapters {
			if a.Transport == remoteclient.Split {
				return fail("adapters")
			}
		}
	}
	if len(paths) == 0 {
		return fail("adapters")
	}
	var servers []server
	if q.Action == "save" {
		var code string
		servers, code = upsert(inspect(root), q)
		if code != "" {
			return fail(code)
		}
	}

	result := reply{State: "ok", Paths: make([]pathResult, len(paths))}
	var group sync.WaitGroup
	for i, src := range paths {
		group.Go(func() {
			r := pathResult{Index: src.Index}
			v, err := probe(ctx, src, node, pair, q.Adapters[i].Transport, target)
			r.QUICReady = p.Version >= 2 && v.QUICReady
			if err == nil {
				r.Transport, r.RTT, r.Kbps = v.Transport, v.RTTMS, v.Kbps
			}
			result.Paths[i] = r
		})
	}
	group.Wait()
	usable := 0
	for _, r := range result.Paths {
		if r.Transport != "" {
			usable++
		}
	}
	// Partial verification is useful for diagnosis. Never silently save a
	// different set of interfaces from the user's explicit selection.
	if usable == 0 || (q.Action == "save" && usable != len(paths)) {
		result.State, result.Error = "error", "unreachable"
	} else if q.Action == "save" {
		result.Exit = "remote_" + p.id()
		return commit(ctx, root, q.Revision, servers, result)
	}
	return result
}

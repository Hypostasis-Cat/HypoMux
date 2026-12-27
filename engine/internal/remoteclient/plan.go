package remoteclient

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

const (
	PublicGrant    = "public"
	DualGrant      = "dual"
	GatewayManager = "gateway-v1"
	// Split keeps application TCP on TLS/TCP and UDP on QUIC datagrams.
	Split = "split"
)

func DynamicGrant(target string) bool {
	return target == PublicGrant || target == DualGrant
}

// These are deliberately independent of desktop configuration. A lab
// profile contains no private key, direct fallback, DNS name or routing
// rule. Each exit is a fixed node and an explicitly authorized NIC set.
type Plan struct {
	Version  int       `json:"version"`
	Manager  string    `json:"managed_by,omitempty"`
	Nodes    []Node    `json:"nodes"`
	Adapters []Adapter `json:"adapters"`
	Exits    []Binding `json:"remote_exits"`
}
type Node struct {
	ID       string         `json:"id"`
	Name     string         `json:"name,omitempty"`
	Endpoint netip.AddrPort `json:"endpoint"`
	Identity string         `json:"identity"`
	Peer     string         `json:"peer"`
}
type Adapter struct {
	ID        string     `json:"id"`
	Index     int        `json:"if_index"`
	Source    netip.Addr `json:"source_ipv4"`
	Nodes     []string   `json:"allow_nodes"`
	Transport string     `json:"transport,omitempty"`
}
type Binding struct {
	ServerSelection string   `json:"server_selection,omitempty"`
	FallbackIDs     []string `json:"fallback_ids,omitempty"`
	BondingMode     string   `json:"bonding_mode,omitempty"`
	ID              string   `json:"id"`
	Node            string   `json:"node_id"`
	Adapters        []string `json:"adapter_ids"`
	// Optional for explicit benchmarks and proxies. A managed TUN route
	// requires a specific destination or an explicit public grant.
	Target string `json:"target,omitempty"`
}

var identifier = regexp.MustCompile("^[a-z][a-z0-9_]{0,47}$")

func ValidBondingMode(mode string) bool {
	_, ok := wire.BondingCode(mode)
	return ok
}

func (p Plan) bondingMode(id string) string {
	for _, binding := range p.Exits {
		if binding.ID == id {
			return binding.BondingMode
		}
	}
	return ""
}

func ValidGatewayName(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) <= 40 && strings.TrimSpace(name) == name &&
		strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func (p Plan) resolve(id string) (Node, []carrier.Source, error) {
	managed := p.Manager == GatewayManager
	if p.Version != 1 || len(p.Nodes) == 0 || len(p.Nodes) > 16 || len(p.Adapters) == 0 ||
		(!managed && (p.Manager != "" || len(p.Adapters) > 16)) || len(p.Adapters) > 64 || len(p.Exits) == 0 || len(p.Exits) > 64 {
		return Node{}, nil, errors.New("invalid version or plan size")
	}
	nodes := make(map[string]Node)
	for _, n := range p.Nodes {
		if !identifier.MatchString(n.ID) || !ValidGatewayName(n.Name) || nodes[n.ID].ID != "" || n.Identity == "" || n.Peer == "" ||
			!n.Endpoint.Addr().Is4() || n.Endpoint.Port() == 0 {
			return Node{}, nil, errors.New("invalid or duplicate node")
		}
		nodes[n.ID] = n
	}
	adapters := make(map[string]Adapter)
	for _, a := range p.Adapters {
		if !identifier.MatchString(a.ID) || adapters[a.ID].ID != "" || !a.Source.Is4() || len(a.Nodes) == 0 || managed && len(a.Nodes) != 1 || (a.Transport != Split && !carrier.ValidTransport(a.Transport)) {
			return Node{}, nil, errors.New("invalid or duplicate adapter")
		}
		for i, nodeID := range a.Nodes {
			n, ok := nodes[nodeID]
			if !ok || slices.Contains(a.Nodes[:i], nodeID) {
				return Node{}, nil, errors.New("invalid node permission")
			}
			if err := carrier.Validate([]carrier.Source{{Index: a.Index, IP: a.Source}}, n.Endpoint); err != nil {
				return Node{}, nil, err
			}
		}
		for _, other := range adapters {
			// Managed rows grant one node only. Reusing a physical NIC for
			// another server must not change its address or transport here.
			if managed && a.Nodes[0] != other.Nodes[0] {
				continue
			}
			if !a.Source.IsLoopback() && (a.Index == other.Index || a.Source == other.Source) {
				return Node{}, nil, errors.New("a physical source cannot have multiple adapter IDs")
			}
		}
		adapters[a.ID] = a
	}
	var selected Node
	var paths []carrier.Source
	seen := make(map[string]bool)
	for _, e := range p.Exits {
		if !p.validGroup(e) {
			return Node{}, nil, errors.New("invalid gateway selection")
		}
		if !ValidBondingMode(e.BondingMode) {
			return Node{}, nil, errors.New("invalid bonding mode")
		}
		n, ok := nodes[e.Node]
		if !ok || seen[e.ID] || !identifier.MatchString(e.ID) || !strings.HasPrefix(e.ID, "remote_") || e.ID == "remote_" {
			return Node{}, nil, errors.New("unknown node or invalid remote exit ID")
		}
		if DynamicGrant(e.Target) {
			if !policy.PublicNode(n.Endpoint.Addr()) || n.Endpoint.Port() < 1024 {
				return Node{}, nil, errors.New("invalid public gateway")
			}
		} else if e.Target != "" {
			addr, err := netip.ParseAddrPort(e.Target)
			if err != nil || !addr.Addr().Is4() || addr.Port() == 0 || addr.String() != e.Target {
				return Node{}, nil, errors.New("invalid route target")
			}
		}
		seen[e.ID] = true
		var sources []carrier.Source
		for i, name := range e.Adapters {
			a, ok := adapters[name]
			if !ok || slices.Contains(e.Adapters[:i], name) || !slices.Contains(a.Nodes, e.Node) || (a.Transport == Split && !DynamicGrant(e.Target)) {
				return Node{}, nil, fmt.Errorf("%s: duplicate or unauthorized adapter", e.ID)
			}
			sources = append(sources, carrier.Source{Index: a.Index, IP: a.Source})
		}
		if err := carrier.Validate(sources, n.Endpoint); err != nil {
			return Node{}, nil, err
		}
		if e.ID == id {
			selected, paths = n, sources
		}
	}
	if selected.ID == "" {
		return Node{}, nil, errors.New("unknown remote exit")
	}
	return selected, paths, nil
}

// Only called after resolve. Keep path slots in the exit's order even if
// the global adapter table has a different order.
func (p Plan) transports(id string) []string {
	var result []string
	for _, binding := range p.Exits {
		if binding.ID == id {
			for _, name := range binding.Adapters {
				for _, a := range p.Adapters {
					if a.ID == name {
						result = append(result, a.Transport)
						break
					}
				}
			}
		}
	}
	return result
}

func (p Plan) grant(id string) string {
	for _, binding := range p.Exits {
		if binding.ID == id {
			return binding.Target
		}
	}
	return ""
}

// JSON objects must not silently override earlier allowlists or IDs.
// The second decode checks exact field types and rejects unknown fields.
func uniqueKeys(d *json.Decoder, depth int) error {
	if depth > 8 {
		return errors.New("invalid plan nesting")
	}
	v, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := v.(json.Delim)
	if !ok {
		return nil
	}
	keys := map[string]bool{}
	for d.More() {
		if delim == '{' {
			tok, err := d.Token()
			if err != nil {
				return err
			}
			k, ok := tok.(string)
			if !ok || k != strings.ToLower(k) || keys[k] {
				return errors.New("invalid or duplicate plan key")
			}
			keys[k] = true
		}
		if err := uniqueKeys(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

func parsePlan(r io.Reader) (Plan, error) {
	return parsePlanSnapshot(r, nil)
}

func parsePlanSnapshot(r io.Reader, expected *[sha256.Size]byte) (Plan, error) {
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return Plan{}, err
	}
	if len(data) > limit {
		return Plan{}, errors.New("lab plan exceeds 64 KiB")
	}
	// A managed route must use exactly the bytes the desktop approved
	// against its adapter inventory. Never reopen the file for decoding.
	if expected != nil && sha256.Sum256(data) != *expected {
		return Plan{}, errors.New("pairing plan changed")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if err = uniqueKeys(d, 0); err != nil {
		return Plan{}, err
	}
	if _, err = d.Token(); err != io.EOF {
		return Plan{}, errors.New("trailing plan data")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var p Plan
	if err = d.Decode(&p); err != nil {
		return Plan{}, err
	}
	return p, nil
}

// LoadExit opens only the selected identity. Merely listing a node in a
// profile must not probe it or require access to its private key.
func LoadExit(path, id string, service netip.AddrPort) (Exit, error) {
	if !service.IsValid() {
		return Exit{}, policy.ErrTarget
	}
	f, err := os.Open(path)
	if err != nil {
		return Exit{}, err
	}
	defer f.Close()
	p, err := parsePlan(f)
	if err != nil {
		return Exit{}, err
	}
	n, sources, err := p.resolve(id)
	if err != nil {
		return Exit{}, err
	}
	abs := func(s string) string {
		if filepath.IsAbs(s) {
			return s
		}
		return filepath.Join(filepath.Dir(path), s)
	}
	paired, err := identity.Load(abs(n.Identity), abs(n.Peer), false)
	if err != nil {
		return Exit{}, err
	}
	grant := p.grant(id)
	exit := Exit{Node: n.Endpoint, Identity: paired, Public: DynamicGrant(grant), DualStack: grant == DualGrant, Service: service, Sources: sources, Transports: p.transports(id), choices: new(pathChoices)}
	exit.Options.BondingMode = p.bondingMode(id)
	return exit, exit.Validate()
}

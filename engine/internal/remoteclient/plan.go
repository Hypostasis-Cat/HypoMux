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

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
)

// These are deliberately independent of desktop configuration. A lab
// profile contains no private key, direct fallback, DNS name or routing
// rule. Each exit is a fixed node and an explicitly authorized NIC set.
type Plan struct {
	Version  int       `json:"version"`
	Nodes    []Node    `json:"nodes"`
	Adapters []Adapter `json:"adapters"`
	Exits    []Binding `json:"remote_exits"`
}
type Node struct {
	ID       string         `json:"id"`
	Endpoint netip.AddrPort `json:"endpoint"`
	Identity string         `json:"identity"`
	Peer     string         `json:"peer"`
}
type Adapter struct {
	ID     string     `json:"id"`
	Index  int        `json:"if_index"`
	Source netip.Addr `json:"source_ipv4"`
	Nodes  []string   `json:"allow_nodes"`
}
type Binding struct {
	ID       string   `json:"id"`
	Node     string   `json:"node_id"`
	Adapters []string `json:"adapter_ids"`
	// Optional for explicit benchmarks and proxies. A managed TUN route
	// must have its exact destination authorized by this binding.
	Target string `json:"target,omitempty"`
}

var identifier = regexp.MustCompile("^[a-z][a-z0-9_]{0,47}$")

func (p Plan) resolve(id string) (Node, []carrier.Source, error) {
	if p.Version != 1 || len(p.Nodes) == 0 || len(p.Nodes) > 16 || len(p.Adapters) == 0 ||
		len(p.Adapters) > 16 || len(p.Exits) == 0 || len(p.Exits) > 64 {
		return Node{}, nil, errors.New("invalid version or plan size")
	}
	nodes := make(map[string]Node)
	for _, n := range p.Nodes {
		if !identifier.MatchString(n.ID) || nodes[n.ID].ID != "" || n.Identity == "" || n.Peer == "" ||
			!n.Endpoint.Addr().Is4() || n.Endpoint.Port() == 0 {
			return Node{}, nil, errors.New("invalid or duplicate node")
		}
		nodes[n.ID] = n
	}
	adapters := make(map[string]Adapter)
	for _, a := range p.Adapters {
		if !identifier.MatchString(a.ID) || adapters[a.ID].ID != "" || !a.Source.Is4() || len(a.Nodes) == 0 {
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
		n, ok := nodes[e.Node]
		if !ok || seen[e.ID] || !identifier.MatchString(e.ID) || !strings.HasPrefix(e.ID, "remote_") || e.ID == "remote_" {
			return Node{}, nil, errors.New("unknown node or invalid remote exit ID")
		}
		if e.Target != "" {
			addr, err := netip.ParseAddrPort(e.Target)
			if err != nil || !addr.Addr().Is4() || addr.Port() == 0 || addr.String() != e.Target {
				return Node{}, nil, errors.New("invalid route target")
			}
		}
		seen[e.ID] = true
		var sources []carrier.Source
		for i, name := range e.Adapters {
			a, ok := adapters[name]
			if !ok || slices.Contains(e.Adapters[:i], name) || !slices.Contains(a.Nodes, e.Node) {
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
	exit := Exit{Node: n.Endpoint, Identity: paired, Service: service, Sources: sources}
	return exit, exit.Validate()
}

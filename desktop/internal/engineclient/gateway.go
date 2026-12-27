package engineclient

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/netip"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/mpcatalog"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// A server selector can only address an existing managed record. Paths,
// exit IDs and credentials are never supplied by the WebView.
type GatewayRequest struct {
	BondingMode     string           `json:"bonding_mode,omitempty"`
	ServerSelection string           `json:"server_selection,omitempty"`
	FallbackIDs     []string         `json:"fallback_ids,omitempty"`
	Action          string           `json:"action"`
	Profile         *GatewayProfile  `json:"profile,omitempty"`
	Adapters        []GatewayAdapter `json:"adapters,omitempty"`
	Revision        string           `json:"revision,omitempty"`
	ServerID        string           `json:"server_id,omitempty"`
	Name            *string          `json:"name,omitempty"`
}

type GatewayServer struct {
	BondingMode     string           `json:"bonding_mode,omitempty"`
	ServerSelection string           `json:"server_selection,omitempty"`
	FallbackIDs     []string         `json:"fallback_ids,omitempty"`
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Profile         GatewayProfile   `json:"profile"`
	ExitID          string           `json:"exit_id"`
	Adapters        []GatewayAdapter `json:"adapters"`
	Error           string           `json:"error,omitempty"`
}

type GatewayProfile struct {
	Version     int    `json:"version"`
	Endpoint    string `json:"endpoint"`
	Target      string `json:"target"`
	Certificate string `json:"certificate"`
}

type GatewayAdapter struct {
	IfIndex   int    `json:"if_index"`
	Source    string `json:"source_ipv4"`
	Transport string `json:"transport"`
}

type GatewayPath struct {
	IfIndex   int    `json:"if_index"`
	Transport string `json:"transport"`
	QUICReady bool   `json:"quic_ready,omitempty"`
	RTTMS     int64  `json:"rtt_ms"`
	Kbps      int64  `json:"kbps"`
}

type GatewayReply struct {
	State    string           `json:"state"`
	Error    string           `json:"error,omitempty"`
	Revision string           `json:"revision,omitempty"`
	Profile  *GatewayProfile  `json:"profile,omitempty"`
	Device   string           `json:"device,omitempty"`
	ExitID   string           `json:"exit_id,omitempty"`
	Adapters []GatewayAdapter `json:"adapters,omitempty"`
	Paths    []GatewayPath    `json:"paths,omitempty"`
	Servers  []GatewayServer  `json:"servers,omitempty"`
}

const (
	gatewayRequestLimit = 16 << 10
	gatewayLimit        = 128 << 10 // sixteen bounded public profiles and adapter lists
)

var (
	gatewayRevision = regexp.MustCompile("^[0-9a-f]{64}$")
	gatewayID       = regexp.MustCompile("^remote_gw_[0-9a-f]{20}$")
	gatewayServerID = regexp.MustCompile("^gw_[0-9a-f]{20}$")
)

// Reject additional PEM blocks, skipped preambles and private material.
// Certificate purpose, expiry and matching keys are verified by Core.
func publicCertificate(b []byte) bool {
	b = bytes.ReplaceAll(bytes.TrimSpace(b), []byte("\r\n"), []byte("\n"))
	block, rest := pem.Decode(b)
	if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 || len(rest) != 0 ||
		!bytes.Equal(b, bytes.TrimSpace(pem.EncodeToMemory(block))) {
		return false
	}
	_, err := x509.ParseCertificate(block.Bytes)
	return err == nil
}

func (p *GatewayProfile) public() bool {
	return p != nil && (p.Version == 2 && p.Target == routing.PublicTarget || p.Version == 3 && p.Target == routing.DualTarget)
}

func (p *GatewayProfile) valid() bool {
	if p == nil || len(p.Certificate) > 4096 {
		return false
	}
	node, err := netip.ParseAddrPort(p.Endpoint)
	if err != nil || node.Port() == 0 || node.String() != p.Endpoint {
		return false
	}
	if p.public() {
		return mpcatalog.ValidPublicEndpoint(node) && publicCertificate([]byte(p.Certificate))
	}
	target, err := netip.ParseAddrPort(p.Target)
	return p.Version == 1 && err == nil && target.String() == p.Target && mpcatalog.ValidGatewayTarget(node.Addr(), target) &&
		publicCertificate([]byte(p.Certificate))
}

func validGatewayAdapters(adapters []GatewayAdapter, profile *GatewayProfile) bool {
	if len(adapters) < 1 || len(adapters) > 4 {
		return false
	}
	for i, a := range adapters {
		addr, err := netip.ParseAddr(a.Source)
		if a.IfIndex <= 0 || err != nil || !addr.Is4() || !addr.IsGlobalUnicast() ||
			(a.Transport != "auto" && a.Transport != "quic" && a.Transport != "tcp" && !(profile.public() && a.Transport == "split")) {
			return false
		}
		for _, prev := range adapters[:i] {
			if a.IfIndex == prev.IfIndex || a.Source == prev.Source {
				return false
			}
		}
	}
	return true
}

// json.Unmarshal permits duplicate keys and case aliases. Validate every
// nested object before passing a typed snapshot to the one-shot worker.
func gatewayKeys(raw []byte, keys ...string) bool {
	fields, err := jsonobject.Fields(raw)
	if err != nil || len(fields) != len(keys) {
		return false
	}
	for _, k := range keys {
		if fields[k] == nil || bytes.Equal(bytes.TrimSpace(fields[k]), []byte("null")) {
			return false
		}
	}
	return true
}

func ParseGateway(raw []byte) (GatewayRequest, string) {
	var q GatewayRequest
	if len(raw) > gatewayRequestLimit || json.Unmarshal(raw, &q) != nil {
		return q, "invalid_request"
	}
	fields, err := jsonobject.Fields(raw)
	if err != nil || fields["action"] == nil {
		return q, "invalid_request"
	}
	if q.Name != nil {
		name := strings.TrimSpace(*q.Name)
		if !mpcatalog.ValidGatewayName(name) {
			return q, "invalid_request"
		}
		q.Name = &name
	}
	switch q.Action {
	case "inspect":
		if len(fields) != 1 {
			return q, "invalid_request"
		}
		return q, ""
	case "identity":
		if len(fields) != 2 {
			return q, "invalid_request"
		}
	case "delete", "rename", "clear_fallbacks":
		keys := []string{"action", "server_id", "revision"}
		if q.Action == "rename" {
			keys = append(keys, "name")
		}
		if !gatewayKeys(raw, keys...) || !gatewayServerID.MatchString(q.ServerID) || !gatewayRevision.MatchString(q.Revision) {
			return q, "invalid_request"
		}
		return q, ""
	case "verify", "save":
		if q.Action == "save" {
			keys := []string{"action", "profile", "adapters", "revision"}
			if q.BondingMode != "" {
				keys = append(keys, "bonding_mode")
			}
			if q.ServerSelection != "" {
				keys = append(keys, "server_selection")
			}
			if q.FallbackIDs != nil {
				keys = append(keys, "fallback_ids")
			}
			if q.Profile != nil && !mpcatalog.ValidOptions(q.ServerID, q.Profile.Target, q.BondingMode, q.ServerSelection, q.FallbackIDs) {
				return q, "candidates"
			}
			if q.Name != nil {
				keys = append(keys, "name")
			}
			if q.ServerID != "" {
				if !gatewayServerID.MatchString(q.ServerID) || q.Revision == "empty" {
					return q, "invalid_request"
				}
				keys = append(keys, "server_id")
			}
			if !gatewayKeys(raw, keys...) || (q.Revision != "empty" && !gatewayRevision.MatchString(q.Revision)) {
				return q, "invalid_request"
			}
		} else if len(fields) != 3 {
			return q, "invalid_request"
		}
		var rows []json.RawMessage
		if json.Unmarshal(fields["adapters"], &rows) != nil || !validGatewayAdapters(q.Adapters, q.Profile) {
			return q, "adapters"
		}
		for _, row := range rows {
			if !gatewayKeys(row, "if_index", "source_ipv4", "transport") {
				return q, "invalid_request"
			}
		}
	default:
		return q, "invalid_request"
	}
	if !gatewayKeys(fields["profile"], "version", "endpoint", "target", "certificate") || !q.Profile.valid() {
		return q, "profile"
	}
	return q, ""
}

func (r GatewayReply) valid(q GatewayRequest) bool {
	if len(r.Servers) != 0 {
		if q.Action != "inspect" || len(r.Servers) > 16 || r.State != "ok" || !gatewayRevision.MatchString(r.Revision) {
			return false
		}
		seen := make(map[string]bool)
		for _, s := range r.Servers {
			if !gatewayServerID.MatchString(s.ID) || seen[s.ID] || s.ExitID != "remote_"+s.ID ||
				!mpcatalog.ValidGatewayName(s.Name) || (s.Error != "" && s.Error != "profile") ||
				!mpcatalog.ValidOptions(s.ID, s.Profile.Target, s.BondingMode, s.ServerSelection, s.FallbackIDs) ||
				!s.Profile.valid() || !validGatewayAdapters(s.Adapters, &s.Profile) {
				return false
			}
			seen[s.ID] = true
		}
		for _, s := range r.Servers {
			for _, id := range s.FallbackIDs {
				if !slices.ContainsFunc(r.Servers, func(other GatewayServer) bool { return other.ID == id && other.Profile.Version == 3 }) {
					return false
				}
			}
		}
		if r.Profile != nil || r.ExitID != "" || len(r.Adapters) != 0 {
			first := r.Servers[0]
			if len(r.Servers) != 1 || first.Error != "" || r.Profile == nil || *r.Profile != first.Profile ||
				r.ExitID != first.ExitID || !slices.Equal(r.Adapters, first.Adapters) {
				return false
			}
		}
	}
	working := 0
	seen := make(map[int]bool)
	for _, p := range r.Paths {
		if p.IfIndex <= 0 || seen[p.IfIndex] || p.RTTMS < 0 || p.Kbps < 0 ||
			(p.Transport != "tcp" && p.Transport != "quic" && p.Transport != "") {
			return false
		}
		for _, a := range q.Adapters {
			if a.IfIndex == p.IfIndex && (a.Transport == "auto" || p.Transport == a.Transport || p.Transport == "" ||
				(q.Profile.public() && a.Transport == "split" && p.Transport == "tcp")) {
				if p.QUICReady && (!q.Profile.public() || a.Transport == "tcp") {
					return false
				}
				seen[p.IfIndex] = true
				break
			}
		}
		if !seen[p.IfIndex] {
			return false
		}
		if p.Transport != "" {
			working++
		}
	}
	if r.State == "error" {
		switch r.Error {
		case "invalid_request", "profile", "identity", "plan", "conflict", "unreachable", "unavailable", "adapters", "busy", "timeout", "duplicate", "limit", "candidates", "in_use":
			// An expired managed profile may be replaced with its exact revision.
			revisionOK := r.Revision == "" || (q.Action == "inspect" && r.Error == "profile" && gatewayRevision.MatchString(r.Revision))
			return r.Profile == nil && r.Device == "" && revisionOK && r.ExitID == "" && len(r.Adapters) == 0
		default:
			return false
		}
	}
	if r.State != "ok" || r.Error != "" {
		return false
	}
	if q.Action == "inspect" {
		if r.Device != "" || len(r.Paths) != 0 {
			return false
		}
		if r.Revision == "empty" {
			return r.Profile == nil && r.ExitID == "" && len(r.Adapters) == 0
		}
		if len(r.Servers) != 0 {
			return true
		}
		return gatewayRevision.MatchString(r.Revision) && gatewayID.MatchString(r.ExitID) &&
			r.Profile.valid() && validGatewayAdapters(r.Adapters, r.Profile)
	}
	if r.Profile != nil || len(r.Adapters) != 0 {
		return false
	}
	if q.Action == "delete" || q.Action == "rename" || q.Action == "clear_fallbacks" {
		return r.Device == "" && r.ExitID == "" && len(r.Paths) == 0 &&
			(q.Action != "clear_fallbacks" || r.Revision != q.Revision) &&
			(gatewayRevision.MatchString(r.Revision) || q.Action == "delete" && r.Revision == "empty")
	}
	if q.Action == "identity" {
		cert, err := base64.StdEncoding.Strict().DecodeString(r.Device)
		return err == nil && r.Device == base64.StdEncoding.EncodeToString(cert) && publicCertificate(cert) &&
			r.ExitID == "" && r.Revision == "" && len(r.Paths) == 0
	}
	if r.Device != "" || working == 0 || len(r.Paths) != len(q.Adapters) {
		return false
	}
	if q.Action == "save" {
		return working == len(q.Adapters) && gatewayRevision.MatchString(r.Revision) && gatewayID.MatchString(r.ExitID) &&
			(q.ServerID == "" || r.ExitID == "remote_"+q.ServerID)
	}
	return q.Action == "verify" && r.Revision == "" && r.ExitID == ""
}

// Use Run's managed stdin/stdout pipes, including EOF on stdin after one
// request. Bound stdout even when the child never terminates a line.
type gatewayOutput struct{ data []byte }

func (b *gatewayOutput) Write(p []byte) (int, error) {
	if len(b.data)+len(p) > gatewayLimit {
		return 0, io.ErrShortWrite
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func RunGateway(ctx context.Context, plan string, q GatewayRequest) GatewayReply {
	return runGateway(ctx, siblingCore(), plan, q)
}

func runGateway(ctx context.Context, path, plan string, q GatewayRequest) GatewayReply {
	unavailable := GatewayReply{State: "error", Error: "unavailable"}
	if path == "" {
		return unavailable
	}
	var in bytes.Buffer
	if json.NewEncoder(&in).Encode(struct {
		GatewayRequest
		PlanPath string `json:"plan_path"`
	}{q, plan}) != nil || in.Len() > gatewayRequestLimit {
		return GatewayReply{State: "error", Error: "invalid_request"}
	}
	var out gatewayOutput
	cmd := exec.CommandContext(ctx, path, "gateway-setup")
	configureCommand(cmd)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.WaitDelay = filepath.Dir(path), &in, &out, 2*time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return GatewayReply{State: "error", Error: "timeout"}
		}
		return unavailable
	}
	if _, err := jsonobject.Fields(out.data); err != nil {
		return unavailable
	}
	var r GatewayReply
	dec := json.NewDecoder(bytes.NewReader(out.data))
	dec.DisallowUnknownFields()
	if dec.Decode(&r) != nil || !r.valid(q) {
		return unavailable
	}
	return r
}

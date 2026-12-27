package gatewaysetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

const planFile = "plan.json"

func empty() reply                { return reply{State: "ok", Revision: "empty"} }
func revision(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func peerName(id string) string   { return id + "/server.pem" }

func openDir(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, os.ErrInvalid
	}
	return os.OpenRoot(dir)
}

func readFile(root *os.Root, name string, limit int64) ([]byte, bool) {
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() > limit {
		return nil, false
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(before, actual) {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	return data, err == nil && int64(len(data)) <= limit
}

func samePeer(root *os.Root, p profile) bool {
	info, err := root.Lstat(p.id())
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	data, ok := readFile(root, peerName(p.id()), 4096)
	return ok && string(data) == p.Certificate
}

// Commit a complete identity directory in one rename. Re-opening a pairing
// wizard must preserve the public certificate already approved by the server.
func prepare(root *os.Root, dir string, p profile) bool {
	if _, err := root.Lstat(p.id()); !os.IsNotExist(err) {
		return samePeer(root, p)
	}
	tmp := ".device-" + rand.Text()
	if _, err := identity.GenerateGateway(filepath.Join(dir, tmp), false); err != nil {
		return false
	}
	defer root.RemoveAll(tmp)
	if root.WriteFile(peerName(tmp), []byte(p.Certificate), 0600) != nil {
		return false
	}
	return root.Rename(tmp, p.id()) == nil
}

const maxServers = 16

var serverID = regexp.MustCompile("^gw_[0-9a-f]{20}$")
var planRevision = regexp.MustCompile("^[0-9a-f]{64}$")

func serverIndex(servers []server, id string) int {
	return slices.IndexFunc(servers, func(s server) bool { return s.ID == id })
}

// Server IDs derive from the approved peer, never from a display name or
// list position. A changed profile cannot inherit another server's rules.
func upsert(current reply, q request) ([]server, string) {
	if current.State != "ok" || current.Revision != q.Revision {
		return nil, "conflict"
	}
	servers := current.Servers
	id := q.Profile.id()
	i := serverIndex(servers, id)
	if q.ServerID != "" {
		if q.ServerID != id || i < 0 || servers[i].Profile != *q.Profile {
			return nil, "conflict"
		}
	} else if i >= 0 {
		// Older single-server clients send neither name nor server_id.
		if q.Name != nil || len(servers) != 1 || servers[i].Profile != *q.Profile {
			return nil, "duplicate"
		}
	} else {
		if len(servers) >= maxServers {
			return nil, "limit"
		}
		i = len(servers)
		servers = append(servers, server{ID: id, Profile: *q.Profile, Exit: "remote_" + id})
	}
	if q.Name != nil {
		servers[i].Name = *q.Name
	}
	servers[i].Adapters = q.Adapters
	if q.BondingMode != "" {
		servers[i].BondingMode = q.BondingMode
	}
	if q.ServerSelection != "" || q.FallbackIDs != nil {
		servers[i].ServerSelection, servers[i].FallbackIDs = q.ServerSelection, q.FallbackIDs
	}
	if !validOptions(servers, servers[i], true) {
		return nil, "candidates"
	}
	return servers, ""
}

func validOptions(servers []server, s server, saving bool) bool {
	if !remoteclient.ValidBondingMode(s.BondingMode) || (s.Profile.Version != 3 && s.BondingMode != "" && s.BondingMode != "auto") ||
		!remoteclient.ValidSelection(s.ID, s.Profile.Target, s.ServerSelection, s.FallbackIDs) {
		return false
	}
	for _, id := range s.FallbackIDs {
		i := serverIndex(servers, id)
		if i < 0 || servers[i].Profile.Version != 3 || saving && servers[i].Error != "" {
			return false
		}
	}
	return true
}

// A single unnamed server retains the exact original wizard encoding.
// Multiple servers use one NIC permission per node, even on the same NIC.
func managed(servers []server) []byte {
	plan := remoteclient.Plan{Version: 1}
	if len(servers) > 1 || len(servers) == 1 && servers[0].Name != "" {
		plan.Manager = remoteclient.GatewayManager
	}
	for _, s := range servers {
		id := s.Profile.id()
		plan.Nodes = append(plan.Nodes, remoteclient.Node{ID: id, Name: s.Name,
			Endpoint: netip.MustParseAddrPort(s.Profile.Endpoint), Identity: id, Peer: peerName(id)})
		exit := remoteclient.Binding{ID: "remote_" + id, Node: id, Target: s.Profile.Target,
			BondingMode: s.BondingMode, ServerSelection: s.ServerSelection, FallbackIDs: s.FallbackIDs}
		for _, a := range s.Adapters {
			name := fmt.Sprintf("nic_%d", a.Index)
			if plan.Manager != "" {
				name = fmt.Sprintf("%s_nic_%d", id, a.Index)
			}
			exit.Adapters = append(exit.Adapters, name)
			plan.Adapters = append(plan.Adapters, remoteclient.Adapter{ID: name, Index: a.Index,
				Source: a.Source, Nodes: []string{id}, Transport: a.Transport})
		}
		plan.Exits = append(plan.Exits, exit)
	}
	data, _ := json.MarshalIndent(plan, "", "  ")
	return append(data, '\n')
}

// Expired peers remain individually removable, but the management view
// must never echo arbitrary files or a PEM containing private material.
func publicPeer(data []byte) bool {
	data = bytes.ReplaceAll(bytes.TrimSpace(data), []byte("\r\n"), []byte("\n"))
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 || len(rest) != 0 ||
		!bytes.Equal(data, bytes.TrimSpace(pem.EncodeToMemory(block))) {
		return false
	}
	_, err := x509.ParseCertificate(block.Bytes)
	return err == nil
}

// Only accept byte-for-byte canonical plans produced by this wizard.
func inspect(root *os.Root) reply {
	if _, err := root.Lstat(planFile); os.IsNotExist(err) {
		return empty()
	}
	raw, ok := readFile(root, planFile, 64<<10)
	var plan remoteclient.Plan
	if !ok || !strictDecode(raw, &plan) || len(plan.Nodes) == 0 || len(plan.Nodes) > maxServers ||
		len(plan.Nodes) != len(plan.Exits) {
		return fail("plan")
	}
	result := reply{State: "ok", Revision: revision(raw)}
	remaining := plan.Adapters
	for i, n := range plan.Nodes {
		if !serverID.MatchString(n.ID) || serverIndex(result.Servers, n.ID) >= 0 ||
			!remoteclient.ValidGatewayName(n.Name) {
			return fail("plan")
		}
		if info, err := root.Lstat(n.ID); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fail("plan")
		}
		certificate, ok := readFile(root, peerName(n.ID), 4096)
		if !ok || !publicPeer(certificate) {
			return fail("plan")
		}
		exit := plan.Exits[i]
		p := profile{Version: 1, Endpoint: n.Endpoint.String(), Target: exit.Target, Certificate: string(certificate)}
		switch p.Target {
		case remoteclient.PublicGrant:
			p.Version = 2
		case remoteclient.DualGrant:
			p.Version = 3
		}
		count := len(exit.Adapters)
		if n.ID != p.id() || count < 1 || count > 4 || count > len(remaining) {
			return fail("plan")
		}
		s := server{ID: n.ID, Name: n.Name, Profile: p, Exit: exit.ID,
			BondingMode: exit.BondingMode, ServerSelection: exit.ServerSelection, FallbackIDs: exit.FallbackIDs}
		for _, a := range remaining[:count] {
			if p.Version == 1 && a.Transport == remoteclient.Split {
				return fail("plan")
			}
			s.Adapters = append(s.Adapters, adapter{a.Index, a.Source, a.Transport})
		}
		remaining = remaining[count:]
		if len(sources(s.Adapters, n.Endpoint)) == 0 {
			return fail("plan")
		}
		if _, _, valid := p.addresses(); !valid {
			s.Error = "profile"
		}
		result.Servers = append(result.Servers, s)
	}
	for _, s := range result.Servers {
		if !validOptions(result.Servers, s, false) {
			return fail("plan")
		}
	}
	if !bytes.Equal(raw, managed(result.Servers)) {
		return fail("plan")
	}
	if len(result.Servers) == 1 && result.Servers[0].Error == "" {
		only := &result.Servers[0]
		result.Profile, result.Exit, result.Adapters = &only.Profile, only.Exit, only.Adapters
	}
	return result
}

func commit(ctx context.Context, root *os.Root, expected string, servers []server, result reply) reply {
	if ctx.Err() != nil {
		return fail("timeout")
	}
	if len(servers) == 0 {
		// Remove only the managed plan. Preserve approved device credentials
		// so that re-adding this peer does not require a new server identity.
		if expected == "empty" || inspect(root).Revision != expected {
			return fail("conflict")
		}
		if root.Remove(planFile) != nil {
			return fail("plan")
		}
		return empty()
	}
	data := managed(servers)
	if len(data) > 64<<10 {
		return fail("limit")
	}
	tmp := ".plan-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fail("plan")
	}
	defer root.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return fail("plan")
	}
	if inspect(root).Revision != expected {
		return fail("conflict")
	}
	for _, s := range servers {
		if !samePeer(root, s.Profile) {
			return fail("conflict")
		}
	}
	if ctx.Err() != nil {
		return fail("timeout")
	}
	if expected == "empty" {
		// Do not replace an unrelated plan created while the probe ran.
		err = root.Link(tmp, planFile)
	} else {
		err = root.Rename(tmp, planFile)
	}
	if err != nil {
		return fail("plan")
	}
	result.Revision = revision(data)
	return result
}

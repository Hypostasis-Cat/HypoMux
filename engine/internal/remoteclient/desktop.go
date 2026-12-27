package remoteclient

import (
	"crypto/sha256"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
)

var errDesktopPlan = errors.New("invalid local desktop pairing plan")

// LoadDesktopExit uses the same strict profile, pairing and adapter checks
// as LoadExit, but the desktop can only read files beneath its local plan
// directory. In particular, a plan cannot nominate an external private key.
func LoadDesktopExit(path, id string, service netip.AddrPort) (Exit, error) {
	return loadDesktopExit(path, id, service, nil)
}

// LoadDesktopRoute requires an explicit route grant. Resolve the node,
// adapters and destination from a single snapshot so replacing plan.json
// cannot combine permissions from two different plans.
func LoadDesktopRoute(path, id string, service netip.AddrPort, expected [sha256.Size]byte) (Exit, error) {
	return loadDesktopExit(path, id, service, &expected)
}

func loadDesktopExit(path, id string, service netip.AddrPort, routeDigest *[sha256.Size]byte) (Exit, error) {
	if !filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "//") ||
		strings.Contains(path[len(filepath.VolumeName(path)):], ":") {
		return Exit{}, errDesktopPlan
	}
	dir, name := filepath.Dir(path), filepath.Base(path)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return Exit{}, errDesktopPlan
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Exit{}, errDesktopPlan
	}
	defer root.Close()
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() > 64<<10 {
		return Exit{}, errDesktopPlan
	}
	f, err := root.Open(name)
	if err != nil {
		return Exit{}, errDesktopPlan
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return Exit{}, errDesktopPlan
	}
	p, err := parsePlanSnapshot(f, routeDigest)
	if err != nil {
		return Exit{}, errDesktopPlan
	}
	n, sources, err := p.resolve(id)
	if err != nil || !localPairPath(root, n.Identity, true) || !localPairPath(root, n.Peer, false) {
		return Exit{}, errDesktopPlan
	}
	grant := p.grant(id)
	public := DynamicGrant(grant)
	if routeDigest != nil {
		// A zero service denotes a managed, per-request destination only.
		// Never promote a fixed or missing grant on a parse error.
		if public && service != (netip.AddrPort{}) || !public && (grant == "" || grant != service.String() || policy.PublicTarget(n.Endpoint.Addr(), service) != nil) {
			return Exit{}, policy.ErrTarget
		}
	} else if !service.IsValid() {
		return Exit{}, policy.ErrTarget
	}
	paired, err := identity.LoadRoot(root, n.Identity, n.Peer, false)
	if err != nil {
		return Exit{}, errDesktopPlan
	}
	exit := Exit{Node: n.Endpoint, Identity: paired, Public: public, DualStack: grant == DualGrant, Service: service, Sources: sources, Transports: p.transports(id), choices: new(pathChoices)}
	exit.Options.BondingMode = p.bondingMode(id)
	if routeDigest != nil {
		if err := p.attachGroup(root, id, &exit); err != nil {
			return Exit{}, err
		}
	}
	return exit, exit.Validate()
}

// Reject links even when they point back into the plan directory. The
// actual opens still use os.Root to prevent a later swap escaping it.
func localPairPath(root *os.Root, name string, directory bool) bool {
	slash := filepath.ToSlash(name)
	if !filepath.IsLocal(name) || strings.ContainsAny(slash, ":\\") {
		return false
	}
	parts := strings.Split(slash, "/")
	var current string
	for i, part := range parts {
		if part == "" || part == ".." || (part != "." && strings.TrimRight(part, ". ") != part) {
			return false
		}
		current = filepath.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if i == len(parts)-1 && !directory {
			return info.Mode().IsRegular()
		}
		if !info.IsDir() {
			return false
		}
	}
	return true
}

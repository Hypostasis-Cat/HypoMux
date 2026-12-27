package remoteclient

import (
	"context"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
)

var managedID = regexp.MustCompile("^gw_[0-9a-f]{20}$")

func ValidSelection(node, target, selection string, ids []string) bool {
	switch selection {
	case "", "fixed":
		return len(ids) == 0
	case "smart", "failover":
		if target != DualGrant || len(ids) == 0 || len(ids) > 3 {
			return false
		}
		for i, id := range ids {
			if !managedID.MatchString(id) || id == node || slices.Contains(ids[:i], id) {
				return false
			}
		}
		return true
	}
	return false
}

func (p Plan) validGroup(b Binding) bool {
	if !ValidSelection(b.Node, b.Target, b.ServerSelection, b.FallbackIDs) {
		return false
	}
	if len(b.FallbackIDs) == 0 {
		return true
	}
	if p.Manager != GatewayManager || b.ID != "remote_"+b.Node || !managedID.MatchString(b.Node) {
		return false
	}
	for _, id := range b.FallbackIDs {
		if !slices.ContainsFunc(p.Exits, func(other Binding) bool {
			return other.ID == "remote_"+id && other.Node == id && other.Target == DualGrant
		}) {
			return false
		}
	}
	return true
}

type candidate struct {
	id     string
	exit   Exit
	active atomic.Int32
}

type serverGroup struct {
	excluded []netip.Addr
	smart    bool
	members  []*candidate
	tcp, udp ranking
}

// Use only the desktop-approved snapshot and its already opened directory.
// Never inherit a candidate's own selection, credentials or NICs into another.
func (p Plan) attachGroup(root *os.Root, id string, exit *Exit) error {
	for _, binding := range p.Exits {
		if binding.ID != id || len(binding.FallbackIDs) == 0 {
			continue
		}
		group := &serverGroup{smart: binding.ServerSelection == "smart", members: []*candidate{{id: binding.Node, exit: *exit}}}
		for _, peer := range binding.FallbackIDs {
			key := "remote_" + peer
			n, sources, err := p.resolve(key)
			if err != nil || n.ID != peer || p.grant(key) != DualGrant || !localPairPath(root, n.Identity, true) || !localPairPath(root, n.Peer, false) {
				return errDesktopPlan
			}
			paired, err := identity.LoadRoot(root, n.Identity, n.Peer, false)
			if err != nil {
				return errDesktopPlan
			}
			alt := Exit{Node: n.Endpoint, Identity: paired, Public: true, DualStack: true, Sources: sources, Transports: p.transports(key), choices: new(pathChoices)}
			alt.Options.BondingMode = exit.Options.BondingMode
			if err := alt.Validate(); err != nil {
				return errDesktopPlan
			}
			group.members = append(group.members, &candidate{id: peer, exit: alt})
		}
		exit.group = group
	}
	return nil
}

type RouteSample struct {
	flow.PathSample
	ServerID string `json:"server_id,omitempty"`
}

// Called only by the owner, before publishing this immutable route.
func (e *Exit) EnableMonitoring() {
	e.Options.Live = new(flow.Monitor)
	if e.group != nil {
		for _, c := range e.group.members {
			c.exit.Options.Live = new(flow.Monitor)
		}
	}
}

func (e Exit) Samples(at time.Time) []RouteSample {
	var rows []RouteSample
	appendPaths := func(id string, x Exit) {
		for i, s := range x.Sources {
			rows = append(rows, RouteSample{x.Options.Live.Sample(i, s.Index, at), id})
		}
	}
	if e.group == nil {
		appendPaths("", e)
	} else {
		for _, c := range e.group.members {
			appendPaths(c.id, c.exit)
		}
	}
	return rows
}

// TCP and UDP health are distinct. A responsive TLS server may have no
// reachable UDP listener. Never send probes until an authenticated request.
type ranking struct {
	mu         sync.Mutex
	refreshing chan struct{}
	freshUntil time.Time
	quality    [4]int64
	retry      [4]time.Time
	preferred  int
}

func (g *serverGroup) health(udp bool) *ranking {
	if udp {
		return &g.udp
	}
	return &g.tcp
}

// Score is a latency estimate plus the cost of delivering a small burst.
// The echoed sample includes RTT, so cap its weight. No claims of line rate.
func rateScore(info ProbeResult) int64 {
	return max(1, info.RTTMS) + min(150, 65536/max(1, info.Kbps))
}

func probeServer(parent context.Context, e Exit, udp bool) int64 {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	values := make(chan int64, len(e.Sources))
	var workers sync.WaitGroup
	eligible := 0
	for i, src := range e.Sources {
		mode := e.transport(i)
		if udp {
			if mode == carrier.TCP {
				continue
			}
			mode = carrier.QUIC
		} else if mode == Split {
			mode = carrier.TCP
		}
		delay := time.Duration(eligible) * 125 * time.Millisecond
		eligible++
		workers.Go(func() {
			// Stagger NICs to leave room in the server's shared sample budget.
			if delay > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
			s := probePaths(ctx, src, e.Node, e.Identity, mode, DualProbe(), e.Wrap[i])
			if s.path != nil {
				defer s.path.Close()
			}
			if s.err == nil && (!udp || s.info.QUICReady) {
				if mode == carrier.Auto {
					e.remember(i, s.path)
				}
				values <- rateScore(s.info)
				cancel()
			}
		})
	}
	workers.Wait()
	close(values)
	var best int64
	for score := range values {
		if best == 0 || score < best {
			best = score
		}
	}
	return best
}

type probeMember func(context.Context, Exit, bool) int64

// One on-demand refresh per protocol, shared by simultaneous connections.
// A silent candidate cannot hold up the good ones for a full dial timeout.
func (g *serverGroup) refresh(ctx context.Context, udp bool, probe probeMember) {
	h := g.health(udp)
	h.mu.Lock()
	if time.Now().Before(h.freshUntil) {
		h.mu.Unlock()
		return
	}
	if done := h.refreshing; done != nil {
		h.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-done:
		}
		return
	}
	h.refreshing = make(chan struct{})
	h.mu.Unlock()
	test, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	var scores [4]int64
	var wg sync.WaitGroup
	var once sync.Once
	var timer *time.Timer
	for i, c := range g.members {
		wg.Go(func() {
			scores[i] = probe(test, c.exit, udp)
			if scores[i] > 0 {
				once.Do(func() { timer = time.AfterFunc(275*time.Millisecond, cancel) })
			}
		})
	}
	wg.Wait()
	if timer != nil {
		timer.Stop()
	}
	cancel()
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() == nil {
		h.quality = scores
		// Never accelerate sampling of a healthy node because a sibling is
		// offline or TCP-only. Real dial failures have a separate cooldown.
		h.freshUntil = time.Now().Add(choiceTTL)
	}
	close(h.refreshing)
	h.refreshing = nil
}

// Maintain preference across small fluctuations. Keep unmeasured candidates
// at the end as a last resort, since a failed probe need not mean a dead host.
func (g *serverGroup) order(udp bool, now time.Time) []int {
	h := g.health(udp)
	h.mu.Lock()
	defer h.mu.Unlock()
	var result []int
	var costs [4]int64
	for i, c := range g.members {
		if udp && len(c.exit.Transports) != 0 && !slices.ContainsFunc(c.exit.Transports, func(mode string) bool { return mode != carrier.TCP }) {
			continue
		}
		result = append(result, i)
		if g.smart {
			costs[i] = h.quality[i] + min(80, int64(c.active.Load())*3)
			if h.quality[i] == 0 {
				costs[i] += 100000
			}
			if i == h.preferred {
				costs[i] -= min(15, costs[i]/8)
			}
		}
		if now.Before(h.retry[i]) {
			costs[i] += 1000000
		}
	}
	slices.SortStableFunc(result, func(i, j int) int { return int(costs[i] - costs[j]) })
	return result
}

func (g *serverGroup) record(udp bool, i int, success bool) {
	h := g.health(udp)
	h.mu.Lock()
	defer h.mu.Unlock()
	if !success {
		h.retry[i] = time.Now().Add(8 * time.Second)
		return
	}
	h.retry[i] = time.Time{}
	h.preferred = i
}

func (g *serverGroup) permits(dst netip.AddrPort) bool {
	if slices.Contains(g.excluded, dst.Addr()) {
		return false
	}
	for _, c := range g.members {
		if dst.Addr() == c.exit.Node.Addr() {
			return false
		}
	}
	return true
}

// ApplyRouteApproval runs after digest validation, before any probe or dial.
// The Agent may only remove slots from an existing grant. Each hexadecimal
// digit is a bitset in the original approved NIC order of one server.
func (e *Exit) ApplyRouteApproval(slots string) error {
	g := e.group
	if g == nil && slots == "" {
		return nil
	}
	if !e.DualStack || !e.Public || e.Service.IsValid() {
		return errDesktopPlan
	}
	if g == nil {
		if e.Options.BondingMode != "failover" || len(slots) != 1 {
			return errDesktopPlan
		}
		return e.restrictSources(slots[0])
	}
	if len(g.members) != len(slots) {
		return errDesktopPlan
	}
	next := &serverGroup{smart: g.smart}
	for i, c := range g.members {
		next.excluded = append(next.excluded, c.exit.Node.Addr())
		if slots[i] == '0' {
			continue
		}
		x := c.exit
		if err := x.restrictSources(slots[i]); err != nil {
			return err
		}
		next.members = append(next.members, &candidate{id: c.id, exit: x})
	}
	if len(next.members) == 0 {
		return errDesktopPlan
	}
	*e = next.members[0].exit
	e.group = next
	return nil
}

func (e *Exit) restrictSources(slot byte) error {
	mask := strings.IndexByte("0123456789abcdef", slot)
	if mask <= 0 || mask >= 1<<len(e.Sources) {
		return errDesktopPlan
	}
	var sources []carrier.Source
	var modes []string
	for i, src := range e.Sources {
		if mask&(1<<i) != 0 {
			sources = append(sources, src)
			modes = append(modes, e.transport(i))
		}
	}
	e.Sources, e.Transports = sources, modes
	return e.Validate()
}

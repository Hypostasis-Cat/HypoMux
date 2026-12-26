package proxy

import (
	"net"
	"time"
)

// A hint is a ranking signal only. It cannot introduce a host, trigger a
// lookup or dial, renew validation, or change the selected adapter.
type SteamRegionPeer struct {
	Host string `json:"host"`
	Port string `json:"port"`
	IP   string `json:"ip"`
}

type SteamRegionHint struct {
	StartedAt time.Time         `json:"started_at"`
	Since     time.Time         `json:"since"`
	Cell      uint16            `json:"cell"`
	Target    uint16            `json:"target"`
	Peers     []SteamRegionPeer `json:"peers"`
}

type steamRegionState struct {
	revision          uint64 // Changes only on a real switch, including a switch back in the same second.
	cell, target      uint16
	listAt, changedAt time.Time
	expires           time.Time
	peers             map[SteamRegionPeer]bool
	switches          uint64
}

// A probe can span discovery, prefix verification and a larger speed sample.
// Carry the initial source list through all three, even for A -> B -> A.
type steamProbeScope struct {
	generation, revision uint64
}

func (c *steamCDN) probeScopeLocked() steamProbeScope {
	return steamProbeScope{c.generation, c.region.revision}
}

func (c *steamCDN) updateRegion(h SteamRegionHint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled || c.ctx.Err() != nil || !h.StartedAt.Equal(c.startedAt) || len(h.Peers) > 32 {
		return
	}
	now := c.now()
	if h.Cell != 0 && !h.Since.IsZero() {
		if h.Since.Before(c.region.listAt) || h.Since.After(now) || now.Sub(h.Since) >= 10*time.Minute {
			return
		}
		c.region.listAt = h.Since
	}
	peers := make(map[SteamRegionPeer]bool, len(h.Peers))
	for _, p := range h.Peers {
		p.Host = normalizeDomain(p.Host)
		if h.Target == 0 || !steamDownloadHost(p.Host) || (p.Port != "80" && p.Port != "443") || !publicCDNIP(p.IP) {
			continue
		}
		p.IP = net.ParseIP(p.IP).String()
		peers[p] = true
	}
	if h.Cell != 0 && c.region.cell != 0 && c.region.cell != h.Cell {
		c.region.revision++
		c.region.changedAt = h.Since
		if c.region.changedAt.IsZero() {
			c.region.changedAt = now
		}
		// A new Steam source list changes the baseline. Retain verified content,
		// cooldowns, probe budgets, open connections and byte attribution.
		for _, e := range c.entries {
			resetSteamPerformance(e)
			e.baselineIP = ""
			e.ProbeBPS = 0
			e.ProbedAt = time.Time{}
			if e.Validated {
				e.DecisionReason = "waiting_trial"
			}
		}
	}
	if h.Cell != 0 {
		c.region.cell = h.Cell
		// Steam may only see a local proxy or a synthetic address. Associate
		// actual original transfers opened after the source list was issued.
		if !h.Since.IsZero() && !h.Since.After(now) && now.Sub(h.Since) < 10*time.Minute {
			for _, e := range c.entries {
				if !e.lastOriginalStart.Before(h.Since) && !e.lastOriginalStart.After(now) {
					e.observedCell = h.Cell
				}
			}
		}
	}
	c.region.target, c.region.peers, c.region.expires = h.Target, peers, now.Add(45*time.Second)
}

// Match only exact, already validated endpoints. Region history has lower
// priority than current short tests, real throughput and exploration fairness.
func (c *steamCDN) regionMatchLocked(e *SteamCDNEntry, now time.Time) uint16 {
	if e != nil && e.Validated && e.ExpiresAt.After(now) && c.region.expires.After(now) &&
		(c.region.peers[SteamRegionPeer{e.Domain, e.Port, e.IP}] || e.observedCell == c.region.target) {
		return c.region.target
	}
	return 0
}

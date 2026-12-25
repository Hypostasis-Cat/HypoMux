package proxy

import (
	"testing"
	"time"
)

func TestSteamRegionOnlyBreaksValidatedTies(t *testing.T) {
	for _, scenario := range []string{"eligible", "other-host", "other-port", "stale-session", "expired", "unverified", "cooldown", "fresh-speed", "fairness", "missing", "over-budget", "other-adapter"} {
		t.Run(scenario, func(t *testing.T) {
			c, k, base, now := evaluationFixture(t)
			alt := cdnKey{k.adapter, k.domain, k.port, "5.6.7.9"}
			seedCDN(c, alt.adapter, alt.port, alt.ip)
			h := SteamRegionHint{StartedAt: c.startedAt, Cell: 33, Target: 170, Peers: []SteamRegionPeer{{alt.domain, alt.port, alt.ip}}}
			switch scenario {
			case "other-host":
				h.Peers[0].Host = "cache2.steamcontent.com"
			case "other-port":
				h.Peers[0].Port = "443"
			case "stale-session":
				h.StartedAt = now.Add(-time.Minute)
			case "unverified":
				c.entries[alt].Validated = false
			case "cooldown":
				c.entries[alt].CooldownUntil = now.Add(time.Minute)
			case "fresh-speed":
				c.entries[k].ProbedAt = *now
				c.entries[k].ProbeBPS = 1 << 20
			case "fairness":
				c.entries[alt].Selections = 1
			case "missing":
				h.Peers[0].IP = "5.6.7.99"
			case "over-budget":
				h.Peers = append(h.Peers, make([]SteamRegionPeer, 32)...)
			case "other-adapter":
				delete(c.entries, alt)
				seedCDN(c, "b", alt.port, alt.ip)
			}
			c.updateRegion(h)
			if scenario == "expired" {
				*now = now.Add(46 * time.Second)
			}
			got, gen := c.useTrial(k.adapter, k.domain, k.port, base.ip)
			want := k.ip
			if scenario == "eligible" {
				want = alt.ip
				c.outcome(alt, gen, true)
			}
			if got != want || len(c.entries) != 3 || c.entries[k].Preferred || c.speedBudgetBytes != 0 || c.probing != 0 {
				t.Fatalf("selection=%s want %s", got, want)
			}
			if scenario == "eligible" && (c.snapshot().RegionSwitches != 1 || c.entries[alt].Preferred) {
				t.Fatal("wrong matched-switch accounting or automatic promotion")
			}
		})
	}
}

func TestSteamRegionChangeRetainsFlowsAndBudgets(t *testing.T) {
	c, k, base, now := evaluationFixture(t)
	h := SteamRegionHint{StartedAt: c.startedAt, Cell: 33, Target: 33, Since: now.Add(-time.Minute)}
	c.observeTransfer(k, c.generation, 4<<20, time.Second, &connection{startedAt: now.Add(-20 * time.Second)})
	c.observeTransfer(base, c.generation, 2<<20, time.Second, &connection{startedAt: now.Add(-20 * time.Second), cdnTrial: true})
	c.updateRegion(h)
	if c.regionMatchLocked(c.entries[k], *now) != 33 || c.regionMatchLocked(c.entries[base], *now) != 0 {
		t.Fatal("only original transfers after the list refresh should supply local evidence")
	}
	e := c.entries[k]
	e.Preferred = true
	c.traffic[k] = &cdnTraffic{active: 2, trials: 1, switchedBytes: 123}
	c.speedBudgetBytes = 1024
	c.entries[base].CooldownUntil = now.Add(time.Minute)
	c.updateRegion(h)
	if !e.Preferred {
		t.Fatal("same-cell refresh reset scores")
	}
	h.Cell = 170
	h.Since = *now
	c.updateRegion(h)
	c.observeTransfer(k, c.generation, 16<<20, time.Second, &connection{startedAt: now.Add(-time.Second)})
	stale := h
	stale.Cell = 33
	stale.Since = now.Add(-time.Second)
	c.updateRegion(stale)
	if c.region.cell != 170 {
		t.Fatal("older source list superseded the new region")
	}
	if e.Preferred || e.Samples != 0 || !e.Validated || e.observedCell != 33 || c.traffic[k].trials != 1 || c.traffic[k].switchedBytes != 123 || c.speedBudgetBytes != 1024 || !c.entries[base].CooldownUntil.After(*now) {
		t.Fatal("region handoff leaked scores or reset an existing flow, budget or cooldown")
	}
	*now = now.Add(time.Second)
	c.configure(true, true)
	c.updateRegion(h)
	if c.snapshot().RegionTarget != 0 || c.region.switches != 0 {
		t.Fatal("stale region reinstated after reset")
	}
}

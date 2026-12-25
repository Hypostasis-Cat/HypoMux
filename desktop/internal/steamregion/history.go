// Package steamregion reads bounded local Steam metadata. It makes no network
// requests. Raw lines, app IDs and paths never become part of the UI report.
package steamregion

import (
	"bytes"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const Horizon = 30 * 24 * time.Hour

type Peer struct {
	Host string `json:"host"`
	Port string `json:"port"`
	IP   string `json:"ip"`
}

type Region struct {
	Cell    int       `json:"cell"`
	Name    string    `json:"name,omitempty"`
	Samples int       `json:"samples"`
	Runs    int       `json:"runs"`
	Median  float64   `json:"median_mbps"`
	Seen    time.Time `json:"seen"`
}

type Report struct {
	State    string    `json:"state"`
	Latest   int       `json:"latest"`
	LatestAt time.Time `json:"latest_at"`
	Target   int       `json:"target"`
	Regions  []Region  `json:"regions"`
	History  []Region  `json:"history,omitempty"`
	Peers    []Peer    `json:"-"`
}

var (
	sources  = regexp.MustCompile(`^Got [0-9]+ download sources .+ \(CellID ([0-9]{1,6}) /`)
	change   = regexp.MustCompile(`^AppID ([0-9]+ \w+) update changed\s*:\s*(.*)$`)
	rate     = regexp.MustCompile(`^Current download rate: ([0-9]+(?:\.[0-9]+)?) Mbps`)
	endpoint = regexp.MustCompile(`^HTTPS? \((?:CDN|SteamCache),\s*[0-9]+\) - ([A-Za-z0-9.-]+) \(([^ ]+) / [^,]+, host: ([A-Za-z0-9.-]+)\)`)
)

func logPeer(msg string) (Peer, bool) {
	m := endpoint.FindStringSubmatch(msg)
	if m == nil || !strings.EqualFold(m[1], m[3]) || len(m[1]) > 253 || strings.Contains(msg, "Closing connection") {
		return Peer{}, false
	}
	host, port, err := net.SplitHostPort(m[2])
	if err != nil || (port != "80" && port != "443") {
		return Peer{}, false
	}
	addr, err := netip.ParseAddr(host)
	addr = addr.Unmap()
	if err != nil || addr.Zone() != "" || !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() ||
		netip.MustParsePrefix("198.18.0.0/15").Contains(addr) || netip.MustParsePrefix("100.64.0.0/10").Contains(addr) {
		return Peer{}, false
	}
	return Peer{strings.ToLower(m[1]), port, addr.String()}, true
}

type history struct {
	runs  [][]float64
	last  time.Time
	peers map[Peer]time.Time
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	slices.Sort(values)
	n := len(values)
	return (values[n/2] + values[(n-1)/2]) / 2
}

// Analyze only ranks samples attributable to one actively downloading task.
// Repeated source-list refreshes are common and do not constitute new runs.
func Analyze(data []byte, now time.Time, names map[int]string) Report {
	return analyzeWindow(data, now.Add(-Horizon), now, names)
}

func analyzeWindow(data []byte, oldest, now time.Time, names map[int]string) Report {
	out := Report{State: "learning", Regions: []Region{}}
	hist := map[int]*history{}
	active := map[string]time.Time{}
	peers := map[Peer]bool{}
	var previous, cacheAt, listAt, lastRate time.Time
	cell := 0
	newRun := true
	var pending float64
	var pendingAt time.Time
	flush := func(at time.Time) {
		if pendingAt.IsZero() {
			return
		}
		defer func() { pendingAt = time.Time{} }()
		// A rate immediately before stopping or switching tasks often includes
		// the tail of an update. Wait for five more seconds of the same task.
		if at.Sub(pendingAt) < 5*time.Second {
			return
		}
		h := hist[cell]
		if h == nil {
			return
		}
		if newRun || len(h.runs) == 0 {
			h.runs = append(h.runs, nil)
			newRun = false
		}
		i := len(h.runs) - 1
		h.runs[i] = append(h.runs[i], pending)
		h.last = pendingAt
		for p := range peers {
			if len(h.peers) < 128 || !h.peers[p].IsZero() {
				h.peers[p] = pendingAt
			}
		}
		lastRate = pendingAt
	}
	for line := range bytes.Lines(data) {
		if len(line) < 24 || len(line) > 4096 || line[0] != '[' || line[20] != ']' {
			continue
		}
		at, err := time.ParseInLocation("2006-01-02 15:04:05", string(line[1:20]), now.Location())
		if err != nil || at.Before(oldest) || at.After(now) {
			continue
		}
		msg := string(bytes.TrimSpace(line[21:]))
		if at.Before(previous) || at.Sub(previous) > 10*time.Minute {
			clear(active)
			clear(peers)
			cell = 0
			newRun = true
			pendingAt = time.Time{}
			cacheAt = time.Time{}
		}
		previous = at
		switch {
		case strings.HasPrefix(msg, "Got "):
			m := sources.FindStringSubmatch(msg)
			if m == nil {
				continue
			}
			next, _ := strconv.Atoi(m[1])
			if next == 0 || next > 65535 {
				continue
			}
			flush(at)
			clear(peers)
			if cell != next {
				newRun = true
			}
			cell, listAt = next, at
			if hist[cell] == nil && len(hist) < 128 {
				hist[cell] = &history{peers: map[Peer]time.Time{}}
			}
			out.Latest, out.LatestAt = cell, at
		case strings.HasPrefix(msg, "Enabling local content cache "):
			flush(at)
			cacheAt = at
			newRun = true
		case strings.HasPrefix(msg, "AppID "):
			m := change.FindStringSubmatch(msg)
			if m == nil {
				continue
			}
			_, was := active[m[1]]
			downloading := strings.Contains(m[2], "Downloading") && !strings.Contains(m[2], "Stopping") && !strings.Contains(m[2], "Verifying") && !strings.Contains(m[2], "Committing")
			if was != downloading {
				flush(at)
				newRun = true
				if downloading {
					active[m[1]] = at
				} else {
					delete(active, m[1])
				}
			}
		case strings.HasPrefix(msg, "HTTP") && cell > 0 && len(peers) < 64:
			if p, ok := logPeer(msg); ok {
				peers[p] = true
			}
		case strings.HasPrefix(msg, "Current download rate:"):
			m := rate.FindStringSubmatch(msg)
			if m == nil || cell == 0 || len(active) != 1 || at.Sub(listAt) > 10*time.Minute || at.Sub(cacheAt) <= time.Minute {
				continue
			}
			flush(at)
			if at.Sub(lastRate) < 30*time.Second {
				continue
			}
			for _, start := range active {
				if at.Sub(start) < 20*time.Second {
					continue
				}
				v, err := strconv.ParseFloat(m[1], 64)
				if err == nil && v >= 0 && v <= 1e6 {
					pending, pendingAt = v, at
				}
			}
		}
	}
	flush(now)
	var best, latest Region
	for cell, h := range hist {
		r := Region{Cell: cell, Name: names[cell], Runs: len(h.runs), Seen: h.last}
		if cell == out.Latest && r.Seen.IsZero() {
			r.Seen = out.LatestAt
		}
		if len(h.runs) == 0 && cell != out.Latest {
			continue
		}
		medians := make([]float64, 0, len(h.runs))
		for _, v := range h.runs {
			r.Samples += len(v)
			medians = append(medians, median(v))
		}
		r.Median = median(medians)
		out.Regions = append(out.Regions, r)
	}
	slices.SortFunc(out.Regions, func(a, b Region) int {
		if a.Median > b.Median {
			return -1
		}
		if a.Median < b.Median {
			return 1
		}
		if d := b.Seen.Compare(a.Seen); d != 0 {
			return d
		}
		return a.Cell - b.Cell
	})
	for _, r := range out.Regions {
		if r.Samples < 2 || r.Median <= 0 {
			continue
		}
		if best.Cell == 0 {
			best = r
		}
		if r.Cell == out.Latest {
			latest = r
		}
	}
	if best.Cell == 0 {
		return out
	}
	// Hysteresis avoids suggesting a change for noise between two regions.
	if latest.Cell != 0 && best.Median*100 <= latest.Median*115 {
		best = latest
	}
	out.Target = best.Cell
	out.State = "ready"
	for p := range hist[best.Cell].peers {
		out.Peers = append(out.Peers, p)
	}
	slices.SortFunc(out.Peers, func(a, b Peer) int {
		if d := hist[best.Cell].peers[b].Compare(hist[best.Cell].peers[a]); d != 0 {
			return d
		}
		return strings.Compare(a.Host+"/"+a.Port+"/"+a.IP, b.Host+"/"+b.Port+"/"+b.IP)
	})
	out.Peers = out.Peers[:min(32, len(out.Peers))]
	return out
}

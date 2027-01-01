package services

import (
	"cmp"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
)

type clashPort string

func (p *clashPort) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		*p = clashPort(text)
		return nil
	}
	var number json.Number
	if err := json.Unmarshal(data, &number); err != nil {
		return err
	}
	*p = clashPort(number.String())
	return nil
}

type clashConnectionMetadata struct {
	Network         string    `json:"network"`
	SourceIP        string    `json:"sourceIP"`
	SourcePort      clashPort `json:"sourcePort"`
	DestinationIP   string    `json:"destinationIP"`
	DestinationPort clashPort `json:"destinationPort"`
	Host            string    `json:"host"`
	Process         string    `json:"process"`
	ProcessPath     string    `json:"processPath"`
}

type clashConnection struct {
	ID       string                  `json:"id"`
	Chains   []string                `json:"chains"`
	Metadata clashConnectionMetadata `json:"metadata"`
	Start    time.Time               `json:"start"`
	Upload   int64                   `json:"upload"`
	Download int64                   `json:"download"`
}

type clashConnectionSnapshot struct {
	Connections []clashConnection `json:"connections"`
}

type clashConnectionDetails struct {
	Process string
	Domain  string
}

func fetchClashConnections(ctx context.Context, config clashAPIConfig) []clashConnection {
	if strings.TrimSpace(config.Endpoint) == "" || strings.TrimSpace(config.Secret) == "" {
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+config.Endpoint+"/connections", nil)
	if err != nil {
		return nil
	}
	request.Header.Set("Authorization", "Bearer "+config.Secret)
	response, err := (&http.Client{Timeout: 650 * time.Millisecond}).Do(request)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	var snapshot clashConnectionSnapshot
	decoder := json.NewDecoder(response.Body)
	if err := decoder.Decode(&snapshot); err != nil {
		return nil
	}
	return snapshot.Connections
}

type clashMatch struct {
	coreIndex, clashIndex int
	score                 int
	distance              time.Duration
	byteDelta             uint64
}

func compareClashMatch(a, b clashMatch) int {
	if a.score != b.score {
		return cmp.Compare(b.score, a.score)
	}
	if a.distance != b.distance {
		return cmp.Compare(a.distance, b.distance)
	}
	// Input indices preserve the original core-first, Clash-second order on ties,
	// even when the time index visits candidates in a different order.
	return cmp.Or(cmp.Compare(a.byteDelta, b.byteDelta),
		cmp.Compare(a.coreIndex, b.coreIndex), cmp.Compare(a.clashIndex, b.clashIndex))
}

type clashCandidate struct {
	host, ip, network string
	details           clashConnectionDetails
	flow              *clashConnection
}

type clashIndex struct {
	candidates []clashCandidate
	byPort     map[string][]int
}

func indexClashConnections(clash []clashConnection) clashIndex {
	candidates := make([]clashCandidate, len(clash))
	byPort := make(map[string][]int)
	for j := range clash {
		m := clash[j].Metadata
		port := string(m.DestinationPort)
		if port == "" {
			continue
		}
		host := normalizeConnectionHost(m.Host)
		details := clashConnectionDetails{Process: clashProcessName(m), Domain: clashDomain(host)}
		if details == (clashConnectionDetails{}) {
			continue
		}
		candidates[j] = clashCandidate{
			host: host, ip: normalizeConnectionHost(m.DestinationIP),
			network: strings.ToLower(strings.TrimSpace(m.Network)), details: details, flow: &clash[j],
		}
		byPort[port] = append(byPort[port], j)
	}
	for _, ids := range byPort {
		slices.SortFunc(ids, func(a, b int) int { return clash[a].Start.Compare(clash[b].Start) })
	}
	return clashIndex{candidates, byPort}
}

func (index clashIndex) visit(i int, item *connectionTelemetry, yield func(clashMatch)) {
	const window = 8 * time.Second
	host, port := splitConnectionEndpoint(item.Target)
	ids := index.byPort[port]
	if len(ids) == 0 {
		return
	}
	host = normalizeConnectionHost(host)
	udp := strings.Contains(strings.ToLower(item.Protocol), "udp")
	earliest := item.StartedAt.Add(-window)
	first := sort.Search(len(ids), func(n int) bool { return !index.candidates[ids[n]].flow.Start.Before(earliest) })
	for _, j := range ids[first:] {
		c := &index.candidates[j]
		distance := c.flow.Start.Sub(item.StartedAt)
		if distance > window {
			break
		}
		if c.network != "" && (c.network == "udp") != udp {
			continue
		}
		distance = distance.Abs()
		score := 1
		switch {
		case host != "" && host == c.host:
			score = 3
		case host != "" && host == c.ip:
			score = 2
		case distance > 2*time.Second:
			// FakeIP and pre-resolved addresses allow a narrower time-only fallback.
			continue
		}
		yield(clashMatch{i, j, score, distance, connectionByteDelta(item, c.flow)})
	}
}

func matchClashConnections(core []connectionTelemetry, clash []clashConnection) map[uint64]clashConnectionDetails {
	result := make(map[uint64]clashConnectionDetails)
	if len(core) == 0 || len(clash) == 0 {
		return result
	}
	index := indexClashConnections(clash)
	if len(index.byPort) == 0 {
		return result
	}

	// A pair ranked first by both endpoints always wins the global greedy
	// assignment. Keep only those winners and the edges still in contention.
	bestCore := make([]clashMatch, len(core))
	bestClash := make([]clashMatch, len(clash))
	for i := range core {
		index.visit(i, &core[i], func(m clashMatch) {
			if compareClashMatch(m, bestCore[i]) < 0 {
				bestCore[i] = m
			}
			if compareClashMatch(m, bestClash[m.clashIndex]) < 0 {
				bestClash[m.clashIndex] = m
			}
		})
	}
	usedCore := make([]bool, len(core))
	usedClash := make([]bool, len(clash))
	matches := make([]clashMatch, 0, len(core))
	for i, m := range bestCore {
		if m.score > 0 && bestClash[m.clashIndex].coreIndex == i {
			usedCore[i], usedClash[m.clashIndex] = true, true
			matches = append(matches, m)
		}
	}
	for i, m := range bestCore {
		if m.score > 0 && !usedCore[i] {
			index.visit(i, &core[i], func(m clashMatch) {
				if !usedClash[m.clashIndex] {
					matches = append(matches, m)
				}
			})
		}
	}
	clear(usedCore)
	clear(usedClash)
	slices.SortFunc(matches, compareClashMatch)
	for _, match := range matches {
		if usedCore[match.coreIndex] || usedClash[match.clashIndex] {
			continue
		}
		usedCore[match.coreIndex] = true
		usedClash[match.clashIndex] = true
		result[core[match.coreIndex].ID] = index.candidates[match.clashIndex].details
	}
	return result
}

func connectionByteDelta(core *connectionTelemetry, clash *clashConnection) uint64 {
	return absoluteInt64Delta(core.BytesUp, clash.Upload) + absoluteInt64Delta(core.BytesDown, clash.Download)
}

func absoluteInt64Delta(left int64, right int64) uint64 {
	if left >= right {
		return uint64(left - right)
	}
	return uint64(right - left)
}

func normalizeConnectionHost(value string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(value), "[]"))
}

func clashDomain(normalizedHost string) string {
	value := strings.TrimSuffix(normalizedHost, ".")
	if value == "" || net.ParseIP(value) != nil {
		return ""
	}
	return value
}

func clashProcessName(metadata clashConnectionMetadata) string {
	value := strings.TrimSpace(metadata.ProcessPath)
	if value == "" {
		value = strings.TrimSpace(metadata.Process)
	}
	if value == "" {
		return ""
	}
	// sing-box appends the Windows account in parentheses, which can itself
	// contain a backslash. Strip it before extracting the executable name.
	if i := strings.LastIndex(value, " ("); i >= 4 && strings.EqualFold(value[i-4:i], ".exe") && strings.HasSuffix(value, ")") {
		value = value[:i]
	}
	name := path.Base(strings.ReplaceAll(value, `\`, "/"))
	if name == "." || name == "/" {
		return ""
	}
	return name
}

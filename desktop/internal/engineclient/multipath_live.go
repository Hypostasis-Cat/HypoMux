package engineclient

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

// Each route has one writer. Readers get a copy, never credentials or
// endpoint addresses. Use the local receipt clock for freshness.
type RouteMonitor struct {
	latest atomic.Pointer[routeReading]
}

type routeReading struct {
	at    time.Time
	paths []observe.GatewayTraffic
}

var errRouteReading = errors.New("invalid route monitor reading")

func (m *RouteMonitor) read(reader *bufio.Reader) error {
	line, err := reader.ReadSlice('\n')
	if err != nil {
		if err == io.EOF && len(line) > 0 {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	obj, err := jsonobject.Fields(line)
	var rows []json.RawMessage
	if err != nil || len(obj) != 1 || json.Unmarshal(obj["paths"], &rows) != nil || len(rows) == 0 || len(rows) > 16 {
		return errRouteReading
	}
	prev := m.latest.Load()
	if prev != nil && len(prev.paths) != len(rows) {
		return errRouteReading
	}
	next := &routeReading{at: time.Now(), paths: make([]observe.GatewayTraffic, len(rows))}
	counts := make(map[string]int)
	for i, row := range rows {
		fields, e := jsonobject.Fields(row)
		_, grouped := fields["server_id"]
		if e != nil || (!grouped && len(fields) != 7) || (grouped && len(fields) != 8) {
			return errRouteReading
		}
		for _, k := range []string{"if_index", "state", "up_bps", "down_bps", "rtt_ms", "tcp", "udp"} {
			v := fields[k]
			if len(v) == 0 || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
				return errRouteReading
			}
		}
		p := &next.paths[i]
		if json.Unmarshal(row, p) != nil || p.IfIndex < 1 || p.IfIndex > 1<<31-1 || p.RTTMS < 0 || p.RTTMS > 60000 ||
			p.TCP < 0 || p.TCP > 512 || p.UDP < 0 || p.UDP > 512 || p.TCP+p.UDP > 512 ||
			p.UpBPS > 1<<53-1 || p.DownBPS > 1<<53-1 || (prev != nil && (p.IfIndex != prev.paths[i].IfIndex || p.ServerID != prev.paths[i].ServerID)) ||
			grouped && !gatewayServerID.MatchString(p.ServerID) || i > 0 && grouped != (next.paths[0].ServerID != "") {
			return errRouteReading
		}
		counts[p.ServerID]++
		if len(counts) > 4 || counts[p.ServerID] > 4 {
			return errRouteReading
		}
		for _, other := range next.paths[:i] {
			if other.IfIndex == p.IfIndex && other.ServerID == p.ServerID {
				return errRouteReading
			}
		}
		switch p.State {
		case "active", "degraded":
			if p.TCP+p.UDP == 0 {
				return errRouteReading
			}
		case "idle", "connecting", "offline":
			if p.TCP+p.UDP != 0 || p.RTTMS != 0 {
				return errRouteReading
			}
		default:
			return errRouteReading
		}
	}
	m.latest.Store(next)
	return nil
}

func (m *RouteMonitor) Paths(id string, retired bool) []observe.GatewayPath {
	r := m.latest.Load()
	if r == nil {
		return nil
	}
	out := make([]observe.GatewayPath, len(r.paths))
	stale := time.Since(r.at) > 4*time.Second
	for i, p := range r.paths {
		if stale || retired {
			p = observe.GatewayTraffic{IfIndex: p.IfIndex, ServerID: p.ServerID, State: "stale"}
			if retired {
				p.State = "offline"
			}
		}
		out[i] = observe.GatewayPath{ExitID: id, SampledAt: r.at.UTC(), GatewayTraffic: p}
	}
	return out
}

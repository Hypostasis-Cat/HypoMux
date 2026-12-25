package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"maps"
	"os"
	"sync"
	"time"
)

type LinkUsage struct {
	DayBytes   int64     `json:"day_bytes"`
	MonthBytes int64     `json:"month_bytes"`
	Day        string    `json:"day"`
	Month      string    `json:"month"`
	Session    time.Time `json:"session,omitempty"`
	Last       int64     `json:"last,omitempty"`
}

func (u *LinkUsage) roll(now time.Time) {
	day, month := now.Format("2006-01-02"), now.Format("2006-01")
	if day > u.Day {
		u.Day = day
		u.DayBytes = 0
	}
	if month > u.Month {
		u.Month = month
		u.MonthBytes = 0
	}
}
func (u *LinkUsage) add(n int64) { u.DayBytes += n; u.MonthBytes += n }
func (u *LinkUsage) update(now, session time.Time, total int64) bool {
	if session.IsZero() || session.Before(u.Session) || total < 0 {
		return false
	}
	if !session.Equal(u.Session) {
		u.Last = 0
		u.Session = session
	}
	if total <= u.Last {
		return false
	}
	u.roll(now)
	u.add(total - u.Last)
	u.Last = total
	return true
}

type usageBook struct {
	mu    sync.Mutex
	path  string
	data  map[string]LinkUsage
	dirty bool
	saved time.Time
}

func (b *usageBook) loadLocked() error {
	if b.data != nil {
		return nil
	}
	v := map[string]LinkUsage{}
	data, err := os.ReadFile(b.path)
	if err == nil {
		if json.Unmarshal(data, &v) != nil || v == nil {
			return errors.New("用量记录损坏，未重置已用额度")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	b.data = v
	return nil
}
func (b *usageBook) saveLocked(force bool) error {
	if !b.dirty || !force && time.Since(b.saved) < 10*time.Second {
		return nil
	}
	data, err := json.Marshal(b.data)
	if err != nil {
		return err
	}
	if err = atomicWriteFile(b.path, data, 0600); err != nil {
		return err
	}
	b.dirty = false
	b.saved = time.Now()
	return nil
}
func (s *EngineService) LocalUsage() (map[string]LinkUsage, error) {
	b := &s.usage
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.loadLocked(); err != nil {
		return nil, err
	}
	out := maps.Clone(b.data)
	for id, v := range out {
		v.roll(time.Now())
		out[id] = v
	}
	return out, nil
}
func (s *EngineService) localPolicyPayload(p config.LocalPolicy, links []AdapterView, proxy bool) (map[string]any, error) {
	local := map[string]any{}
	if p.GameMode {
		local["game_mode"] = true
	}
	if p.DisableStartup {
		local["disable_startup"] = true
	}
	if p.ReuseRecent {
		local["reuse_recent"] = true
	}
	if proxy {
		local["sticky"] = p.Sticky
	} else {
		wire := map[string]map[string]int{}
		for i, a := range p.Apps {
			if a.Download > 0 || a.Upload > 0 {
				wire[fmt.Sprintf("app-%d", i)] = map[string]int{"download_kib": a.Download, "upload_kib": a.Upload}
			}
		}
		local["limits"] = wire
	}
	if len(p.Links) == 0 {
		return local, nil
	}
	used, err := s.LocalUsage()
	if err != nil {
		return nil, err
	}
	rules := map[string]map[string]any{}
	for _, l := range p.Links {
		for _, a := range links {
			if a.ID == l.ID {
				u := used[a.ID]
				rules[a.Name] = map[string]any{"role": l.Role, "reference_mbps": l.ReferenceMbps, "daily_mib": l.Daily, "monthly_mib": l.Monthly, "day_bytes": u.DayBytes, "month_bytes": u.MonthBytes}
			}
		}
	}
	local["links"] = rules
	return local, nil
}

func (s *EngineService) meterRuntime(start time.Time, rows []AdapterRuntime, force bool) error {
	if s.settings == nil {
		return nil
	}
	links := s.settings.UsageLinks()
	if len(links) == 0 {
		return nil
	}
	b := &s.usage
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.loadLocked(); err != nil {
		return err
	}
	now := time.Now()
	for _, link := range links {
		for _, a := range rows {
			if a.ID != link.ID {
				continue
			}
			u := b.data[link.ID]
			if u.update(now, start, a.BytesUp+a.BytesDown) {
				b.data[link.ID] = u
				b.dirty = true
			}
		}
	}
	return b.saveLocked(force)
}

func (s *EngineService) finalUsage(ctx context.Context) {
	if s.settings == nil || len(s.settings.UsageLinks()) == 0 {
		return
	}
	s.mu.Lock()
	links := append([]AdapterView(nil), s.runtimeBindings...)
	s.mu.Unlock()
	if len(links) == 0 {
		return
	}
	read, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	sample, err := sampleTelemetry(read, engineStatusResult{}, s.client.Request)
	var rows []AdapterRuntime
	if err == nil {
		for _, item := range sample.Adapters {
			for _, a := range links {
				if item.Name == a.Name {
					rows = append(rows, AdapterRuntime{ID: a.ID, BytesUp: item.BytesUp, BytesDown: item.BytesDown})
				}
			}
		}
	}
	if err := s.meterRuntime(sample.StartedAt, rows, true); err != nil && s.logs != nil {
		s.logs.RecordEvent("usage", "save_failed", nil)
	}
}

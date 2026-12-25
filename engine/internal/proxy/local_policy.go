package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

type LocalPolicy struct {
	GameMode       bool                `json:"game_mode,omitempty"`
	DisableStartup bool                `json:"disable_startup,omitempty"`
	ReuseRecent    bool                `json:"reuse_recent,omitempty"`
	Limits         map[string]AppLimit `json:"limits,omitempty"`
	Links          map[string]LinkRule `json:"links,omitempty"`
	Sticky         []string            `json:"sticky,omitempty"`
}
type AppLimit struct {
	Download int `json:"download_kib,omitempty"`
	Upload   int `json:"upload_kib,omitempty"`
}
type LinkRule struct {
	ReferenceMbps int    `json:"reference_mbps,omitempty"`
	Role          string `json:"role"`
	Daily         uint64 `json:"daily_mib,omitempty"`
	Monthly       uint64 `json:"monthly_mib,omitempty"`
	DayBytes      uint64 `json:"day_bytes,omitempty"`
	MonthBytes    uint64 `json:"month_bytes,omitempty"`
}

func (p LocalPolicy) validate() error {
	if len(p.Links) > 64 || len(p.Limits) > 32 || len(p.Sticky) > 128 {
		return errors.New("too many local policy entries")
	}
	for id, v := range p.Limits {
		if len(id) > 64 || id == "" || v.Download < 0 || v.Download > 1048576 || v.Upload < 0 || v.Upload > 1048576 {
			return fmt.Errorf("invalid application rate")
		}
	}
	for id, v := range p.Links {
		if id == "" || v.ReferenceMbps < 0 || v.ReferenceMbps > 1000000 || v.Role != "always" && v.Role != "busy" && v.Role != "backup" || v.Daily > 1<<30 || v.Monthly > 1<<30 {
			return fmt.Errorf("invalid link policy")
		}
	}
	return nil
}

// All channels, including explicit NIC listeners, use the same byte counters.
// Quotas are soft: the admission decision never terminates an established flow.
type policyLink struct {
	mu         sync.Mutex
	rule       LinkRule
	counters   *adapterCounters
	day, month int
	last       uint64
}

func (l *policyLink) allowed(now time.Time) bool { return l.exhausted(now) == "" }

func (l *policyLink) exhausted(now time.Time) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rule.Daily == 0 && l.rule.Monthly == 0 {
		return ""
	}
	if l.counters == nil {
		return "unavailable"
	}
	l.accountLocked(now)
	if l.rule.Monthly > 0 && l.rule.MonthBytes >= l.rule.Monthly<<20 {
		return "month"
	}
	if l.rule.Daily > 0 && l.rule.DayBytes >= l.rule.Daily<<20 {
		return "day"
	}
	return ""
}

func (l *policyLink) accountLocked(now time.Time) {
	month := now.Year()*12 + int(now.Month())
	day := month*32 + now.Day()
	if day > l.day {
		l.rule.DayBytes = 0
		l.day = day
	}
	if month > l.month {
		l.rule.MonthBytes = 0
		l.month = month
	}
	if l.counters == nil {
		return
	}
	n := l.counters.bytesDown.Load() + l.counters.bytesUp.Load()
	if n > l.last {
		l.rule.DayBytes += n - l.last
		l.rule.MonthBytes += n - l.last
		l.last = n
	}
}

type stickyEntry struct {
	key   bindingKey
	until time.Time
}

func (s *Server) initLocalPolicy() {
	p := s.config.Local
	s.limits = make(map[string]*appPacer, len(p.Limits))
	for id, v := range p.Limits {
		s.limits[id] = &appPacer{down: bytePacer{rate: v.Download * 1024}, up: bytePacer{rate: v.Upload * 1024}}
	}
	if len(p.Links) > 0 {
		now := time.Now()
		month := now.Year()*12 + int(now.Month())
		policies := map[string]*policyLink{}
		for name, v := range p.Links {
			policies[name] = &policyLink{rule: v, counters: s.registry.adapters[name], month: month, day: month*32 + now.Day()}
		}
		s.scheduler.links = policies
		for _, sch := range s.schedulers {
			sch.links = policies
			sch.explicit = sch != s.scheduler
		}
	}
	if len(p.Sticky) > 0 {
		s.scheduler.sticky = map[string]stickyEntry{}
		for _, host := range p.Sticky {
			if d := normalizeDomain(host); d != "" {
				s.scheduler.sticky[d] = stickyEntry{}
			}
		}
	}
}

// Apply budget exclusions before health tiers. Soft roles apply only to the
// shared pool, never to explicitly routed traffic. A busy-only link also
// serves as backup if the primary is excluded or unavailable.
func (s *scheduler) policyCandidates(excluded map[string]struct{}, domain string, standby map[string]string) []Adapter {
	if standby == nil {
		s.policyPoolSize = 0
	}
	now := time.Now()
	pool := s.adapters
	var allowed []Adapter
	for i, a := range pool {
		if l := s.links[a.Name]; l != nil && !l.allowed(now) {
			if standby != nil {
				standby[a.Name] = "quota"
			}
			if allowed == nil {
				allowed = make([]Adapter, 0, len(pool))
				allowed = append(allowed, pool[:i]...)
			}
			continue
		}
		if allowed != nil {
			allowed = append(allowed, a)
		}
	}
	if allowed != nil {
		pool = allowed
	}
	candidates := s.health.candidates(s.scratch, pool, excluded, domain)
	if s.explicit || len(candidates) < 2 {
		return candidates
	}
	primary, secondary, busy := false, false, true
	for _, a := range candidates {
		if l := s.links[a.Name]; l != nil {
			if l.rule.Role == "backup" {
				continue
			}
			if l.rule.Role == "busy" {
				secondary = true
				continue
			}
		}
		primary = true
		// One saturated interface is not enough if another eligible primary
		// can still take new connections without using an on-demand link.
		if busy && (s.performance == nil || !s.performance.busy(a)) {
			busy = false
		}
	}
	if !primary && !secondary {
		return candidates
	}
	filtered := candidates[:0]
	for _, a := range candidates {
		if l := s.links[a.Name]; l != nil && (l.rule.Role == "backup" || l.rule.Role == "busy" && primary && !busy) {
			if standby != nil {
				standby[a.Name] = l.rule.Role
			}
			continue
		}
		filtered = append(filtered, a)
	}
	// A permanently standby link must not turn every ordinary flow
	// into a constrained dial and disable adaptive learning. Exclusions
	// for health, address families or retries never redefine the pool.
	if standby == nil && len(candidates) == len(pool) {
		s.policyPoolSize = len(filtered)
	}
	return filtered
}
func (p *performanceTable) busy(a Adapter) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.links[performanceKey(a)]
	return l != nil && p.now().Before(l.busyUntil)
}
func (s *scheduler) remember(domain string, a Adapter) {
	if domain == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sticky[domain]; ok {
		s.sticky[domain] = stickyEntry{performanceKey(a), time.Now().Add(15 * time.Minute)}
	}
}

// A single paced queue per application and direction, shared by all SOCKS
// sessions. Reserving small quanta under one lock provides FIFO service
// without blocking the scheduler or the other direction.
type appPacer struct{ down, up bytePacer }
type bytePacer struct {
	mu      sync.Mutex
	rate    int
	next    time.Time
	changed chan struct{}
}

func (p *bytePacer) set(rate int) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	old := p.rate
	if rate != old {
		p.rate = rate
		p.next = time.Time{}
		if p.changed != nil {
			close(p.changed)
			p.changed = nil
		}
	}
	return old
}

type pacedWriter struct {
	ctx context.Context
	p   *bytePacer
	dst io.Writer
}

func (w pacedWriter) Write(b []byte) (int, error) {
	total := 0
	for len(b) > 0 {
		w.p.mu.Lock()
		if w.p.rate == 0 {
			w.p.mu.Unlock()
			n, err := w.dst.Write(b)
			return total + n, err
		}
		if w.p.changed == nil {
			w.p.changed = make(chan struct{})
		}
		changed := w.p.changed
		n := min(len(b), max(1, min(16<<10, w.p.rate/40)))
		now := time.Now()
		if now.After(w.p.next) {
			w.p.next = now
		}
		start := w.p.next
		w.p.next = start.Add(time.Duration(n) * time.Second / time.Duration(w.p.rate))
		w.p.mu.Unlock()
		if wait := time.Until(start); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-changed:
				timer.Stop()
				continue
			case <-w.ctx.Done():
				timer.Stop()
				return total, w.ctx.Err()
			}
		}
		if err := w.ctx.Err(); err != nil {
			return total, err
		}
		written, err := w.dst.Write(b[:n])
		total += written
		if err != nil {
			return total, err
		}
		if written != n {
			return total, io.ErrShortWrite
		}
		b = b[n:]
	}
	return total, nil
}

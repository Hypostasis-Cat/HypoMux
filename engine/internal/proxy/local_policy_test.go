package proxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

func TestLocalRolesQuotasAndStickiness(t *testing.T) {
	a := Adapter{Name: "a", SourceIP: "127.0.0.1", Weight: 1}
	b := Adapter{Name: "b", SourceIP: "127.0.0.2", Weight: 1}
	c := Adapter{Name: "c", SourceIP: "127.0.0.3", Weight: 1}
	server, err := New(Config{Adapters: []Adapter{a, b, c}, Local: LocalPolicy{Links: map[string]LinkRule{
		"a": {Role: "always", Daily: 1}, "b": {Role: "busy"}, "c": {Role: "backup", Monthly: 2},
	}, Sticky: []string{"auth.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	s := server.scheduler
	for range 5 {
		if x, ok := s.Select(nil); !ok || x.Name != "a" {
			t.Fatal("used standby too early")
		}
	}
	p := s.performance
	p.link(a).busyUntil = p.now().Add(time.Minute)
	if got := s.candidatesLocked(nil, ""); len(got) != 2 || got[1].Name != "b" {
		t.Fatal("on-demand link missing", got)
	}
	s.remember("auth.example", b)
	for range 5 {
		x, l, ok := s.acquireTCP(nil, "auth.example")
		if !ok || x.Name != "b" {
			t.Fatal("lost site binding", x)
		}
		l.finish()
	}
	x, l, ok := s.acquireTCP(map[string]struct{}{"b": {}}, "auth.example")
	l.finish()
	if !ok || x.Name != "a" {
		t.Fatal("sticky binding overrode exclusion")
	}
	server.registry.adapters["a"].bytesDown.Store(1 << 20)
	if x, ok := s.Select(nil); !ok || x.Name != "b" {
		t.Fatal("spent cap admitted", x)
	}
	if x, ok := s.Select(map[string]struct{}{"b": {}}); !ok || x.Name != "c" {
		t.Fatal("backup failed", x)
	}
	server.registry.adapters["c"].bytesUp.Store(2 << 20)
	if _, ok := s.Select(map[string]struct{}{"b": {}}); ok {
		t.Fatal("fallback bypassed cap")
	}
	explicit := newScheduler([]Adapter{c}, false)
	explicit.links = s.links
	explicit.explicit = true
	if _, ok := explicit.Select(nil); ok {
		t.Fatal("explicit channel bypassed cap")
	}
	if !s.links["c"].allowed(time.Now().AddDate(0, 2, 0)) {
		t.Fatal("month did not roll over")
	}
}

func TestLocalBackupDoesNotDisableElastic(t *testing.T) {
	adapters := []Adapter{{Name: "spare", SourceIP: "127.0.0.1"}, {Name: "a", SourceIP: "127.0.0.2"}, {Name: "b", SourceIP: "127.0.0.3"}}
	srv, err := New(Config{Adapters: adapters, Strategy: StrategyElastic, Local: LocalPolicy{Links: map[string]LinkRule{"spare": {Role: "backup"}}}})
	if err != nil {
		t.Fatal(err)
	}
	s := srv.scheduler
	_, l, _ := s.acquireTCP(nil, "")
	defer l.finish()
	if l.slot == nil || len(s.performance.allocation.keys) != 2 {
		t.Fatal("standby prevented learning")
	}
	snap := s.performanceSnapshot()
	if snap.Links[0].AllocationShare != 0 || snap.Links[1].AllocationShare != 0.5 {
		t.Fatal(snap)
	}
	_, retry, _ := s.acquireTCP(map[string]struct{}{"a": {}}, "")
	defer retry.finish()
	if retry.slot != nil || len(s.performance.allocation.keys) != 2 {
		t.Fatal("retry changed learning pool")
	}
}

func TestTaggedSOCKSLimits(t *testing.T) {
	limit := &appPacer{down: bytePacer{rate: 1000}}
	s := Server{limits: map[string]*appPacer{"app-1": limit}}
	for _, tc := range []struct {
		tag, pass string
		want      *appPacer
	}{{"app-1", "local-rate", limit}, {"app-2", "local-rate", nil}, {"app-1", "invalid", nil}} {
		b := bytes.NewBuffer([]byte{1, byte(len(tc.tag))})
		b.WriteString(tc.tag)
		b.WriteByte(byte(len(tc.pass)))
		b.WriteString(tc.pass)
		if s.readAppTag(bufio.NewReader(b)) != tc.want {
			t.Fatal(tc.tag)
		}
	}
}

func TestSharedAppPacing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	limit := bytePacer{rate: 1024 * 1024}
	w := pacedWriter{ctx, &limit, io.Discard}
	start := time.Now()
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			n, e := w.Write(make([]byte, 16<<10))
			if n != 16<<10 || e != nil {
				t.Errorf("write %d %v", n, e)
			}
		})
	}
	wg.Wait()
	if elapsed := time.Since(start); elapsed < 280*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("shared cap: %v", elapsed)
	}
	cancel()
	if _, err := w.Write([]byte{1}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

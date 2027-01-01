package proxy

import (
	"testing"
	"time"
)

func TestLocalCombinedQuota(t *testing.T) {
	srv, err := New(Config{Adapters: []Adapter{{Name: "a", SourceIP: "127.0.0.1"}}, Local: LocalPolicy{Links: map[string]LinkRule{"a": {Role: "always", Daily: 3, Monthly: 5}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer stopServer(t, srv)
	now := time.Now()
	n := &UsageNotice{StartedAt: srv.StartedAt().Add(-time.Second), Date: now.Format("2006-01-02"), Links: map[string]string{"a": "day"}}
	update := SchedulingConfig{Exhausted: n}
	if srv.NoteExhaustion(update) == nil {
		t.Fatal("old session")
	}
	n.StartedAt = srv.StartedAt()
	n.Links["absent"] = "month"
	if srv.NoteExhaustion(update) == nil {
		t.Fatal("unknown adapter")
	}
	if _, ok := srv.scheduler.Select(nil); !ok {
		t.Fatal("partial update")
	}
	delete(n.Links, "absent")
	if srv.NoteExhaustion(SchedulingConfig{Exhausted: n, Suspended: true}) == nil {
		t.Fatal("accepted a quota notice mixed with pool suspension")
	}
	if _, ok := srv.scheduler.Select(nil); !ok {
		t.Fatal("invalid notice changed the live quota")
	}
	srv.registry.adapters["a"].bytesDown.Store(2 << 20)
	for range 2 {
		if err := srv.NoteExhaustion(update); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := srv.scheduler.Select(nil); ok {
		t.Fatal("ignored combined cap")
	}
	if srv.Snapshot(false).Adapters[0].Quota != "day" {
		t.Fatal("no acknowledgement")
	}
	if !srv.scheduler.links["a"].allowed(now.AddDate(0, 0, 1)) {
		t.Fatal("did not reopen after midnight")
	}
}

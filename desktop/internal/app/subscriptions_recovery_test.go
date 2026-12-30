package app

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/subscription"
)

func TestRuleSetOfflineCleanup(t *testing.T) {
	s, a := auditRuleSetService(t)
	links := []adapters.View{{ID: "home", Selected: true, Operational: true}}
	s.adapters = inventoryFunc(func() ([]adapters.View, error) { return links, nil })
	a.Outbound = "nic_home"
	b := a
	b.ID = "two"
	if _, err := s.Save([]routing.RuleSet{a, b}); err != nil {
		t.Fatal(err)
	}
	links = nil
	a.Disabled = true
	if _, err := s.Save([]routing.RuleSet{a, b}); err != nil {
		t.Fatal(err)
	}
	a.Disabled = false
	if _, err := s.Save([]routing.RuleSet{a, b}); err == nil {
		t.Fatal("reactivated missing exit")
	}
	if _, err := s.Save([]routing.RuleSet{b}); err != nil {
		t.Fatal(err)
	}
	b.Outbound = "direct"
	if _, err := s.Save([]routing.RuleSet{b}); err != nil {
		t.Fatal(err)
	}
}

func TestRuleSetRecoverTwoLostCaches(t *testing.T) {
	s, a := auditRuleSetService(t)
	b := a
	b.ID = "two"
	b.Name = "two"
	b.URL = "https://example.test/two"
	if _, err := s.Save([]routing.RuleSet{a, b}); err != nil {
		t.Fatal(err)
	}
	for _, set := range []routing.RuleSet{a, b} {
		if _, err := s.Update(set.ID); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := s.publisher.WritePlan(nil, s.Snapshot().Sets, []string{"direct", "aggregation"}, "auto", nil)
	if err != nil {
		t.Fatal(err)
	}
	before := watchedContents(t, plan)
	for _, set := range []routing.RuleSet{a, b} {
		if err := os.Remove(routing.SourcePath(s.publisher.Directory(), set)); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.Snapshot().CacheIssues) != 2 {
		t.Fatal("missing warning")
	}
	s.fetch = func(_ context.Context, set routing.RuleSet) (subscription.Result, error) {
		return subscription.Result{Body: []byte("payload: [" + set.ID + ".example]")}, nil
	}
	if _, err := s.Update(a.ID); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, watchedContents(t, plan)) || len(s.Snapshot().CacheIssues) != 1 {
		t.Fatal("partial publication")
	}
	if _, err := s.Update(b.ID); err != nil {
		t.Fatal(err)
	}
	if len(s.Snapshot().CacheIssues) != 0 {
		t.Fatal("unexpected warning")
	}
	for _, set := range []routing.RuleSet{a, b} {
		_, path := routing.BindingPath(s.publisher.Directory(), set)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rules, err := routing.DecodeSource(data)
		if err != nil || rules[0]["domain"][0] != set.ID+".example" {
			t.Fatal(rules, err)
		}
	}
	if _, err := NewRouting(s.settings, s.adapters, s.publisher).Save([]routing.Rule{{MatchType: "domain", Value: "manual.example", Outbound: "direct"}}); err != nil {
		t.Fatal(err)
	}
}

func TestRuleSetScheduledAndUnchanged(t *testing.T) {
	s, a := auditRuleSetService(t)
	now := int64(10000)
	s.now = func() time.Time { return time.Unix(now, 0) }
	s.RefreshDue(t.Context())
	if !s.Snapshot().Sets[0].PendingDownload {
		t.Fatal("default subscription fetched in background")
	}
	rev := s.Snapshot().Revision
	a.IntervalHours = 1
	a.ManualFirst = true
	if _, err := s.Save([]routing.RuleSet{a}); err != nil || s.Snapshot().Revision == rev {
		t.Fatal(err)
	}
	s.RefreshDue(t.Context())
	start := s.Snapshot()
	if start.Sets[0].UpdatedAt != 10000 || !start.Sets[0].ManualFirst {
		t.Fatal(start)
	}
	if _, err := s.publisher.WritePlan(nil, start.Sets, []string{"direct"}, "off", nil); err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.fetch = func(_ context.Context, set routing.RuleSet) (subscription.Result, error) {
		calls++
		if calls == 1 {
			return subscription.Result{}, errors.New("failed")
		}
		return subscription.Result{NotModified: true}, nil
	}
	now += 3599
	s.RefreshDue(t.Context())
	if calls != 0 {
		t.Fatal("too soon")
	}
	now++
	s.RefreshDue(t.Context())
	failed := s.Snapshot().Sets[0]
	if failed.LastError == "" || failed.CheckedAt != now || failed.LastSuccessAt != 10000 || failed.UpdatedAt != 10000 {
		t.Fatal(failed)
	}
	now += 3600
	s.RefreshDue(t.Context())
	ok := s.Snapshot()
	if ok.Revision != start.Revision || ok.Sets[0].LastError != "" || ok.Sets[0].UpdatedAt != 10000 || ok.Sets[0].LastSuccessAt != now {
		t.Fatal(ok)
	}
	// A stale receipt must not skip repair of a damaged watched file.
	_, path := routing.BindingPath(s.publisher.Directory(), a)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(a.ID); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatal("stale watch", err)
	}
	a.Disabled = true
	if _, err := s.Save([]routing.RuleSet{a}); err != nil {
		t.Fatal(err)
	}
	now += 7200
	s.RefreshDue(t.Context())
	if calls != 3 {
		t.Fatal("updated disabled subscription", calls)
	}
	if restart, reason := s.publisher.RestartRequirement(nil, s.Snapshot().Sets); restart {
		t.Fatal(reason)
	}
}

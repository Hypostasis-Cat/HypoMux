package app

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/subscription"
)

type inventoryFunc func() ([]adapters.View, error)

func (f inventoryFunc) List() ([]adapters.View, error) { return f() }

func TestSubscriptionSourceIdentitySurvivesRestartAndRejectsABA(t *testing.T) {
	for _, remove := range []bool{true, false} {
		name := "url"
		if remove {
			name = "delete"
		}
		t.Run(name, func(t *testing.T) {
			service, set := auditRuleSetService(t)
			if _, err := service.Update(set.ID); err != nil {
				t.Fatal(err)
			}
			start := service.Snapshot()
			if _, err := service.publisher.WritePlan(nil, start.Sets, []string{"direct"}, "off", nil); err != nil {
				t.Fatal(err)
			}
			_, watched := routing.BindingPath(service.publisher.Directory(), set)
			checkWatched := func(want string) {
				t.Helper()
				data, err := os.ReadFile(watched)
				if err != nil || strings.Contains(string(data), "old.example") != (want == "old") || strings.Contains(string(data), "new.example") != (want == "new") {
					t.Fatalf("wanted %s, got %s %v", want, data, err)
				}
			}
			checkWatched("old")
			service.fetch = func(context.Context, routing.RuleSet) (subscription.Result, error) {
				var other []routing.RuleSet
				if !remove {
					changed := set
					changed.URL = "https://example.test/other"
					other = []routing.RuleSet{changed}
				}
				if _, err := service.Save(other); err != nil {
					t.Fatal(err)
				}
				if _, err := service.Save(start.Sets); err != nil {
					t.Fatal(err)
				}
				return subscription.Result{Body: []byte("payload:\n  - stale.example\n")}, nil
			}
			if _, err := service.Refresh(t.Context(), set.ID, start.Revision); err == nil {
				t.Fatal("accepted old response after ABA")
			}
			checkWatched("none")
			after := service.Snapshot()
			if after.Revision == start.Revision || len(after.Sets) != 1 || !after.Sets[0].PendingDownload || after.Sets[0].ETag != "" || after.Sets[0].EntryCount != 0 || after.Sets[0].ContentSHA256 != "" {
				t.Fatal("stale source carried over", after)
			}
			// Even a leftover source with the same ID is unusable after reopening.
			reloaded := NewRuleSets(config.New(), service.adapters, testPublisher())
			if entries, err := reloaded.Entries(set.ID, "", 0, 100); err != nil || entries.Downloaded {
				t.Fatal(entries, err)
			}
			if _, err := reloaded.SaveChecked(nil, start.Revision); !errors.Is(err, config.ErrRoutingChanged) {
				t.Fatal("accepted stale save", err)
			}
			reloaded.fetch = func(_ context.Context, current routing.RuleSet) (subscription.Result, error) {
				if current.ETag != "" || current.LastModified != "" {
					t.Fatal("reused old conditionals")
				}
				return subscription.Result{Body: []byte("payload:\n  - new.example\n")}, nil
			}
			if _, err := reloaded.Update(set.ID); err != nil {
				t.Fatal(err)
			}
			checkWatched("new")
			if entries, err := reloaded.Entries(set.ID, "new.example", 0, 100); err != nil || !entries.Downloaded || entries.Total != 1 {
				t.Fatal(entries, err)
			}
		})
	}
}

func TestSubscriptionPauseCancelsTheDownloadAndPermitsExplicitRetry(t *testing.T) {
	s, set := auditRuleSetService(t)
	original := s.fetch
	before := s.Snapshot()
	started := make(chan struct{})
	s.fetch = func(ctx context.Context, _ routing.RuleSet) (subscription.Result, error) {
		close(started)
		<-ctx.Done()
		return subscription.Result{}, ctx.Err()
	}
	done := make(chan error, 1)
	go func() { _, err := s.Refresh(t.Context(), set.ID, before.Revision); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("download never started")
	}
	if _, err := s.Update(set.ID); err == nil {
		t.Fatal("overlapping updates accepted")
	}
	s.Pause()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pause left download active")
	}
	if _, err := s.Update(set.ID); err == nil {
		t.Fatal("maintenance admitted update")
	}
	if !reflect.DeepEqual(before, s.Snapshot()) {
		t.Fatal("cancelled transfer overwrote ingestion status")
	}
	s.fetch = original
	s.Resume()
	if _, err := s.Update(set.ID); err != nil {
		t.Fatal(err)
	}
}

func TestManualRevisionCanonicalizesEmptyLists(t *testing.T) {
	empty := config.RoutingState{Rules: []routing.Rule{}, Order: []string{}}
	if routingRevision(empty) != routingRevision(config.RoutingState{}) {
		t.Fatal("empty lists invalidate an unrelated draft")
	}
}

func TestIndependentDraftsAndCompetingSaves(t *testing.T) {
	st := config.Open(t.TempDir(), config.Autostart{})
	pub := rulepublish.New(t.TempDir(), nil)
	idle := inventoryFunc(func() ([]adapters.View, error) { return nil, nil })
	sets := NewRuleSets(st, idle, pub)
	routes := NewRouting(st, idle, pub)
	initial, err := routes.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	original := sets.Snapshot()
	first, err := sets.SaveChecked([]routing.RuleSet{{Name: "A", URL: "https://a.example/list", Outbound: "direct"}}, original.Revision)
	if err != nil {
		t.Fatal(err)
	}
	rule := routing.Rule{Value: "one.exe", MatchType: routing.MatchProcess, Outbound: "direct"}
	manual, err := routes.SaveOrderedChecked([]routing.Rule{rule}, initial.MatchOrder, initial.Revision)
	if err != nil || manual.Revision == initial.Revision {
		t.Fatal(manual, err)
	}
	first.Sets[0].Disabled = true
	if _, err := sets.SaveChecked(first.Sets, first.Revision); err != nil {
		t.Fatal("manual edit invalidated independent subscription", err)
	}

	// Both validations observe one version. Only the first publication wins.
	entered := make(chan struct{}, 2)
	proceed := make(chan struct{})
	routes.adapters = inventoryFunc(func() ([]adapters.View, error) { entered <- struct{}{}; <-proceed; return nil, nil })
	done := make(chan error, 2)
	for _, name := range []string{"two.exe", "three.exe"} {
		go func() {
			next := rule
			next.Value = name
			_, err := routes.SaveOrderedChecked([]routing.Rule{next}, manual.MatchOrder, manual.Revision)
			done <- err
		}()
	}
	for range 2 {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			close(proceed)
			t.Fatal("validation blocked by another draft")
		}
	}
	close(proceed)
	a, b := <-done, <-done
	if (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), config.ErrRoutingChanged) {
		t.Fatalf("expected one version conflict, got %v, %v", a, b)
	}
	current := st.Routing()
	if len(current.Rules) != 1 || current.Rules[0].Value == rule.Value || len(current.Sets) != 1 || !current.Sets[0].Disabled {
		t.Fatal(current)
	}
}

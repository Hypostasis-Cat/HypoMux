package app

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/subscription"
)

func auditRuleSetService(t *testing.T) (*RuleSets, routing.RuleSet) {
	t.Helper()
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	service := NewRuleSets(settings, services.NewAdapterService(settings), testPublisher())
	set := routing.RuleSet{ID: "one", Name: "One", URL: "https://example.com/rules", Outbound: "direct"}
	if _, err := service.Save([]routing.RuleSet{set}); err != nil {
		t.Fatal(err)
	}
	service.fetch = func(context.Context, routing.RuleSet) (subscription.Result, error) {
		return subscription.Result{Body: []byte("payload:\n  - old.example\n"), ETag: "v1"}, nil
	}
	return service, set
}

func TestRuleSetUpdateRechecksEditsAfterDownload(t *testing.T) {
	for _, change := range []string{"disable", "delete", "url", "failed-delete"} {
		t.Run(change, func(t *testing.T) {
			service, set := auditRuleSetService(t)
			service.fetch = func(context.Context, routing.RuleSet) (subscription.Result, error) {
				next := []routing.RuleSet{set}
				switch change {
				case "disable":
					next[0].Disabled = true
					next[0].Priority = 90
				case "url":
					next[0].URL = "https://example.com/new"
				default:
					next = nil
				}
				if _, err := service.Save(next); err != nil {
					t.Fatal(err)
				}
				if change == "failed-delete" {
					return subscription.Result{}, errors.New("download failed")
				}
				return subscription.Result{Body: []byte("payload:\n  - new.example\n")}, nil
			}
			_, err := service.Update(set.ID)
			got := service.Snapshot().Sets
			if change == "disable" {
				if err != nil || len(got) != 1 || !got[0].Disabled || got[0].Priority != 90 || got[0].EntryCount != 1 {
					t.Fatalf("lost edit: %v %+v", err, got)
				}
			} else {
				if err == nil {
					t.Fatal("stale download accepted")
				}
				if change == "url" {
					if len(got) != 1 || got[0].URL != "https://example.com/new" || got[0].EntryCount != 0 {
						t.Fatalf("lost URL edit: %+v", got)
					}
				} else if len(got) != 0 {
					t.Fatalf("resurrected deleted set: %+v", got)
				}
			}
		})
	}
}

func TestRuleSetDamagedCacheRecoveredByUnconditionalDownload(t *testing.T) {
	service, set := auditRuleSetService(t)
	list, err := service.Update(set.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.publisher.WritePlan(nil, list, []string{"direct", "aggregation"}, "auto", nil); err != nil {
		t.Fatal(err)
	}
	path := routing.SourcePath(service.publisher.Directory(), set)
	if err := os.WriteFile(path, []byte(`{"version":3,"rules":[{"domain":"other.test"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Entries(set.ID, "", 0, 5); err == nil {
		t.Fatal("preview accepted mismatched digest")
	}
	service.fetch = func(_ context.Context, req routing.RuleSet) (subscription.Result, error) {
		if req.ETag != "" || req.LastModified != "" {
			t.Fatal("conditional request on a damaged cache")
		}
		return subscription.Result{Body: []byte("payload:\n  - repaired.test\n"), ETag: "v2"}, nil
	}
	updated, err := service.Update(set.ID)
	if err != nil || updated[0].ETag != "v2" {
		t.Fatal(updated, err)
	}
	result, err := service.Entries(set.ID, "", 0, 5)
	if err != nil || len(result.Entries) != 1 || result.Entries[0].Value != "repaired.test" {
		t.Fatal(result, err)
	}
	_, watched := routing.BindingPath(service.publisher.Directory(), set)
	data, err := os.ReadFile(watched)
	if err != nil || !strings.Contains(string(data), "repaired.test") {
		t.Fatal("watch file did not recover", err)
	}
}

func TestRuleSetSavePreservesLatestIngestionStatus(t *testing.T) {
	service, set := auditRuleSetService(t)
	if _, err := service.Update(set.ID); err != nil {
		t.Fatal(err)
	}
	set.Disabled = true // Stale frontend row still has no ingestion metadata.
	saved, err := service.Save([]routing.RuleSet{set})
	if err != nil {
		t.Fatal(err)
	}
	if saved[0].ETag != "v1" || saved[0].EntryCount != 1 || !saved[0].Disabled {
		t.Fatalf("lost status: %+v", saved)
	}
}

func TestRuleSetUpdateRestoresSourceAndWatchedFilesOnCommitFailure(t *testing.T) {
	for _, initial := range []bool{false, true} {
		t.Run(map[bool]string{false: "first-download", true: "existing-cache"}[initial], func(t *testing.T) {
			service, set := auditRuleSetService(t)
			if initial {
				if _, err := service.Update(set.ID); err != nil {
					t.Fatal(err)
				}
			}
			plan, err := service.publisher.WritePlan(nil, service.Snapshot().Sets, []string{"direct", "aggregation"}, "auto", nil)
			if err != nil {
				t.Fatal(err)
			}

			before := watchedContents(t, plan)
			source := routing.SourcePath(testPublisher().Directory(), set)
			sourceBefore, _ := os.ReadFile(source)
			statusBefore := service.Snapshot().Sets
			// An existing directory cannot be atomically replaced with settings JSON.
			blockProfile(t, service.settings)
			service.fetch = func(context.Context, routing.RuleSet) (subscription.Result, error) {
				return subscription.Result{Body: []byte("payload:\n  - new.example\n")}, nil
			}
			if _, err := service.Update(set.ID); err == nil {
				t.Fatal("commit failure not reported")
			}
			sourceAfter, readErr := os.ReadFile(source)
			if !initial && !errors.Is(readErr, os.ErrNotExist) {
				t.Fatalf("failed first download left source: %v", readErr)
			}
			if string(sourceAfter) != string(sourceBefore) {
				t.Fatal("source was not rolled back")
			}
			if !reflect.DeepEqual(before, watchedContents(t, plan)) {
				t.Fatal("watched rules changed after failure")
			}
			if !reflect.DeepEqual(statusBefore, service.Snapshot().Sets) {
				t.Fatal("settings changed after failure")
			}
		})
	}
}

func TestRuleSetMissingCacheDisablesConditionalFetch(t *testing.T) {
	service, set := auditRuleSetService(t)
	if _, err := service.Update(set.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(routing.SourcePath(testPublisher().Directory(), set)); err != nil {
		t.Fatal(err)
	}
	service.fetch = func(_ context.Context, requested routing.RuleSet) (subscription.Result, error) {
		if requested.ETag != "" || requested.LastModified != "" {
			t.Fatal("sent validators for missing payload")
		}
		return subscription.Result{Body: []byte("payload:\n  - restored.example\n")}, nil
	}
	if _, err := service.Update(set.ID); err != nil {
		t.Fatal(err)
	}
	entries, err := service.Entries(set.ID, "restored", 0, 100)
	if err != nil || entries.Total != 1 {
		t.Fatalf("cache not restored: %+v %v", entries, err)
	}
}

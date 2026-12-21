package config

import (
	"errors"
	"os"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestPreferenceReadsDoNotWaitForAutostartOrExposeUncommittedState(t *testing.T) {
	for _, failWrite := range []bool{false, true} {
		name := "success"
		if failWrite {
			name = "disk failure"
		}
		t.Run(name, func(t *testing.T) {
			var registered atomic.Bool
			started := make(chan struct{})
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			hooks := Autostart{
				Enabled: func() (bool, error) { return registered.Load(), nil },
				Set: func(next bool) error {
					registered.Store(next)
					if next {
						close(started)
						<-release
					}
					return nil
				},
			}
			s := Open(t.TempDir(), hooks)
			before, version := s.Read()
			done := make(chan error, 1)
			go func() { _, err := s.SetAutostart(true); done <- err }()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("writer did not reach callback")
			}
			// Inject after the disk precheck so compensation is exercised.
			if failWrite {
				if err := os.Mkdir(s.ConfigPath(), 0700); err != nil {
					t.Fatal(err)
				}
			}
			read := make(chan bool, 1)
			go func() {
				profile, current := s.Read()
				read <- current == version && reflect.DeepEqual(before, profile) && !s.Current().Autostart && !s.Get().Autostart && !s.Cached().Autostart && s.Observation().Mode == before.Mode
			}()
			select {
			case ok := <-read:
				if !ok {
					t.Fatal("intermediate registry value leaked")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("registry callback blocked readers")
			}
			unblock()
			if err := <-done; (err != nil) != failWrite {
				t.Fatal(err)
			}
			if s.Current().Autostart == failWrite || registered.Load() == failWrite || (s.Revisions() == version) != failWrite {
				t.Fatal("registry, version and disk do not agree")
			}
		})
	}
}

func TestRoutingCommitValidatesItsReadSetAndOwnsSnapshots(t *testing.T) {
	s := Open(t.TempDir(), Autostart{})
	draft := s.Routing()
	draft.Rules = []routing.Rule{{MatchType: "process", Value: "app.exe", Outbound: "direct"}}
	draft.Sets = []routing.RuleSet{{ID: "id", Name: "Test", URL: "https://example.test/list", Outbound: "direct"}}
	draft.Order = []string{"process", "domain", "ip"}
	if _, err := s.UpdateFields(Settings{Language: "en"}, []string{"language"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitRouting(&draft); err != nil {
		t.Fatal(err)
	}
	draft.Rules[0].Value = "modified"
	draft.Sets[0].Name = "renamed"
	draft.Order[0] = "ip"
	read := s.Routing()
	read.Rules[0].Value = "also modified"
	s.Subscriptions().Sets[0].ID = "replaced"
	if got := s.Cached(); got.Language != "en" || got.RoutingRules[0].Value != "app.exe" || got.RoutingMatchOrder[0] != "process" || got.RuleSets[0].Name != "Test" || got.RuleSets[0].ID != "id" {
		t.Fatalf("aliased or lost committed fields: %+v", got)
	}
	if err := s.UpdateSelectedAdapters([]string{"nic1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitRouting(&read); !errors.Is(err, ErrRoutingChanged) {
		t.Fatal("stale exit permissions accepted", err)
	}
}

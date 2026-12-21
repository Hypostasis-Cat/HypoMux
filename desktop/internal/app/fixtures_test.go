package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

func testPublisher() *rulepublish.Publisher {
	return rulepublish.New(storage.Directory(), nil)
}

func (s *RuleSets) Save(sets []routing.RuleSet) ([]routing.RuleSet, error) {
	next, err := s.SaveChecked(sets, s.Snapshot().Revision)
	return next.Sets, err
}

func (s *RuleSets) Update(id string) ([]routing.RuleSet, error) {
	next, err := s.Refresh(context.Background(), id, s.Snapshot().Revision)
	return next.Sets, err
}

func storeSets(store *config.Store, sets []routing.RuleSet) error {
	state := store.Routing()
	state.Sets = sets
	return store.CommitRouting(&state)
}

func watchedContents(t *testing.T, plan routing.Plan) map[string]string {
	t.Helper()
	content := map[string]string{}
	for _, item := range plan.Definitions {
		path := item.(map[string]any)["path"].(string)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		content[path] = string(data)
	}
	return content
}

func blockProfile(t *testing.T, store *config.Store) {
	t.Helper()
	path := store.ConfigPath()
	if err := os.Rename(path, filepath.Join(filepath.Dir(path), "saved.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
}

// Fixtures use the same checked entry points as clients. Older rule backups
// without an explicit match order retain their individual priority values.
func (s *Routing) SaveOrdered(rules []routing.Rule, order []string) (routing.Snapshot, error) {
	return s.SaveOrderedChecked(rules, order, routingRevision(s.settings.Routing()))
}
func (s *Routing) Save(rules []routing.Rule) (routing.Snapshot, error) {
	state := s.settings.Routing()
	if routing.ValidMatchOrder(state.Order) {
		return s.SaveOrderedChecked(rules, state.Order, routingRevision(state))
	}
	return s.save(state, rules)
}

package services

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
)

func testProfile(t *testing.T, profile config.Profile) *config.Store {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "settings.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	store := config.Open(dir, config.Autostart{})
	if err = store.StartupError(); err != nil {
		t.Fatal(err)
	}
	return store
}

func blockProfileWrite(t *testing.T, store *config.Store) {
	t.Helper()
	path := store.ConfigPath()
	if _, err := os.Stat(path); err == nil {
		if err := os.Rename(path, path+".saved"); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
}

func testPublisher() *rulepublish.Publisher {
	return rulepublish.New(settingsDirectory(), nil)
}

func refreshRules(rules []routing.Rule, sets []routing.RuleSet) error {
	return refreshWithCommit(rules, sets, func() error { return nil })
}

func refreshWithCommit(rules []routing.Rule, sets []routing.RuleSet, commit func() error) error {
	_, err := testPublisher().Commit(rules, sets, nil, func() error { return nil }, commit)
	return err
}

func testBinding(set routing.RuleSet) (string, string) {
	return routing.BindingPath(testPublisher().Directory(), set)
}

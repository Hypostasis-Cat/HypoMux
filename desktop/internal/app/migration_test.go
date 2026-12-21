package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/subscription"
)

func TestMigrationRestoresSubscriptionsAfterRestartAndCleanup(t *testing.T) {
	for _, scenario := range []string{"restore", "bad-backup", "failed-commit", "reused-id"} {
		t.Run(scenario, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("USERPROFILE", home)
			t.Setenv("HOME", home)
			service, set := auditRuleSetService(t)
			store, p := service.settings, service.publisher
			if _, err := store.UpdateFields(config.Settings{Language: "en", UpdateChannel: "preview", DisableExternalControl: true}, []string{"language", "update_channel", "disable_external_control"}); err != nil {
				t.Fatal(err)
			}
			updated, err := service.Update(set.ID)
			if err != nil {
				t.Fatal(err)
			}
			updated[0].Disabled = true
			if _, err := service.Save(updated); err != nil {
				t.Fatal(err)
			}
			source := routing.SourcePath(p.Directory(), set)
			baseline, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			legacy := filepath.Join(home, ".hypomux", "config.json")
			if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(legacy, []byte(`{"socks_port":14521}`), 0600); err != nil {
				t.Fatal(err)
			}
			err = p.WithMigration(func(cache *rulepublish.MigrationCache) error {
				_, err := store.MigrateLegacy(nil, cache)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if cfg := store.Cached(); cfg.SOCKSPort != 14521 || cfg.Language != "en" || cfg.UpdateChannel != "preview" || !cfg.DisableExternalControl {
				t.Fatal("migration reset preferences", cfg)
			}
			if _, err = p.WritePlan(nil, store.Cached().RuleSets, []string{"direct"}, "auto", nil); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(source); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("expected live orphan cleanup", err)
			}
			if scenario == "reused-id" || scenario == "failed-commit" {
				set.URL = "https://example.test/later"
				set.Disabled = false
				if _, err := service.Save([]routing.RuleSet{set}); err != nil {
					t.Fatal(err)
				}
				service.fetch = func(context.Context, routing.RuleSet) (subscription.Result, error) {
					return subscription.Result{Body: []byte("payload:\n  - later.example\n")}, nil
				}
				if _, err := service.Update(set.ID); err != nil {
					t.Fatal(err)
				}
			}
			store = config.New()
			if store.StartupError() != nil || !store.MigrationStatus().Applied {
				t.Fatal(store.StartupError())
			}
			if scenario == "bad-backup" {
				if err := os.WriteFile(store.MigrationStatus().BackupPath+".00.source.json", []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "failed-commit" {
				blockProfile(t, store)
			}
			err = p.WithMigration(func(cache *rulepublish.MigrationCache) error {
				_, err := store.RollbackLegacyMigration(nil, cache)
				return err
			})
			after, readErr := os.ReadFile(source)
			switch scenario {
			case "failed-commit", "bad-backup":
				if err == nil || !store.MigrationStatus().Applied || store.Cached().SOCKSPort != 14521 {
					t.Fatal("rollback was not rejected", err)
				}
				if scenario == "failed-commit" && !strings.Contains(string(after), "later.example") {
					t.Fatal("lost current payload on failed rollback")
				}
				if scenario == "bad-backup" && !errors.Is(readErr, os.ErrNotExist) {
					t.Fatal("damaged source restored")
				}
			default:
				if err != nil || readErr != nil || !bytes.Equal(after, baseline) {
					t.Fatal("source not restored", err, readErr)
				}
				reopened := config.New()
				got := reopened.Cached()
				if reopened.StartupError() != nil || reopened.MigrationStatus().Applied || len(got.RuleSets) != 1 || !got.RuleSets[0].Disabled || got.RuleSets[0].ContentSHA256 != routing.Digest(baseline) {
					t.Fatal("wrong restored status", got.RuleSets)
				}
				if _, err := p.ReadSource(got.RuleSets[0]); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

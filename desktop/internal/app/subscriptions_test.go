package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/subscription"
)

func TestRuleSetServiceUpdateNormalizesAndPublishes(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	adapters := services.NewAdapterService(settings)
	payload := "payload:\n  - '+.steamcommunity.com'\n"
	serverBody := payload
	var conditional string
	service := NewRuleSets(settings, adapters, testPublisher())
	service.fetch = func(_ context.Context, set routing.RuleSet) (subscription.Result, error) {
		if set.ETag == conditional && conditional != "" {
			return subscription.Result{NotModified: true, ETag: conditional}, nil
		}
		if serverBody == "" {
			return subscription.Result{}, errors.New("订阅服务器返回状态码 500")
		}
		return subscription.Result{Body: []byte(serverBody), ETag: "etag-1"}, nil
	}
	if _, err := service.Save([]routing.RuleSet{{
		ID: "steam-id", Name: "Steam", URL: "https://rules.example.test/steam.yaml",
		Outbound: "direct", Priority: 20,
	}}); err != nil {
		t.Fatal(err)
	}

	list, err := service.Update("steam-id")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("list = %d entries", len(list))
	}
	updated := list[0]
	if updated.EntryCount != 2 || updated.Format != routing.RuleSetFormatClashProvider ||
		updated.LastError != "" || updated.ETag != "etag-1" || updated.UpdatedAt == 0 {
		t.Fatalf("ingestion status incomplete: %#v", updated)
	}
	sourcePath := routing.SourcePath(testPublisher().Directory(), updated)
	if data, err := os.ReadFile(sourcePath); err != nil || !strings.Contains(string(data), "steamcommunity.com") {
		t.Fatalf("payload not published: %v %s", err, sourcePath)
	}

	// A failed refetch must keep the previously published payload routing and
	// only move the error message.
	serverBody = ""
	if _, err := service.Update("steam-id"); err == nil {
		t.Fatal("failed refetch did not report an error")
	}
	list = service.Snapshot().Sets
	if list[0].LastError == "" || list[0].EntryCount != 2 {
		t.Fatalf("failure handling wrong: %#v", list[0])
	}
	if _, err := os.Stat(sourcePath); err != nil {
		t.Fatalf("published payload vanished after a failed update: %v", err)
	}

	// A conditional not-modified response refreshes the timestamp without work.
	serverBody = payload
	conditional = "etag-1"
	if _, err := service.Update("steam-id"); err != nil {
		t.Fatal(err)
	}
	list = service.Snapshot().Sets
	if list[0].LastError != "" || list[0].ETag != "etag-1" {
		t.Fatalf("not-modified handling wrong: %#v", list[0])
	}
}

func TestRuleSetServiceSaveValidatesAndPersists(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	service := NewRuleSets(settings, services.NewAdapterService(settings), testPublisher())
	if _, err := service.Save([]routing.RuleSet{{
		Name: "Steam", URL: "http://rules.example.test/steam.yaml", Outbound: "direct",
	}}); err == nil {
		t.Fatal("cleartext URL accepted")
	}
	list, err := service.Save([]routing.RuleSet{{
		ID: "", Name: " Steam ", URL: " https://rules.example.test/steam.yaml ", Outbound: "aggregation",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID == "" || list[0].Name != "Steam" {
		t.Fatalf("normalized save = %#v", list)
	}
	reloaded := config.New().Get().RuleSets
	if len(reloaded) != 1 || reloaded[0].ID != list[0].ID {
		t.Fatalf("rule sets did not persist: %#v", reloaded)
	}
}

func TestRuleSetServiceListSerializesEmptyListAsArray(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	service := NewRuleSets(settings, services.NewAdapterService(settings), testPublisher())
	list := service.Snapshot().Sets
	if list == nil {
		t.Fatal("List returned a nil slice")
	}
	data, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "[]" {
		t.Fatalf("empty list serialized as %s, want []", data)
	}
}

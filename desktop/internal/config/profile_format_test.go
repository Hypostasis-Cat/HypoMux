package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestUnversionedProfileRoundTripsToCurrentFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	data := []byte(`{"language":"en","system_proxy_takeover":false,"selected_adapter_ids":["abc","abc"],"routing_rules":[{"match_type":"ip","value":"2001:db8::1","outbound":"direct"}]}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir, Autostart{})
	if err := s.StartupError(); err != nil {
		t.Fatal(err)
	}
	p := s.Cached()
	if p.RoutingRules[0].Value != "2001:db8::1/128" || p.SystemProxyTakeover || len(p.SelectedAdapterIDs) != 1 || p.Language != "en" {
		t.Fatal(p)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(data, after) {
		t.Fatal("read rewrote legacy file", err)
	}
	if _, err := s.UpdateFields(Settings{CloseToTray: true}, []string{"close_to_tray"}); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".before-v1-" + profileDigest(data)[:16])
	if err != nil || !bytes.Equal(backup, data) {
		t.Fatal("lost original snapshot", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var disk profileFile
	if err := json.Unmarshal(after, &disk); err != nil || disk.Format != profileFormat || disk.Version != profileVersion || disk.Revisions.Preferences != 1 {
		t.Fatal("missing format or revision", err)
	}
	next := Open(dir, Autostart{})
	if next.StartupError() != nil || next.Revisions() != s.Revisions() || next.Cached().RoutingRules[0] != p.RoutingRules[0] {
		t.Fatal("reload lost profile", next.StartupError())
	}
}

func TestInvalidProfileNeverReplacedByAnUnrelatedEdit(t *testing.T) {
	for name, input := range map[string]string{
		"duplicate":          `{"strict_route":true,"strict_route":false}`,
		"unicode-case-alias": `{"socks_port":10800,"socKs_port":19190}`,
		"ambiguous-version":  `{"profile_format":"hypomux-profile","profile_version":999,"PROFILE_VERSION":1}`,
		"case-shifted":       `{"PROFILE_FORMAT":"future","PROFILE_VERSION":999}`,
		"future":             `{"profile_format":"hypomux-profile","profile_version":999}`,
		"foreign":            `{"profile_format":"unknown","profile_version":1}`,
		"partial":            `{"profile_format":"hypomux-profile"}`,
		"null-version":       `{"profile_version":null}`,
		"ports":              `{"socks_port":12000,"http_port":12000}`,
		"mode":               `{"mode":"unknown"}`,
		"strategy":           `{"strategy":"unknown"}`,
		"order":              `{"routing_match_order":["ip","ip","process"]}`,
		"outbound":           `{"routing_rules":[{"match_type":"ip","value":"2001:db8::","outbound":"nic_bad\ncard"}]}`,
		"subscription":       `{"rule_sets":[{"id":"x","name":"x","url":"http://example.test/foo","outbound":"direct"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			if err := os.WriteFile(path, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			s := Open(dir, Autostart{})
			if s.StartupError() == nil || s.StartupErrorPath() != path {
				t.Fatal("accepted invalid input")
			}
			if _, err := s.UpdateFields(Settings{Language: "en"}, []string{"language"}); err == nil {
				t.Fatal("saved settings after failed load")
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != input {
				t.Fatal("input was replaced", err)
			}
		})
	}
}

func TestCommitStartAndRoutingRejectInvalidDomainValues(t *testing.T) {
	s := Open(t.TempDir(), Autostart{})
	version := s.Revisions()
	if err := s.CommitStart(version, "unknown"); err == nil {
		t.Fatal("saved invalid mode")
	}
	draft := s.Routing()
	draft.Rules = []routing.Rule{{MatchType: "ip", Value: "300.300.300.300", Outbound: "direct"}}
	if err := s.CommitRouting(&draft); err == nil || s.Revisions() != version {
		t.Fatal("saved invalid manual rule", err)
	}
}

func TestMixedCaseFieldsKeepExplicitFalse(t *testing.T) {
	profile, err := decodeProfile([]byte(`{"System_Proxy_Takeover":false,"Hide_Virtual_Adapters":false}`))
	if err != nil || profile.SystemProxyTakeover || profile.HideVirtualAdapters {
		t.Fatal(profile, err)
	}
}

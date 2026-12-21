package rulepublish

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func directorySnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	content := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		content[entry.Name()] = string(data)
	}
	return content
}

func TestWritePlanRechecksAfterPublicationBeforeCleaningOrphans(t *testing.T) {
	dir := t.TempDir()
	p := New(dir, nil)
	if _, err := p.WritePlan(nil, nil, []string{"aggregation", "direct"}, "off", nil); err != nil {
		t.Fatal(err)
	}
	// A fresh source may have been saved after startup read the profile.
	path := routing.SourcePath(p.Directory(), routing.RuleSet{ID: "retain"})
	if err := os.WriteFile(path, []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	before := directorySnapshot(t, p.Directory())
	writes := 0
	conflict := errors.New("plan changed")
	p = New(dir, func(path string, data []byte, mode os.FileMode) error {
		writes++
		return ReplaceFile(path, data, mode)
	})
	recheck := func() error {
		if writes > 0 {
			return conflict
		}
		return nil
	}
	rules := []routing.Rule{{MatchType: routing.MatchDomain, Value: "changed.example", Outbound: "direct"}}
	if _, err := p.WritePlan(rules, nil, []string{"direct", "nic_new"}, "off", recheck); !errors.Is(err, conflict) || writes == 0 {
		t.Fatal(writes, err)
	}
	if !reflect.DeepEqual(directorySnapshot(t, p.Directory()), before) {
		t.Fatal("stale startup replaced the live manifest, files or orphan")
	}
	writes = 0
	if _, err := p.WritePlan(rules, nil, []string{"direct"}, "off", func() error { return conflict }); !errors.Is(err, conflict) || writes != 0 {
		t.Fatal("published a known stale plan")
	}
}

func TestCommitReportsOnlyChangedWatchedFiles(t *testing.T) {
	p := New(t.TempDir(), nil)
	ok := func() error { return nil }
	rules := []routing.Rule{{MatchType: routing.MatchDomain, Value: "a.example", Outbound: "direct"}}
	if changed, err := p.Commit(rules, nil, nil, ok, ok); err != nil || changed {
		t.Fatal("no manifest", changed, err)
	}
	if _, err := p.WritePlan(nil, nil, []string{"direct"}, "auto", nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if changed, err := p.Commit(rules, nil, nil, ok, ok); err != nil || changed != want {
			t.Fatalf("change=%t, want %t, err=%v", changed, want, err)
		}
	}
	data, _, err := routing.EncodeSource([]routing.SourceRule{{"domain": {"test.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	set := routing.RuleSet{ID: "external", Name: "external", Outbound: "direct", ContentSHA256: routing.Digest(data)}
	source := &Source{Set: set, Data: data}
	if changed, err := p.Commit(rules, []routing.RuleSet{set}, source, ok, ok); err != nil || changed {
		t.Fatal("unwatched source", changed, err)
	}
	if _, err := p.Commit(nil, nil, source, ok, func() error { t.Fatal("accepted source for removed set"); return nil }); err == nil {
		t.Fatal("missing set")
	}
}

func TestPublicationRejectsDamagedAndMissingConditionalSources(t *testing.T) {
	p := New(t.TempDir(), nil)
	set := routing.RuleSet{ID: "sub", Name: "Sub", URL: "https://example.test/list", Outbound: "direct"}
	data, _, err := routing.EncodeSource([]routing.SourceRule{{"domain": []string{"target.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	set.ContentSHA256 = routing.Digest(data)
	source := &Source{Set: set, Data: data}
	ok := func() error { return nil }
	if _, err = p.Commit(nil, []routing.RuleSet{set}, source, ok, ok); err != nil {
		t.Fatal(err)
	}
	plan, err := p.WritePlan(nil, []routing.RuleSet{set}, []string{"direct"}, "off", nil)
	if err != nil || !plan.UsesFakeIP {
		t.Fatal(plan, err)
	}
	path := routing.SourcePath(p.Directory(), set)
	for _, missing := range []bool{false, true} {
		if missing {
			err = os.Remove(path)
		} else {
			err = os.WriteFile(path, []byte("{}"), 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
		before := directorySnapshot(t, p.Directory())
		if _, err = p.Commit(nil, []routing.RuleSet{set}, &Source{Set: set, NotModified: true}, ok, func() error { t.Fatal("committed invalid cache"); return nil }); err == nil {
			t.Fatal("accepted corrupted conditional cache")
		}
		if _, err = p.WritePlan(nil, []routing.RuleSet{set}, []string{"direct"}, "off", nil); err == nil {
			t.Fatal("silently started with unavailable subscription")
		}
		if !reflect.DeepEqual(before, directorySnapshot(t, p.Directory())) {
			t.Fatal("invalid cache disturbed existing plan")
		}
		if _, err = p.Commit(nil, []routing.RuleSet{set}, source, ok, ok); err != nil {
			t.Fatal("cannot repair cache", err)
		}
	}
}

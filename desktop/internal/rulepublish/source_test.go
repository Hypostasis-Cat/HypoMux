package rulepublish

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestPublishExternalRuleSetSourceSkipsUnchangedContent(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	set := routing.RuleSet{ID: "steam-id", Name: "Steam", Outbound: "direct"}
	payload, _, err := routing.EncodeSource([]routing.SourceRule{
		{"domain_suffix": []string{".steamcommunity.com"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	p := New(t.TempDir(), func(path string, data []byte, mode os.FileMode) error { writes++; return ReplaceFile(path, data, mode) })
	directory := p.Directory()
	set.ContentSHA256 = routing.Digest(payload)
	commit := func() error {
		_, err := p.Commit(nil, []routing.RuleSet{set}, &Source{Set: set, Data: payload}, func() error { return nil }, func() error { return nil })
		return err
	}
	if err := commit(); err != nil {
		t.Fatal(err)
	}
	path := routing.SourcePath(directory, set)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := commit(); err != nil {
		t.Fatal(err)
	}
	again, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if writes != 1 || !again.ModTime().Equal(info.ModTime()) {
		t.Fatal("unchanged subscription rewrote the payload")
	}
}

func TestRuleSetSourcePathStaysBesideWatchedFile(t *testing.T) {
	set := routing.RuleSet{ID: "steam-id"}
	const id = "89a46fb6b4b1ca66"
	tag, watched := routing.BindingPath("dir", set)
	source := routing.SourcePath("dir", set)
	if tag != "hypomux-ext-"+id || watched != filepath.Join("dir", "ext-"+id+".json") || source != filepath.Join("dir", "ext-"+id+".source.json") {
		t.Fatalf("persisted file identity changed: tag=%q watched=%q source=%q", tag, watched, source)
	}
}

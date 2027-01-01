package config

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
)

func TestLanguageFollowsWindowsUntilSaved(t *testing.T) {
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	s := Open(dir, Autostart{})
	system := platform.DefaultLanguage()
	if (system != "zh" && system != "en") || s.Cached().Language != system {
		t.Fatalf("unexpected initial language %q, system %q", s.Cached().Language, system)
	}
	for _, lang := range []string{"en", "zh"} {
		if _, err := s.UpdateFields(Settings{Language: lang}, []string{"language"}); err != nil {
			t.Fatal(err)
		}
		s = Open(dir, Autostart{})
		if s.StartupError() != nil || s.Cached().Language != lang {
			t.Fatalf("lost saved language %q, got %q (%v)", lang, s.Cached().Language, s.StartupError())
		}
	}
}

func TestLanguageCompatibility(t *testing.T) {
	for _, lang := range []string{"zh", "en", "invalid", ""} {
		data := []byte(`{"language":"` + lang + `"}`)
		want := lang
		if lang == "" || lang == "invalid" {
			want = platform.DefaultLanguage()
		}
		profile, err := decodeProfile(data)
		if err != nil || profile.Language != want {
			t.Errorf("profile %q got %q (%v)", lang, profile.Language, err)
		}
		legacy, err := DecodeLegacy(data)
		if err != nil || legacy.Language != want {
			t.Errorf("legacy %q got %q (%v)", lang, legacy.Language, err)
		}
	}
}

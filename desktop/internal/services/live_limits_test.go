package services

import (
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"testing"
)

func TestLocalLiveRateChanges(t *testing.T) {
	old := config.LocalPolicy{Apps: []config.LocalApp{{Process: "music.exe"}, {Process: "video.exe", Port: 443, Download: 256}}}
	next := old.Clone()
	next.Apps[1].Download = 0
	next.Apps[1].Upload = 512
	edits, err := liveRateChanges(old, next)
	if err != nil || len(edits) != 1 || edits["app-1"]["upload_kib"] != 512 || edits["app-1"]["download_kib"] != 0 || next.Apps[1].Download != 0 {
		t.Fatal(edits, err)
	}
	for _, edit := range []func(*config.LocalPolicy){
		func(p *config.LocalPolicy) { p.Apps[0].Download = 23 },
		func(p *config.LocalPolicy) { p.Apps[1].Process = "replacement.exe" },
		func(p *config.LocalPolicy) { p.Apps[1].Port = 0 },
		func(p *config.LocalPolicy) { p.Apps = p.Apps[1:] },
		func(p *config.LocalPolicy) { p.OnlyApps = true },
		func(p *config.LocalPolicy) { p.Sticky = []string{"api.example"} },
		func(p *config.LocalPolicy) { p.Links = []config.LocalLink{{ID: "a", Role: "backup"}} },
	} {
		modified := next.Clone()
		edit(&modified)
		if _, err := liveRateChanges(old, modified); err == nil {
			t.Fatalf("accepted %+v", modified)
		}
	}
}

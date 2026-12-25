package services

import (
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalReferenceFollowsStableLinkID(t *testing.T) {
	s := &EngineService{}
	s.usage.path = filepath.Join(t.TempDir(), "usage.json")
	policy := config.LocalPolicy{Links: []config.LocalLink{{ID: "A", Role: "always", ReferenceMbps: 250}, {ID: "B", Role: "always", ReferenceMbps: 4}}}
	for _, mode := range []bool{false, true} {
		payload, err := s.localPolicyPayload(policy, []AdapterView{{ID: "B", Name: "hotspot"}, {ID: "A", Name: "wired"}}, mode)
		if err != nil {
			t.Fatal(err)
		}
		links := payload["links"].(map[string]map[string]any)
		if links["wired"]["reference_mbps"] != 250 || links["hotspot"]["reference_mbps"] != 4 {
			t.Fatal(links)
		}
	}
}

func TestLocalReuseRecentIsOptIn(t *testing.T) {
	service := &EngineService{}
	recent := config.LocalPolicy{ReuseRecent: true, DisableStartup: true}
	if recent.Empty() || recent.Equal(config.LocalPolicy{}) {
		t.Fatal("option not persisted")
	}
	for _, proxy := range []bool{false, true} {
		wire, err := service.localPolicyPayload(recent, nil, proxy)
		if err != nil || wire["reuse_recent"] != true || wire["disable_startup"] != true {
			t.Fatal(wire, err)
		}
		off, err := service.localPolicyPayload(config.LocalPolicy{}, nil, proxy)
		if err != nil || off["reuse_recent"] != nil {
			t.Fatal(off, err)
		}
	}
}
func TestLocalUsageClockAndSampleIsolation(t *testing.T) {
	now := time.Date(2026, 1, 31, 23, 58, 0, 0, time.Local)
	var u LinkUsage
	u.update(now, now, 100)
	u.update(now, now, 100)
	u.update(now, now, 50)
	u.update(now, now, 140)
	if u.DayBytes != 140 || u.MonthBytes != 140 {
		t.Fatal(u)
	}
	later := now.Add(4 * time.Minute)
	u.update(later, now, 170)
	u.update(later, later, 40)
	u.update(later, now, 245)
	if u.DayBytes != 70 || u.MonthBytes != 70 {
		t.Fatal(u)
	}
}
func TestLocalUsageChargesRetriesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	meter := &meteredTransport{book: &usageBook{path: path}, link: config.LocalLink{ID: "a", Daily: 1}}
	if err := meter.record(1<<20, false); err != nil {
		t.Fatal(err)
	}
	meter.book = &usageBook{path: path}
	if meter.record(0, true) == nil {
		t.Fatal("forgot cap after restart")
	}
	meter.link.ID = "b"
	if err := meter.record(0, true); err != nil {
		t.Fatal("charged another interface")
	}
}

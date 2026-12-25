package config

import "testing"

func TestLocalPolicyRoundTripAndValidation(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := New()
	p := LocalPolicy{ReuseRecent: true, OnlyApps: true, Apps: []LocalApp{{Process: "steam.exe", Port: 443, Download: 4000}}, Sticky: []string{"login.example.net"}, Links: []LocalLink{{ID: "guid", Role: "backup", Daily: 2048, ReferenceMbps: 100}}}
	_, rev := s.Read()
	saved, err := s.UpdateFields(Settings{Local: p}, []string{"local_policy"})
	if err != nil {
		t.Fatal(err)
	}
	saved.Local.Apps[0].Download = 0
	if !s.Cached().Local.Equal(p) || !New().Cached().Local.Equal(p) || s.Revisions().SamePlan(rev, "tun") {
		t.Fatal("local policy not durable / aliased")
	}
	if p.Validate("reject") == nil {
		t.Fatal("overrode default reject")
	}
	for _, bad := range []int{-1, 1000001} {
		q := p.Clone()
		q.Links[0].ReferenceMbps = bad
		if err := q.Validate("aggregation"); err == nil {
			t.Fatal("accepted invalid rate", bad)
		}
	}
	p.Apps[0].Port = 99999
	if _, err = s.UpdateFields(Settings{Local: p}, []string{"local_policy"}); err == nil {
		t.Fatal("invalid port accepted")
	}
}

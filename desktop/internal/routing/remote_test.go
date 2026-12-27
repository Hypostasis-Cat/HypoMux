package routing

import "testing"

func TestRemoteRuleScopeValidation(t *testing.T) {
	const exit, target = "remote_x", "203.0.113.1:443"
	for _, r := range []Rule{
		{MatchType: MatchProcess, Value: "example.exe", Outbound: exit},
		{MatchType: MatchDomain, Value: "example.org", Outbound: exit},
		{MatchType: MatchDomain, Value: "example.org", Outbound: "direct", RemoteTarget: target},
		{MatchType: MatchIP, Value: "203.0.113.2", Outbound: exit, RemoteTarget: target},
		{MatchType: MatchDomain, Value: "example.org", Outbound: exit, RemoteTarget: "203.0.113.1:0443"},
		{MatchType: MatchProcess, Value: "test.exe", Outbound: exit, RemoteTarget: "203.0.113.1:53"},
	} {
		if _, err := NormalizeStrict([]Rule{r}); err == nil {
			t.Fatal("invalid pin", r)
		}
	}
	a := Rule{MatchType: MatchDomain, Value: "example.org", Outbound: exit, RemoteTarget: target}
	b := a
	b.RemoteTarget = "203.0.113.1:8443"
	if _, err := NormalizeStrict([]Rule{a, b}); err == nil {
		t.Fatal("conflicting pins collapsed")
	}
	for _, field := range []string{`null`, `""`, `123`, `"203.0.113.1:443","Remote_Target":"203.0.113.1:8443"`} {
		if _, err := ParseJSON([]byte(`[{"match_type":"ip","value":"203.0.113.1","outbound":"remote_x","remote_target":` + field + `}]`)); err == nil {
			t.Fatal("malformed pin treated as legacy IP rule", field)
		}
	}
}

func TestDualScopeNeverInherited(t *testing.T) {
	for _, value := range []string{"::/0", "2400:3200::1", "2400:3200::/48", "1.1.1.1"} {
		r := Rule{MatchType: MatchIP, Value: value, RemoteTarget: DualTarget, Outbound: "remote_x"}
		if !Validate(r, nil, nil, map[string]string{"remote_x": DualTarget}).Valid ||
			Validate(r, nil, nil, map[string]string{"remote_x": PublicTarget}).Valid {
			t.Fatal(r)
		}
		r.RemoteTarget = PublicTarget
		if Validate(r, nil, nil, map[string]string{"remote_x": DualTarget}).Valid {
			t.Fatal("inherited grant", r)
		}
	}
}

func TestPublicTargetRequiresExplicitIPv4Scope(t *testing.T) {
	targets := map[string]string{"remote_x": PublicTarget}
	for _, tc := range []struct {
		value, target string
		valid         bool
	}{
		{"0.0.0.0/0", PublicTarget, true},
		{"9.9.9.9", PublicTarget, true},
		{"9.9.9.9", "", false},
		{"9.9.9.9", "9.9.9.9:443", false},
		{"9.9.9.9/16", "", false},
		{"::/0", PublicTarget, false},
		{"2001:db8::1", PublicTarget, false},
	} {
		r := Rule{MatchType: MatchIP, Value: tc.value, RemoteTarget: tc.target, Outbound: "remote_x"}
		if v := Validate(r, nil, nil, targets); v.Valid != tc.valid {
			t.Fatalf("unexpected binding for %+v: %+v", tc, v)
		}
	}
}

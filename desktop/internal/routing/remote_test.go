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

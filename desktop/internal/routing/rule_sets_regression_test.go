package routing

import (
	"testing"
)

func TestSubscriptionsRejectInvalidRegexAndAcceptScalar(t *testing.T) {
	for _, body := range []string{`{"version":3,"rules":[{"domain_regex":["["]}]}`, "payload:\n  - 'DOMAIN-REGEX,['\n"} {
		if _, err := ParseSubscription([]byte(body)); err == nil {
			t.Fatal("invalid regex accepted")
		}
	}
	parsed, err := ParseSubscription([]byte(`{"version":3,"rules":[{"domain":"example.com"}]}`))
	if err != nil || parsed.Entries != 1 {
		t.Fatalf("scalar source rejected: %+v %v", parsed, err)
	}
}

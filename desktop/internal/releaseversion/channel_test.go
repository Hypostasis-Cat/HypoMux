package releaseversion

import (
	"fmt"
	"testing"
)

func TestCheckChannelAdvance(t *testing.T) {
	manifest := func(version, notes string) []byte {
		return fmt.Appendf(nil, `{"version":%q,"notes":%q}`, version, notes)
	}
	for _, test := range []struct {
		name, release, current, candidate, notes string
		ok                                       bool
	}{
		{"newer stable", "2.10.0", "2.9.0", "2.10.0", "new", true},
		{"older stable", "2.9.0", "2.10.0", "2.9.0", "old", false},
		{"RC follows beta", "3.0.0-rc.1", "3.0.0-beta.12", "3.0.0-rc.1", "new", true},
		{"older preview", "3.0.0-beta.9", "3.0.0-beta.10", "3.0.0-beta.9", "old", false},
		{"same bytes", "2.9.0", "2.9.0", "2.9.0", "published", true},
		{"same version new bytes", "2.9.0", "2.9.0", "2.9.0", "changed", false},
		{"wrong channel", "3.0.0", "3.0.0-beta.9", "3.0.0", "new", false},
		{"wrong candidate", "3.0.0", "2.9.0", "3.0.1", "new", false},
		{"invalid current", "3.0.0", "unknown", "3.0.0", "new", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			version, err := Parse(test.release)
			if err != nil {
				t.Fatal(err)
			}
			err = CheckChannelAdvance(version, manifest(test.current, "published"), manifest(test.candidate, test.notes))
			if (err == nil) != test.ok {
				t.Fatalf("want allow=%t, got %v", test.ok, err)
			}
		})
	}
}

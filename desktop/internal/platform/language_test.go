package platform

import "testing"

func TestDisplayLanguage(t *testing.T) {
	for _, tc := range []struct {
		tags []string
		want string
	}{
		{[]string{"zh", "de"}, "zh"},
		{[]string{"zh-Hans-CN"}, "zh"},
		{[]string{"zh-Hant-TW"}, "zh"},
		{[]string{"", "ZH_HK"}, "zh"},
		{[]string{"en-IN", "zh-CN"}, "en"},
		{[]string{"hi-IN", "zh-TW"}, "en"},
		{[]string{"zhx"}, "en"},
		{nil, ""},
	} {
		if got := displayLanguage(tc.tags); got != tc.want {
			t.Errorf("displayLanguage(%v) = %q, want %q", tc.tags, got, tc.want)
		}
	}
}

package hotspot

import (
	"strings"
	"testing"
)

func TestHotspotConfigValidation(t *testing.T) {
	valid := Config{SSID: "HypoMux 手机", Password: "safe-'$`password", Band: "auto"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		config Config
	}{
		{"blank", Config{SSID: "  ", Password: valid.Password, Band: "auto"}},
		{"ssid_bytes", Config{SSID: strings.Repeat("网", 11), Password: valid.Password, Band: "auto"}},
		{"ssid_newline", Config{SSID: "a\nb", Password: valid.Password, Band: "auto"}},
		{"short_password", Config{SSID: "a", Password: "1234567", Band: "auto"}},
		{"unicode_password", Config{SSID: "a", Password: "密码12345678", Band: "auto"}},
		{"band", Config{SSID: "a", Password: valid.Password, Band: "6"}},
		{"adapter_name", Config{SSID: "a", Password: valid.Password, Band: "auto", AdapterID: "Wi-Fi"}},
		{"adapter_script", Config{SSID: "a", Password: valid.Password, Band: "auto", AdapterID: "'; throw 'bad"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.config.Validate() == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
	for _, id := range []string{"00000000-0000-0000-0000-000000000001", "{00000000-0000-0000-0000-000000000001}"} {
		config := valid
		config.AdapterID = id
		if err := config.Validate(); err != nil {
			t.Fatal("valid hotspot adapter rejected", err)
		}
	}
}

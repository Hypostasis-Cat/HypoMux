package control

import (
	"errors"
	"testing"
)

func TestIPv6AddressSetupErrorClassifierDoesNotTreatTimeoutAsWFP(t *testing.T) {
	for _, message := range []string{
		"set ipv6 address: Element not found",
		"sing-box: ipv6 interface address element not found",
	} {
		if !isIPv6AddressSetupError(errors.New(message)) {
			t.Fatalf("expected IPv6 setup error: %q", message)
		}
	}
	for _, message := range []string{
		"ordinary upstream timeout",
		"set ipv4 address: Element not found",
		"WFP strict route filter rejected",
	} {
		if isIPv6AddressSetupError(errors.New(message)) {
			t.Fatalf("unexpected IPv6 setup classification: %q", message)
		}
	}
}

func TestStaleTunAdapterErrorClassificationIsNarrow(t *testing.T) {
	for _, message := range []string{
		"create adapter: Cannot create a file when that file already exists.",
		"create adapter failed | open existing adapter: Element not found.",
		"stale HypoMux-Tun device still exists: SWD\\WINTUN\\123",
	} {
		if !isStaleTunAdapterError(errors.New(message)) {
			t.Fatalf("stale adapter error was not recognized: %q", message)
		}
	}
	for _, message := range []string{
		"ordinary upstream timeout",
		"set ipv6 address: Element not found",
		"WFP strict route filter rejected",
	} {
		if isStaleTunAdapterError(errors.New(message)) {
			t.Fatalf("unrelated error was classified as stale adapter: %q", message)
		}
	}
}

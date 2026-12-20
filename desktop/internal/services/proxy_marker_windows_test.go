//go:build windows

package services

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDamagedProxyJournalIsQuarantinedWithoutRegistryAccess(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	for _, data := range []string{"null", "{}", "{", `{"version":2,"state":"active","owned_server":"http=127.0.0.1:123;https=127.0.0.1:123;socks=127.0.0.1:124"}`} {
		if _, err := decodeProxyMarker([]byte(data)); err == nil {
			t.Fatalf("accepted incomplete journal: %s", data)
		}
	}
	snap := proxySnapshot{Version: 2, State: "active", OwnedServer: "http=127.0.0.1:10801;https=127.0.0.1:10801;socks=127.0.0.1:10800", OwnedOverride: systemProxyBypass}
	raw, _ := json.Marshal(snap)
	if _, err := decodeProxyMarker(raw); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(proxyMarkerPath(), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	msg, err := restoreSystemProxyDetailed()
	if err != nil || msg == "" {
		t.Fatal(msg, err)
	}
	found, err := filepath.Glob(proxyMarkerPath() + ".corrupt-*")
	if err != nil || len(found) != 1 {
		t.Fatal(found, err)
	}
}

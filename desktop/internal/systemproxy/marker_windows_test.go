//go:build windows

package systemproxy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	msg, err := Restore()
	if err != nil || msg == "" {
		t.Fatal(msg, err)
	}
	found, err := filepath.Glob(proxyMarkerPath() + ".corrupt-*")
	if err != nil || len(found) != 1 {
		t.Fatal(found, err)
	}
}

func TestJournalRequiresUnambiguousOwnershipAndRestoreValues(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	key := &fakeProxyRegistry{values: proxyRegistryValues{true, 0, true, "original:123", true, "private"}}
	var marker proxySnapshot
	if err := claimProxy(key, testOwner, 8111, 8110, func(s proxySnapshot) error { marker = s; return nil }, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	active, _ := json.Marshal(marker)
	marker.State, marker.RestoreFrom = "restoring", &key.values
	restoring, _ := json.Marshal(marker)
	key.values.Enable = 0 // a legitimate interruption after restoring the switch
	partial, _ := json.Marshal(marker)
	for _, valid := range [][]byte{active, restoring, partial} {
		if _, err := decodeProxyMarker(valid); err != nil {
			t.Fatalf("rejected valid journal %s: %v", valid, err)
		}
	}
	for name, damaged := range map[string]string{
		"duplicate":                 strings.Replace(string(active), "{", `{"version":1,`, 1),
		"alias":                     strings.Replace(string(active), "{", `{"PROXY_SERVER":"changed",`, 1),
		"missing":                   strings.Replace(string(restoring), `"has_enable":true,`, "", 1),
		"null":                      strings.Replace(string(restoring), `"enable":1`, `"enable":null`, 1),
		"nested duplicate":          strings.Replace(string(restoring), `"enable":1`, `"enable":0,"enable":1`, 1),
		"unrelated restore source":  strings.Replace(string(restoring), `"enable":1`, `"enable":12`, 1),
		"unexpected restore source": strings.Replace(string(restoring), `"restoring"`, `"active"`, 1),
		"overflow":                  strings.Replace(string(active), `"proxy_enable":0`, `"proxy_enable":4294967296`, 1),
		"invalid port":              strings.Replace(string(active), "8110", "99999", 1),
		"different HTTP ports":      strings.Replace(string(active), "8111", "8112", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(proxyMarkerPath(), []byte(damaged), 0600); err != nil {
				t.Fatal(err)
			}
			notice, err := restoreJournal("", func(proxySnapshot) (string, error) {
				t.Error("ambiguous marker reached registry recovery")
				return "", nil
			})
			if err != nil || notice == "" {
				t.Errorf("missing recovery warning: %q %v", notice, err)
			}
		})
	}
	found, err := filepath.Glob(proxyMarkerPath() + ".corrupt-*")
	if err != nil || len(found) != 10 {
		t.Fatal("rapid quarantine overwrote evidence", found, err)
	}
}

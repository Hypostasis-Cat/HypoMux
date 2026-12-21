//go:build windows

package systemproxy

import (
	"errors"
	"testing"
)

func TestClaimVerifiesWindowsValuesBeforePublishingOwnership(t *testing.T) {
	for _, stage := range []string{"save", "ProxyServer", "ProxyOverride", "ProxyEnable", "notify", "commit", "success"} {
		t.Run(stage, func(t *testing.T) {
			key, _, actions := proxyRecoveryTestFixture(t)
			key.values = proxyRegistryValues{true, 0, true, "other.example:1080", false, ""}
			original := key.values
			key.failAt = stage
			fault := errors.New("injected error")
			var journal []proxySnapshot
			save := func(record proxySnapshot) error {
				if (stage == "save" && record.State == "prepared") || (stage == "commit" && record.State == "active") {
					return fault
				}
				journal = append(journal, record)
				return actions.save(record)
			}
			err := claimProxy(key, testOwner, 18181, 18180, save, func() error {
				if len(journal) != 1 || journal[0].State != "prepared" || proxyOriginalValues(journal[0]) != original {
					t.Fatal("incorrect preimage", journal)
				}
				if stage == "notify" {
					return fault
				}
				return nil
			})
			if (err == nil) != (stage == "success") {
				t.Fatalf("stage %s: %v", stage, err)
			}
			if stage == "save" {
				if key.writes != 0 || len(journal) != 0 {
					t.Fatal("wrote registry without a journal")
				}
				return
			}
			marker := readProxyRecoveryTestMarker(t)
			if marker.Owner != testOwner || (marker.State == "active") != (err == nil) {
				t.Fatal(marker)
			}
			if _, err := restoreProxySnapshot(key, marker, actions); err != nil || key.values != original {
				t.Fatalf("rollback: %v %+v", err, key.values)
			}
		})
	}
}

func TestClaimStopsOnConcurrentExternalRegistryChange(t *testing.T) {
	for _, stage := range []string{"prepared", "notified"} {
		t.Run(stage, func(t *testing.T) {
			key, _, actions := proxyRecoveryTestFixture(t)
			var journal proxySnapshot
			overwrite := func() { key.values.Server = "someone-else.example:8080" }
			err := claimProxy(key, testOwner, 18181, 18180, func(s proxySnapshot) error {
				journal = s
				if stage == "prepared" {
					overwrite()
				}
				return nil
			}, func() error {
				if stage == "notified" {
					overwrite()
				}
				return nil
			})
			if err == nil || journal.State != "prepared" || (stage == "prepared" && key.writes != 0) {
				t.Fatal(err, journal, key.writes)
			}
			external := key.values
			if notice, err := restoreProxySnapshot(key, journal, actions); err != nil || notice == "" || key.values != external {
				t.Fatal(notice, err, key.values)
			}
		})
	}
}

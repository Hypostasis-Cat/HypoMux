//go:build windows

package systemproxy

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testOwner = "first-session-1234567890abcdef"

func TestMain(m *testing.M) {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case GuardArgument:
			if err := RunGuard(); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case "--fixture-owner":
			if _, err := startGuard(testOwner, exec.Command(os.Args[0], "--fixture-guard")); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			// Exit without disarming the guard or waiting for the child.
			os.Exit(0)
		case "--fixture-guard":
			err := watchOwner(os.Stdin, os.Stdout, func(owner string) error {
				release, err := acquireProxySettingsLock()
				if err != nil {
					return err
				}
				defer release()
				_, err = restoreJournal(owner, func(record proxySnapshot) (string, error) {
					// Run the actual rollback against a private in-memory registry.
					key := &fakeProxyRegistry{values: proxyOwnedValues(record)}
					_, err := restoreProxySnapshot(key, record, proxyRecoveryActions{
						save: saveProxySnapshot, notify: func() error { return nil },
						remove: func() error { return os.Remove(proxyMarkerPath()) },
					})
					if err != nil || key.values != proxyOriginalValues(record) {
						return "", fmt.Errorf("fixture rollback failed: %v", err)
					}
					return "", os.WriteFile(filepath.Join(filepath.Dir(proxyMarkerPath()), "restored"), []byte(record.Owner), 0600)
				})
				return err
			})
			if err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case "--fixture-unavailable":
			os.Exit(3)
		}
	}
	os.Exit(m.Run())
}

func TestGuardHandshakeAndDismissal(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	g, err := Arm()
	if err != nil {
		t.Fatal(err)
	}
	defer g.Dismiss()
	if err := g.Check(); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Restore(); err != nil {
		t.Fatal(err)
	}
	g.Dismiss()
	if g.Check() == nil {
		t.Fatal("disarmed helper did not exit")
	}
}

func TestGuardRequiresHandshakeBeforeTakingOwnership(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	if g, err := startGuard(testOwner, exec.Command(os.Args[0], "--fixture-unavailable")); err == nil || g != nil {
		t.Fatal(g, err)
	}
	if _, err := os.Stat(proxyMarkerPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected journal: %v", err)
	}
}

func TestGuardNotifiesOnlyAfterOwnerExits(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	key := &fakeProxyRegistry{values: proxyRegistryValues{
		HasEnable: true, Enable: 0, HasServer: true, Server: "previous.invalid:3128", HasOverride: true, Override: "<local>",
	}}
	if err := claimProxy(key, testOwner, 10081, 10080, saveProxySnapshot, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "restored")
	g, err := startGuard(testOwner, exec.Command(os.Args[0], "--fixture-guard"))
	if err != nil {
		t.Fatal(err)
	}
	g.Dismiss()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("normal dismissal ran crash recovery: %v", err)
	}
	parent := exec.CommandContext(t.Context(), os.Args[0], "--fixture-owner")
	parent.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if output, err := parent.CombinedOutput(); err != nil {
		t.Fatalf("owner: %v %s", err, output)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got, err := os.ReadFile(path); err == nil && string(got) == testOwner {
			if _, err := os.Stat(proxyMarkerPath()); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("successful crash recovery did not retire the proxy journal")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("owner exit did not invoke the matching recovery journal")
}

func TestGuardDoesNotChangeAnotherSessionOrCorruptJournal(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	key := &fakeProxyRegistry{}
	if err := claimProxy(key, "next-session", 10081, 10080, saveProxySnapshot, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(proxyMarkerPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{string(before), "{}", "not json"} {
		if err := os.WriteFile(proxyMarkerPath(), []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		notice, err := restoreJournal(testOwner, func(proxySnapshot) (string, error) { t.Fatal("unrelated registry access"); return "", nil })
		got, readErr := os.ReadFile(proxyMarkerPath())
		if err != nil || readErr != nil || string(got) != input || (notice != "") != (input != string(before)) {
			t.Fatal(err, readErr, string(got), notice)
		}
	}
}

func TestGuardRejectsInvalidHandleRequests(t *testing.T) {
	for _, s := range []string{"", "{}", `{"owner":"too short","parent":1,"cancel":2}`} {
		var ack strings.Builder
		if err := watchOwner(strings.NewReader(s), &ack, func(string) error { t.Fatal("accepted invalid helper"); return nil }); err == nil || ack.Len() != 0 {
			t.Fatal(s)
		}
	}
}

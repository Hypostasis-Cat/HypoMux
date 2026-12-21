//go:build windows

package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc/mgr"
)

type fakeServiceActions struct {
	reset, set int
	period     uint32
}

func (s *fakeServiceActions) ResetRecoveryActions() error { s.reset++; return nil }
func (s *fakeServiceActions) SetRecoveryActions(_ []mgr.RecoveryAction, period uint32) error {
	s.set++
	s.period = period
	return nil
}

func TestRestoreEmptyWindowsServiceRecoveryActions(t *testing.T) {
	s := &fakeServiceActions{}
	for _, actions := range [][]mgr.RecoveryAction{nil, {}} {
		if err := restoreServiceActions(s, systemState{Recovery: actions}); err != nil {
			t.Fatal(err)
		}
	}
	state := systemState{Recovery: []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: time.Second}}, ResetPeriod: 60}
	if err := restoreServiceActions(s, state); err != nil || s.reset != 2 || s.set != 1 || s.period != 60 {
		t.Fatal(err, s)
	}
}

func TestVerifyWindowsRecoveryBeforeChangingAnyTarget(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "hypomux.exe")
	mustWrite(t, target, "original")
	for _, machine := range []bool{false, true} {
		p := windowsPlatform{machine: machine}
		metadata, err := p.Metadata(target)
		if err != nil {
			t.Fatal(err)
		}
		j := &Journal{Items: []Entry{{Existed: true, Target: target, Metadata: metadata}}}
		_, prefix, paths := p.registryKeys()
		state := systemState{}
		if machine {
			state.Service = &mgr.Config{BinaryPathName: target, ServiceStartName: "LocalSystem"}
			state.Recovery = []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: time.Second}}
		}
		for i, path := range paths {
			state.Registry = append(state.Registry, registryBackup{Key: prefix + path, File: fmt.Sprintf("registry-%d.reg", i)})
		}
		last := &state.Registry[len(state.Registry)-1]
		last.Exists, last.Security = true, "D:P(A;;KA;;;SY)"
		export := filepath.Join(root, last.File)
		mustWrite(t, export, "test data, never imported")
		last.Hash, err = hashFile(export)
		if err != nil {
			t.Fatal(err)
		}
		good, _ := json.Marshal(state)
		j.System = good
		if err := p.ValidateRecovery(root, j); err != nil {
			t.Fatal(err)
		}
		for _, damaged := range []string{
			"{}", "null", strings.Replace(string(good), `"Service":`, `"service":`, 1),
			strings.Replace(string(good), `"Exists":false`, `"Exists":null`, 1),
			strings.Replace(string(good), `"Exists":true`, `"Exists":true,"exists":false`, 1),
			strings.Replace(string(good), last.File, "registry-0.reg", 1),
			strings.Replace(string(good), last.Security, "invalid", 1),
		} {
			j.System = []byte(damaged)
			if err := p.ValidateRecovery(root, j); err == nil {
				t.Fatalf("accepted broken recovery state: %s", damaged)
			}
		}
		j.System = good
		j.Items[0].Metadata = json.RawMessage("null")
		if err := p.ValidateRecovery(root, j); err == nil {
			t.Fatal("missing metadata accepted")
		}
		j.Items[0].Metadata = metadata
		mustWrite(t, export, "corrupt")
		if err := p.ValidateRecovery(root, j); err == nil {
			t.Fatal("lost last registry backup")
		}
		mustText(t, target, "original")
		tx := Transaction{Root: root, Platform: p}
		j.Phase = "rolled-back"
		tx.cleanup(j)
		mustText(t, export, "corrupt")
		mustWrite(t, export, "test data, never imported")
		tx.cleanup(j)
		if _, err := os.Stat(export); !os.IsNotExist(err) {
			t.Errorf("owned registry export retained: %v", err)
		}
		mustText(t, target, "original")
	}
}

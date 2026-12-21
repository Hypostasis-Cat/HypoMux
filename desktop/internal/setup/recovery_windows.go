//go:build windows

package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/mgr"
)

func (p windowsPlatform) registryKeys() (registry.Key, string, []string) {
	var paths []string
	for _, name := range uninstallNames {
		paths = append(paths, uninstallBase+name)
	}
	if p.machine {
		return registry.LOCAL_MACHINE, "HKLM\\", append(paths, `SOFTWARE\HypoMux\CoreServicePolicy`)
	}
	return registry.CURRENT_USER, "HKCU\\", paths
}

// Validate all recovery inputs before quiescing Core, including metadata
// for the last file and registry export in the plan.
func (p windowsPlatform) ValidateRecovery(root string, j *Journal) error {
	for _, e := range j.Items {
		if !e.Existed {
			continue
		}
		var m fileMetadata
		if _, err := journalFields(e.Metadata, "Attributes", "Security"); err != nil {
			return err
		}
		if err := json.Unmarshal(e.Metadata, &m); err != nil || m.Attributes == 0 ||
			m.Attributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
			return errors.New("invalid file metadata in installation journal")
		}
		if err := validateSecurity(m.Security, true); err != nil {
			return err
		}
	}
	state, err := p.recoveryState(root, j.System)
	if err != nil {
		return err
	}
	if login := state.Autostart; login != nil &&
		(len(j.Items) == 0 || login.Next != fmt.Sprintf(`"%s" --silent`, j.Items[0].Target)) {
		return errors.New("unexpected login target in installation journal")
	}
	return nil
}

func validateSecurity(sddl string, file bool) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	if file {
		if owner, _, err := sd.Owner(); err != nil || owner == nil {
			return errors.New("invalid owner in file backup")
		}
	}
	_, _, err = sd.DACL()
	return err
}

// A missing service, key or startup value must never be inferred from
// partial JSON. Only a complete snapshot can authorize a restoration.
func (p windowsPlatform) recoveryState(root string, raw json.RawMessage) (systemState, error) {
	var state systemState
	fields, err := journalFields(raw, "Running", "ResetPeriod", "Registry")
	if err != nil || fields["Service"] == nil || fields["Recovery"] == nil {
		return state, errors.New("incomplete system recovery record")
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return state, err
	}
	if state.Service == nil {
		if state.Running || len(state.Recovery) != 0 || state.ResetPeriod != 0 {
			return state, errors.New("inconsistent service backup")
		}
	} else {
		if _, err := journalFields(fields["Service"], "ServiceType", "StartType", "ErrorControl", "BinaryPathName",
			"ServiceStartName", "DisplayName", "Description", "SidType", "DelayedAutoStart"); err != nil {
			return state, err
		}
		c := state.Service
		if !p.machine || c.BinaryPathName == "" || c.Password != "" ||
			(c.ServiceStartName != "" && !strings.EqualFold(c.ServiceStartName, "LocalSystem")) {
			return state, errors.New("unexpected service configuration in journal")
		}
		var actions []json.RawMessage
		if err := json.Unmarshal(fields["Recovery"], &actions); err != nil {
			return state, err
		}
		for i, action := range actions {
			if _, err := journalFields(action, "Type", "Delay"); err != nil {
				return state, err
			}
			if a := state.Recovery[i]; a.Delay < 0 || a.Type < 0 || a.Type > mgr.RunCommand {
				return state, errors.New("invalid service recovery action")
			}
		}
	}
	if c := state.Autostart; c != nil {
		if _, err := journalFields(fields["Autostart"], "UserSID", "Previous", "Next", "Type"); err != nil {
			return state, err
		}
		sid, err := windows.StringToSid(c.UserSID)
		if err != nil || sid.String() != c.UserSID || c.Previous == "" || c.Next == "" ||
			(c.Type != registry.SZ && c.Type != registry.EXPAND_SZ) {
			return state, errors.New("invalid login recovery record")
		}
	}
	_, prefix, paths := p.registryKeys()
	var entries []json.RawMessage
	if err := json.Unmarshal(fields["Registry"], &entries); err != nil || len(entries) != len(paths) {
		return state, errors.New("incomplete registry backup")
	}
	for i, k := range state.Registry {
		if _, err := journalFields(entries[i], "Key", "File", "Exists", "Hash", "Security"); err != nil {
			return state, err
		}
		if k.Key != prefix+paths[i] || k.File != fmt.Sprintf("registry-%d.reg", i) {
			return state, errors.New("unexpected recovery registry key or file")
		}
		if !k.Exists {
			if k.Hash != "" || k.Security != "" {
				return state, errors.New("inconsistent registry backup")
			}
			continue
		}
		h, err := hashFile(filepath.Join(root, k.File))
		if err != nil || h != k.Hash {
			return state, errors.New("registry backup damaged")
		}
		if err := validateSecurity(k.Security, false); err != nil {
			return state, err
		}
	}
	return state, nil
}

// Terminal journals may survive multiple installer launches. Clean only
// canonical, unchanged exports. Never treat a journal value as an arbitrary
// path or remove a replacement file during a later cleanup.
func (p windowsPlatform) CleanupSnapshot(root string, raw json.RawMessage) {
	var state systemState
	_, prefix, paths := p.registryKeys()
	if err := json.Unmarshal(raw, &state); err != nil || len(state.Registry) != len(paths) {
		return
	}
	for i, k := range state.Registry {
		name := fmt.Sprintf("registry-%d.reg", i)
		if !k.Exists || k.File != name || k.Key != prefix+paths[i] {
			continue
		}
		path := filepath.Join(root, name)
		if h, err := hashFile(path); err == nil && h == k.Hash {
			_ = os.Remove(path)
		}
	}
}

type serviceActions interface {
	ResetRecoveryActions() error
	SetRecoveryActions([]mgr.RecoveryAction, uint32) error
}

func restoreServiceActions(service serviceActions, state systemState) error {
	// SetRecoveryActions needs at least one entry. Reset is the Windows API
	// path for restoring a service which previously had no failure actions.
	if len(state.Recovery) == 0 {
		return service.ResetRecoveryActions()
	}
	return service.SetRecoveryActions(state.Recovery, state.ResetPeriod)
}

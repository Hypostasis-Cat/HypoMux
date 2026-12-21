//go:build windows

package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runValue = "HypoMux"

// Keep exactly one value in the protected journal, never the user's Run key.
type autostartChange struct {
	UserSID, Previous, Next string
	Type                    uint32
}

type runEntry interface {
	GetStringValue(string) (string, uint32, error)
	SetStringValue(string, string) error
	SetExpandStringValue(string, string) error
}

// Capture the latest login preference after the old Agent has finished all
// writes. This is the last operation before the durable commit, while the old
// installation and its recovery files still exist.
func (t *Transaction) migrateAutostart(j *Journal) error {
	target := j.Items[0].Target
	if !filepath.IsAbs(target) || !strings.EqualFold(filepath.Base(target), "hypomux.exe") {
		return errors.New("invalid Agent path for login")
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	previous, kind, err := key.GetStringValue(runValue)
	key.Close()
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	next := fmt.Sprintf(`"%s" --silent`, target)
	if previous == "" || strings.EqualFold(previous, next) {
		return nil
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	change := autostartChange{UserSID: user.User.Sid.String(), Previous: previous, Type: kind, Next: next}
	rw, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer rw.Close()
	return t.commitAutostart(j, rw, change)
}

func (t *Transaction) commitAutostart(j *Journal, key runEntry, change autostartChange) error {
	var state systemState
	if err := json.Unmarshal(j.System, &state); err != nil {
		return err
	}
	state.Autostart = &change
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	j.System = b
	if err = t.save(j); err != nil {
		return err
	}
	if err = change.replace(key, false); err != nil {
		return fmt.Errorf("update HypoMux login command: %w", err)
	}
	return nil
}

func (c autostartChange) restore() error {
	// A machine rollback can be launched by a different administrator.
	// Never write the old user's command into that administrator's HKCU.
	sid, err := windows.StringToSid(c.UserSID)
	if err != nil || sid.String() != c.UserSID {
		return errors.New("invalid login account in setup journal")
	}
	key, err := registry.OpenKey(registry.USERS, c.UserSID+`\`+runKey, registry.QUERY_VALUE|registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return fmt.Errorf("retry recovery with the installing user signed in: %w", err)
	}
	defer key.Close()
	return c.replace(key, true)
}

func (c autostartChange) replace(key runEntry, undo bool) error {
	before, beforeType, after, afterType := c.Previous, c.Type, c.Next, uint32(registry.SZ)
	if undo {
		before, beforeType, after, afterType = after, afterType, before, beforeType
	}
	current, kind, err := key.GetStringValue(runValue)
	if undo && errors.Is(err, registry.ErrNotExist) {
		return nil // disabled independently
	}
	if err != nil {
		return err
	}
	if current != before || kind != beforeType {
		if undo {
			return nil // no write took place, or the user changed it later
		}
		return errors.New("login preference changed during setup")
	}
	switch afterType {
	case registry.SZ:
		err = key.SetStringValue(runValue, after)
	case registry.EXPAND_SZ:
		err = key.SetExpandStringValue(runValue, after)
	default:
		return errors.New("unexpected login preference type")
	}
	if err != nil {
		return err
	}
	current, kind, err = key.GetStringValue(runValue)
	if err != nil || current != after || kind != afterType {
		return errors.New("could not verify the saved login command")
	}
	return nil
}

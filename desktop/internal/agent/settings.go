package agent

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
)

// Check field presence before decoding a patch. Missing or null booleans must
// never be mistaken for a deliberate false. The store owns the field allowlist.
func (a *Agent) patchSettings(raw json.RawMessage, fields []string) (config.Settings, error) {
	provided, err := jsonobject.Fields(raw)
	var values config.Settings
	if err != nil || len(provided) != len(fields) || len(fields) == 0 {
		return config.Settings{}, control.Failure("invalid", "设置补丁的字段与声明不符")
	}
	for _, key := range fields {
		value, ok := provided[key]
		if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return config.Settings{}, control.Failure("invalid", "设置补丁包含重复或缺失的字段")
		}
		delete(provided, key)
	}
	if err := json.Unmarshal(raw, &values); err != nil {
		return config.Settings{}, control.Failure("invalid", "设置补丁类型错误")
	}
	current, err := a.Settings.UpdateFields(values, fields)
	if err == nil && slices.Contains(fields, "update_channel") {
		a.updater.ChannelChanged()
	}
	if err == nil && current.DisableExternalControl {
		a.revokeApproval()
	}
	return current, err
}

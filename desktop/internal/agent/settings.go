package agent

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/mpcatalog"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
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
	before := a.Settings.Revisions().Automation
	current, err := a.updateSettings(values, fields)
	if err == nil && slices.Contains(fields, "update_channel") {
		a.updater.ChannelChanged()
	}
	if err == nil && (current.DisableExternalControl || before != a.Settings.Revisions().Automation) {
		a.revokeApproval()
	}
	return current, err
}

// SetRateSource handles the native tray without launching a WebView. Use the
// mode the user saw, even if the next launch is configured differently.
func (a *Agent) SetRateSource(mode, source string) error {
	if a.RepairRequired() {
		return control.Failure("repair", "配置只读，请先修复配置")
	}
	finish, ok := a.admit("config.patch")
	if !ok {
		return control.Failure("busy", "正在清理网络，请稍候")
	}
	defer finish()
	snap := a.State().Snapshot
	if snap.Mode != mode || snap.Stale || (snap.Phase != "running" && snap.Phase != "degraded") {
		return nil // The menu belonged to a previous session.
	}
	if source != "" && snap.RateSource == source {
		return nil
	}
	var values config.Settings
	switch mode {
	case "proxy":
		values.ProxyRateSource = source
	case "tun":
		values.TUNRateSource = source
	default:
		return control.Failure("invalid", "不支持的聚合模式")
	}
	_, err := a.updateSettings(values, []string{mode + "_rate_source"})
	return err
}

// Both entry points notify the open menu and state.wait readers only after
// persistence succeeds. No new traffic sample is needed to change the view.
func (a *Agent) updateSettings(values config.Settings, fields []string) (config.Settings, error) {
	if slices.Contains(fields, "local_policy") {
		if len(fields) != 1 {
			return config.Settings{}, control.Failure("invalid", "本地策略需要单独保存")
		}
		return a.Engine.SaveLocalPolicy(values.Local)
	}
	if slices.Contains(fields, "default_outbound") {
		// Serialize the grant check and the write with deleting an exit.
		a.gatewayRulesMu.Lock()
		defer a.gatewayRulesMu.Unlock()
		if routing.Remote(strings.TrimSpace(values.DefaultOutbound)) {
			inventory, err := a.approvalInventory()
			if err != nil {
				return config.Settings{}, err
			}
			targets := mpcatalog.Targets(filepath.Dir(a.Settings.ConfigPath()), inventory)
			if err := config.ValidateDefaultOutbound(values.DefaultOutbound, inventory, targets); err != nil {
				return config.Settings{}, control.Failure("invalid", err.Error())
			}
		}
	}
	current, err := a.Settings.UpdateFields(values, fields)
	if err == nil && (slices.Contains(fields, "proxy_rate_source") || slices.Contains(fields, "tun_rate_source")) {
		a.state.DisplayChanged()
	}
	return current, err
}

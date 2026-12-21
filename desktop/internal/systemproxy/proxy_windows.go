//go:build windows

package systemproxy

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const internetSettingsPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

const legacySystemProxyBypass = "<local>;localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.2*;172.30.*;172.31.*;192.168.*"
const systemProxyBypass = "<local>;localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*"

type proxySnapshot struct {
	Owner            string               `json:"owner,omitempty"`
	Version          int                  `json:"version,omitempty"`
	State            string               `json:"state,omitempty"`
	OwnedServer      string               `json:"owned_server,omitempty"`
	OwnedOverride    string               `json:"owned_override,omitempty"`
	RestoreFrom      *proxyRegistryValues `json:"restore_from,omitempty"`
	HasProxyEnable   bool                 `json:"has_proxy_enable"`
	ProxyEnable      uint64               `json:"proxy_enable"`
	HasProxyServer   bool                 `json:"has_proxy_server"`
	ProxyServer      string               `json:"proxy_server"`
	HasProxyOverride bool                 `json:"has_proxy_override"`
	ProxyOverride    string               `json:"proxy_override"`
}

func proxyMarkerPath() string {
	return filepath.Join(storage.Directory(), "proxy-owned")
}

func enableSystemProxy(owner string, httpPort int, socksPort int) error {
	release, err := acquireProxySettingsLock()
	if err != nil {
		return err
	}
	defer release()
	if notice, err := restoreSystemProxyDetailedLocked(""); err != nil {
		return fmt.Errorf("启用代理前恢复上次状态失败：%w", err)
	} else if notice != "" {
		return fmt.Errorf("已暂停接管，请先核对 Windows 代理设置：%s", notice)
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开 Windows 系统代理设置失败：%w", err)
	}
	defer key.Close()
	return claimProxy(key, owner, httpPort, socksPort, saveProxySnapshot, notifyProxyChanged)
}

// Prepare the journal before the first edit, publish "active" only after
// reading back all three values. Detect a competing settings editor between
// writes as well as changes made while Windows is processing the notification.
func claimProxy(key proxyRegistryKey, owner string, httpPort, socksPort int, save func(proxySnapshot) error, notify func() error) error {
	if owner == "" || httpPort < 1 || httpPort > 65535 || socksPort < 1 || socksPort > 65535 {
		return fmt.Errorf("系统代理会话或端口无效")
	}
	original, err := readProxyRegistry(key)
	if err != nil {
		return fmt.Errorf("读取原系统代理设置失败：%w", err)
	}
	if !validProxyValues(original) {
		return fmt.Errorf("系统代理原值无法安全还原，已暂停接管")
	}
	server := proxyServer(httpPort, socksPort)
	snapshot := proxySnapshot{
		Version: 2, Owner: owner, State: "prepared", OwnedServer: server, OwnedOverride: systemProxyBypass,
		HasProxyEnable: original.HasEnable, ProxyEnable: original.Enable,
		HasProxyServer: original.HasServer, ProxyServer: original.Server,
		HasProxyOverride: original.HasOverride, ProxyOverride: original.Override,
	}
	if err := save(snapshot); err != nil {
		return fmt.Errorf("保存代理恢复点失败：%w", err)
	}
	expected := original
	verify := func() error {
		current, err := readProxyRegistry(key)
		if err != nil {
			return fmt.Errorf("核对系统代理失败：%w", err)
		}
		if current != expected {
			return fmt.Errorf("系统代理已由其他程序更改，无法确认接管")
		}
		return nil
	}
	if err := verify(); err != nil {
		return err
	}
	if err := key.SetStringValue("ProxyServer", server); err != nil {
		return fmt.Errorf("写入系统代理地址失败：%w", err)
	}
	expected.HasServer, expected.Server = true, server
	if err := verify(); err != nil {
		return err
	}
	if err := key.SetStringValue("ProxyOverride", systemProxyBypass); err != nil {
		return fmt.Errorf("写入系统代理绕过列表失败：%w", err)
	}
	expected.HasOverride, expected.Override = true, systemProxyBypass
	if err := verify(); err != nil {
		return err
	}
	if err := key.SetDWordValue("ProxyEnable", 1); err != nil {
		return fmt.Errorf("启用系统代理失败：%w", err)
	}
	expected.HasEnable, expected.Enable = true, 1
	if err := notify(); err != nil {
		return err
	}
	if err := verify(); err != nil {
		return err
	}
	snapshot.State = "active"
	if err := save(snapshot); err != nil {
		return fmt.Errorf("提交代理所有权状态失败：%w", err)
	}
	return nil
}

func Restore() (string, error) { return restoreForOwner("") }

func restoreForOwner(owner string) (string, error) {
	release, err := acquireProxySettingsLock()
	if err != nil {
		return "", err
	}
	defer release()
	return restoreSystemProxyDetailedLocked(owner)
}

// restoreSystemProxyDetailedLocked expects the caller to already hold the proxy
// settings lock. enableSystemProxy calls it directly because it holds the lock
// for the whole enable sequence.
func restoreSystemProxyDetailedLocked(owner string) (string, error) {
	return restoreJournal(owner, restoreRegistry)
}

func restoreJournal(owner string, restore func(proxySnapshot) (string, error)) (string, error) {
	data, err := os.ReadFile(proxyMarkerPath())
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("读取代理恢复点失败：%w", err)
	}
	snapshot, err := decodeProxyMarker(data)
	if owner != "" {
		// A late helper has no authority over a corrupt or newer journal.
		if err != nil {
			return "代理恢复点损坏，无法确认代理所有权。已保留恢复记录，请检查 Windows 系统代理设置。", nil
		}
		if snapshot.Owner != owner {
			return "", nil
		}
	}
	if err != nil {
		return recoverCorruptProxyMarker(err)
	}
	return restore(snapshot)
}

func restoreRegistry(snapshot proxySnapshot) (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return "", fmt.Errorf("打开 Windows 系统代理设置失败：%w", err)
	}
	defer key.Close()
	return restoreProxySnapshot(key, snapshot, proxyRecoveryActions{
		save:   saveProxySnapshot,
		notify: notifyProxyChanged,
		remove: func() error { return os.Remove(proxyMarkerPath()) },
	})
}

// Refuse empty JSON, unowned snapshots and unknown schemas before opening
// the registry for writing. Keep the original record for manual recovery.
func decodeProxyMarker(data []byte) (proxySnapshot, error) {
	var snapshot proxySnapshot
	fields, err := proxyFields(data, "version", "state", "owned_server", "has_proxy_enable", "has_proxy_server",
		"has_proxy_override", "proxy_enable", "proxy_server", "proxy_override")
	if err != nil {
		return snapshot, err
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return snapshot, err
	}
	if snapshot.Version != 1 && snapshot.Version != 2 {
		return snapshot, fmt.Errorf("无法确认旧版代理记录的所有权")
	}
	if snapshot.State != "prepared" && snapshot.State != "active" && snapshot.State != "restoring" {
		return snapshot, fmt.Errorf("代理恢复记录状态无效")
	}
	var httpPort, httpsPort, socksPort int
	if _, err := fmt.Sscanf(snapshot.OwnedServer, "http=127.0.0.1:%d;https=127.0.0.1:%d;socks=127.0.0.1:%d", &httpPort, &httpsPort, &socksPort); err != nil ||
		httpPort < 1 || httpPort > 65535 || socksPort < 1 || socksPort > 65535 || snapshot.OwnedServer != proxyServer(httpPort, socksPort) {
		return snapshot, fmt.Errorf("缺少有效的代理地址记录")
	}
	original := proxyOriginalValues(snapshot)
	if !validProxyValues(original) {
		return snapshot, fmt.Errorf("代理恢复点原值无效")
	}
	if snapshot.State == "restoring" {
		if _, err := proxyFields(fields["restore_from"], "has_enable", "enable", "has_server", "server", "has_override", "override"); err != nil {
			return snapshot, fmt.Errorf("代理恢复前状态无效：%w", err)
		}
		from := snapshot.RestoreFrom
		if from == nil || !validProxyValues(*from) || !proxyRestoreValuesMatch(*from, proxyOwnedValues(snapshot), original) {
			return snapshot, fmt.Errorf("无法确认代理恢复前状态的所有权")
		}
	} else if snapshot.RestoreFrom != nil {
		return snapshot, fmt.Errorf("代理恢复状态与进度不一致")
	}
	return snapshot, nil
}

func proxyServer(httpPort, socksPort int) string {
	return fmt.Sprintf("http=127.0.0.1:%d;https=127.0.0.1:%d;socks=127.0.0.1:%d", httpPort, httpPort, socksPort)
}

func validProxyValues(v proxyRegistryValues) bool {
	return v.Enable <= 1<<32-1 && (v.HasEnable || v.Enable == 0) &&
		(v.HasServer || v.Server == "") && (v.HasOverride || v.Override == "") &&
		!strings.ContainsRune(v.Server, 0) && !strings.ContainsRune(v.Override, 0)
}

func proxyFields(data []byte, required ...string) (map[string]json.RawMessage, error) {
	fields, err := jsonobject.FoldedFields(data)
	if err != nil {
		return nil, err
	}
	for _, name := range required {
		if len(fields[name]) == 0 || string(fields[name]) == "null" {
			return nil, fmt.Errorf("代理恢复点缺少原值 %s", name)
		}
	}
	return fields, nil
}

func saveProxySnapshot(snapshot proxySnapshot) error {
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	return storage.WriteFile(proxyMarkerPath(), data, 0o600)
}

var hypoMuxProxyServerPattern = regexp.MustCompile(`^http=127\.0\.0\.1:[0-9]{1,5};https=127\.0\.0\.1:[0-9]{1,5};socks=127\.0\.0\.1:[0-9]{1,5}$`)

func recoverCorruptProxyMarker(parseErr error) (string, error) {
	corruptPath := proxyMarkerPath() + ".corrupt-" + rand.Text()
	if err := os.Rename(proxyMarkerPath(), corruptPath); err != nil {
		return "", fmt.Errorf("代理恢复点损坏且无法隔离：%w（原始错误：%v）", err, parseErr)
	}
	// A loopback address pattern is shared by many programs. Without the
	// original journal there is no proof that any registry value belongs to us.
	return "代理恢复点损坏，已保留诊断副本。无法确认代理所有权，请检查系统代理设置。", nil
}

func notifyProxyChanged() error {
	wininet := windows.NewLazySystemDLL("wininet.dll")
	internetSetOption := wininet.NewProc("InternetSetOptionW")
	for _, option := range []uintptr{39, 37} {
		result, _, callErr := internetSetOption.Call(0, option, 0, 0)
		if result == 0 {
			return fmt.Errorf("通知 Windows 刷新代理失败：%v", callErr)
		}
	}
	return nil
}

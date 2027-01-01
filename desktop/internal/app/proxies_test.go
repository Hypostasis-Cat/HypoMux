package app

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/usersecret"
)

func proxyFixture(t *testing.T) *Routing {
	t.Helper()
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	return NewRouting(config.New(), inventoryFunc(func() ([]adapters.View, error) {
		return []adapters.View{{Name: "wired", ID: "lan", Allowed: true, Operational: true}}, nil
	}), testPublisher()).WithProxySealer(usersecret.Seal)
}

func TestMissingProxySealerRefusesPassword(t *testing.T) {
	s := proxyFixture(t).WithProxySealer(nil)
	before, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	edit := ProxyEdit{ProxySpec: routing.ProxySpec{Name: "local", Address: "localhost", Protocol: "http", Port: 7890, Username: "user"}, Password: "fixture"}
	if _, err = s.SaveProxy(edit, before.Revision); err == nil || len(s.settings.Routing().Proxies) != 0 {
		t.Fatal("unprotected password was accepted")
	}
}

func TestProxySaveReferenceReloadAndRestart(t *testing.T) {
	s := proxyFixture(t)
	start, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	edit := ProxyEdit{ProxySpec: routing.ProxySpec{Name: "office", Protocol: "socks5", Address: "192.168.1.20", Port: 1080}}
	next, err := s.SaveProxy(edit, start.Revision)
	if err != nil || next.Revision == start.Revision || len(next.Proxies) != 1 {
		t.Fatal(next, err)
	}
	if _, err = s.SaveProxy(edit, start.Revision); !errors.Is(err, config.ErrRoutingChanged) {
		t.Fatal("stale edit", err)
	}
	edit.ID = next.Proxies[0].ID
	out := "proxy_" + edit.ID + "_nic_lan"
	order := []string{"process", "domain", "ip"}
	r := routing.Rule{MatchType: "process", Value: "office.exe", Outbound: out}
	if v := s.Validate(r, nil); !v.Valid {
		t.Fatal(v)
	}
	preview, err := s.PreviewBatch("domain", []string{"example.com"}, out, nil)
	if err != nil || preview.AddCount != 1 || preview.Items[0].Rule.Outbound != out {
		t.Fatal(preview, err)
	}
	if _, err = s.publisher.WritePlan(nil, nil, []string{"nic_lan", "aggregation"}, "auto", nil); err != nil {
		t.Fatal(err)
	}
	saved, err := s.SaveOrderedChecked([]routing.Rule{r}, order, next.Revision)
	if err != nil || saved.Published || saved.RestartReason != "proxy_changed" {
		t.Fatal(saved, err)
	}
	reopened := config.New().Get()
	if len(reopened.ProxyServers) != 1 || len(reopened.RoutingRules) != 1 || reopened.RoutingRules[0].Outbound != out {
		t.Fatal("lost proxy after restart")
	}
	refs := config.ExitReferences(reopened)
	if len(refs) != 1 || refs[0].Target != "nic_lan" {
		t.Fatal(refs)
	}
	if _, err = s.publisher.WritePinnedPlan(saved.Rules, nil, []string{"nic_lan", "aggregation"}, "auto", nil, "", reopened.ProxyServers...); err != nil {
		t.Fatal(err)
	}
	if state, err := s.Snapshot(); err != nil || state.RestartRequired {
		t.Fatal(state, err)
	}
	if _, err = s.SaveProxy(ProxyEdit{ProxySpec: routing.ProxySpec{ID: edit.ID}, Delete: true}, saved.Revision); err == nil {
		t.Fatal("deleted referenced server")
	}
	edit.TCPOnly = true
	tcp, err := s.SaveProxy(edit, saved.Revision)
	if err != nil || !tcp.Proxies[0].TCPOnly || tcp.RestartReason != "proxy_changed" || tcp.Published {
		t.Fatal("switching SOCKS5 UDP requires a new pinned session", tcp, err)
	}
	if config.New().Get().ProxyServers[0].ForwardUDP() {
		t.Fatal("lost SOCKS5 TCP-only setting on restart")
	}
	edit.TCPOnly = false
	saved, err = s.SaveProxy(edit, tcp.Revision)
	if err != nil || saved.RestartRequired || !saved.Proxies[0].ForwardUDP() {
		t.Fatal("restoring SOCKS5 UDP did not match running configuration", saved, err)
	}
	edit.Port++
	updated, err := s.SaveProxy(edit, saved.Revision)
	if err != nil || updated.RestartReason != "proxy_changed" || updated.Published {
		t.Fatal(updated, err)
	}
	exported, err := s.ExportContent(updated.Rules, order)
	if err != nil || strings.Contains(exported, edit.Address) {
		t.Fatal("export includes server", err)
	}
	if _, err = s.ImportContent(exported); err != nil {
		t.Fatal(err)
	}
	cleared, err := s.SaveOrderedChecked(nil, order, updated.Revision)
	if err != nil || cleared.Published || cleared.RestartReason != "proxy_changed" {
		t.Fatal(cleared, err)
	}
	if _, err = s.SaveProxy(ProxyEdit{ProxySpec: routing.ProxySpec{ID: edit.ID}, Delete: true}, cleared.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ImportContent(exported); err == nil {
		t.Fatal("import accepted missing proxy")
	}
}

func TestDefaultProxyReferences(t *testing.T) {
	s := proxyFixture(t)
	start, _ := s.Snapshot()
	edit := ProxyEdit{ProxySpec: routing.ProxySpec{Name: "local", Protocol: "socks5", Address: "127.0.0.1", Port: 1080, Process: "relay.exe"}}
	next, err := s.SaveProxy(edit, start.Revision)
	if err != nil {
		t.Fatal(err)
	}
	id := next.Proxies[0].ID
	save := func(out string) error {
		_, err := s.settings.UpdateFields(config.Settings{DefaultOutbound: out}, []string{"default_outbound"})
		return err
	}
	for _, invalid := range []string{"proxy_" + id + "_reject", "proxy_" + id + "_remote_ab", "proxy_" + strings.Repeat("f", 24) + "_aggregation"} {
		if save(invalid) == nil {
			t.Fatal("invalid default accepted", invalid)
		}
	}
	defaultRoute := "proxy_" + id + "_nic_lan"
	if err := save(defaultRoute); err != nil {
		t.Fatal(err)
	}
	reloaded := config.New().Get()
	if reloaded.DefaultOutbound != defaultRoute || len(reloaded.RoutingRules) != 0 || len(config.ExitReferences(reloaded)) != 1 {
		t.Fatal("lost proxy default after reload")
	}
	if v := s.Validate(routing.Rule{MatchType: "process", Value: "relay.exe", Outbound: "direct"}, nil); v.Valid {
		t.Fatal("proxy process allowed to select a conflicting exit")
	}
	if _, err := s.PreviewBatch("process", []string{"relay.exe"}, "direct", nil); err == nil {
		t.Fatal("batch preview ignored the default proxy process binding")
	}
	if _, err := s.PreviewBatch("domain", []string{"test.example"}, "proxy_"+id+"_direct", nil); err == nil {
		t.Fatal("batch preview allowed a conflicting exit for the default proxy")
	}
	remove := ProxyEdit{ProxySpec: routing.ProxySpec{ID: id}, Delete: true}
	if _, err = s.SaveProxy(remove, next.Revision); err == nil || !strings.Contains(err.Error(), "全局默认规则") {
		t.Fatal("missing explanation for protected default proxy", err)
	}
	if err := save("nic_lan"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveProxy(remove, next.Revision); err != nil {
		t.Fatal(err)
	}
}

func TestProxyPasswordConfinedToOriginalEndpoint(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI")
	}
	s := proxyFixture(t)
	snap, _ := s.Snapshot()
	const password = "test-only-sensitive-phrase"
	edit := ProxyEdit{ProxySpec: routing.ProxySpec{Name: "local", Address: "localhost", Protocol: "http", Port: 7890, Username: "user"}, Password: password}
	saved, err := s.SaveProxy(edit, snap.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Proxies[0].HasPassword || saved.Proxies[0].Address != "127.0.0.1" {
		t.Fatal("unexpected proxy view")
	}
	reply, _ := json.Marshal(saved)
	disk, err := os.ReadFile(s.settings.ConfigPath())
	if err != nil || strings.Contains(string(disk), password) || strings.Contains(string(reply), password) || strings.Contains(string(reply), "password_dpapi") {
		t.Fatal("credential exposed", err)
	}
	p := config.New().Get().ProxyServers[0]
	if got, e := usersecret.Open(p); e != nil || got != password {
		t.Fatal("failed to recover password", e)
	}
	edit.ID = p.ID
	edit.Password = ""
	edit.Name = "renamed"
	draft, err := s.ProxyForProbe(edit)
	if err != nil || draft.Name != edit.Name || draft.PasswordBlob != p.PasswordBlob || s.settings.Routing().Proxies[0].Name != p.Name {
		t.Fatal("probe did not preserve original credential and profile", err)
	}
	saved, err = s.SaveProxy(edit, saved.Revision)
	if err != nil || !saved.Proxies[0].HasPassword {
		t.Fatal("rename lost password", err)
	}
	edit.Port++
	if _, err = s.ProxyForProbe(edit); err == nil {
		t.Fatal("probe reused password on another endpoint")
	}
	if _, err = s.SaveProxy(edit, saved.Revision); err == nil {
		t.Fatal("forwarded secret to different endpoint")
	}
	p.Port++
	if _, err = usersecret.Open(p); err == nil {
		t.Fatal("invalid credential binding")
	}
	edit.Username = ""
	saved, err = s.SaveProxy(edit, saved.Revision)
	if err != nil || saved.Proxies[0].HasPassword {
		t.Fatal("removing auth", err)
	}
}

func TestProxyBatchChecksLocalBindingsBeforeSave(t *testing.T) {
	s := proxyFixture(t)
	start, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	edit := ProxyEdit{ProxySpec: routing.ProxySpec{
		Name: "local", Address: "127.0.0.1", Port: 1080, Protocol: "socks5", Process: "relay.exe",
	}}
	saved, err := s.SaveProxy(edit, start.Revision)
	if err != nil {
		t.Fatal(err)
	}
	prefix := "proxy_" + saved.Proxies[0].ID + "_"
	direct, wired := prefix+"direct", prefix+"nic_lan"
	existing := []routing.Rule{{MatchType: "domain", Value: "old.test", Outbound: direct}}
	if _, err := s.PreviewBatch("process", []string{"RELAY.exe"}, direct, nil); err == nil {
		t.Fatal("batch would route the proxy to itself")
	}
	if _, err := s.PreviewBatch("domain", []string{"new.test"}, wired, existing); err == nil {
		t.Fatal("batch would bind one proxy to two exits")
	}
	if _, err := s.PreviewBatch("domain", []string{"new.test"}, "proxy_"+strings.Repeat("f", 24)+"_direct", nil); err == nil {
		t.Fatal("batch accepted a missing proxy")
	}
	// Replacing the only old binding allows both domains to move together.
	preview, err := s.PreviewBatch("domain", []string{"old.test", "new.test"}, wired, existing)
	if err != nil || preview.ConflictCount != 1 || preview.AddCount != 1 {
		t.Fatal("batch cannot replace the old binding", preview, err)
	}
	// Skipping an optional replacement still allows a valid addition.
	current := append(existing, routing.Rule{MatchType: "process", Value: "relay.exe", Outbound: "direct"})
	preview, err = s.PreviewBatch("process", []string{"relay.exe", "client.exe"}, direct, current)
	if err != nil || preview.ConflictCount != 1 || preview.AddCount != 1 {
		t.Fatal("batch cannot skip a conflicting replacement", preview, err)
	}
}

func TestProxyPortCheckIsLocalAndTCPOnly(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err = CheckProxyPort("localhost", l.Addr().(*net.TCPAddr).Port); err != nil {
		t.Fatal(err)
	}
	if _, err = CheckProxyPort("198.51.100.42", 80); err == nil {
		t.Fatal("accepted public address")
	}
}

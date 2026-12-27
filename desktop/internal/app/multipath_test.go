package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestRemoteExitCatalogToSavedRule(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	t.Setenv("USERPROFILE", t.TempDir())
	if err := os.Mkdir(filepath.Join(dir, "multipath"), 0700); err != nil {
		t.Fatal(err)
	}
	const valid = `{"version":1,"nodes":[{"id":"lab","endpoint":"8.8.8.8:7443","identity":"device","peer":"node/identity.pem"}],"adapters":[{"id":"a","source_ipv4":"10.0.0.10","if_index":2,"allow_nodes":["lab"]}],"remote_exits":[{"id":"remote_demo","node_id":"lab","adapter_ids":["a"],"target":"1.1.1.1:443"}]}`
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "multipath", "plan.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	link := adapters.View{ID: "a", Name: "physical", IfIndex: 2, Address: "10.0.0.10", Operational: true, Allowed: true, Kind: "ethernet"}
	svc := NewRouting(config.New(), inventoryFunc(func() ([]adapters.View, error) { return []adapters.View{link}, nil }), testPublisher())
	snapshot := func() routing.Snapshot {
		t.Helper()
		s, err := svc.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	offered := func() bool {
		return slices.ContainsFunc(snapshot().Outbounds, func(o routing.Outbound) bool { return o.ID == "remote_demo" && o.Target == "1.1.1.1:443" })
	}
	r := routing.Rule{MatchType: "ip", Value: "1.1.1.1", Outbound: "remote_demo"}
	for _, plan := range []string{"{}", strings.Replace(valid, "10.0.0.10", "10.0.0.19", 1), strings.Replace(valid, "1.1.1.1", "127.0.0.1", 1), strings.Replace(valid, `"target"`, `"target":"1.1.1.1:443","target"`, 1), strings.Replace(valid, "device", "../device", 1)} {
		write(plan)
		if offered() || svc.Validate(r, nil).Valid {
			t.Fatal("accepted invalid binding")
		}
	}
	for _, transport := range []string{"auto", "quic", "tcp", "split", "unknown"} {
		write(strings.Replace(valid, `"allow_nodes"`, `"transport":"`+transport+`","allow_nodes"`, 1))
		if offered() != (transport != "unknown" && transport != "split") {
			t.Fatal("wrong transport eligibility", transport)
		}
	}
	write(valid)
	link.Allowed = false
	if offered() {
		t.Fatal("unauthorized adapter")
	}
	link.Allowed = true
	if !offered() || !svc.Validate(r, nil).Valid {
		t.Fatal("missing authorized route")
	}
	for _, value := range []string{"1.1.1.0/24", "1.1.1.2", "::1", "1.1.1.1:443"} {
		bad := r
		bad.Value = value
		if svc.Validate(bad, nil).Valid {
			t.Fatal("out of scope IP", value)
		}
	}
	if err := config.ValidateDefaultOutbound("remote_demo", []adapters.View{link}, map[string]string{"remote_demo": "1.1.1.1:443"}); err == nil {
		t.Fatal("fixed grant used as a global fallback")
	}
	if _, err := svc.PreviewBatch("ip", []string{r.Value}, r.Outbound, nil); err == nil {
		t.Fatal("remote batch")
	}
	if _, err := svc.Save([]routing.Rule{{MatchType: "process", Value: "demo.exe", Outbound: r.Outbound}}); err == nil {
		t.Fatal("remote process without an endpoint")
	}
	const original = "1.1.1.1:443"
	bound := []routing.Rule{
		{MatchType: "process", Value: "demo.exe", Outbound: r.Outbound, RemoteTarget: original},
		{MatchType: "domain", Value: "*.Example.org", Outbound: r.Outbound, RemoteTarget: original},
		{MatchType: "ip", Value: "1.1.1.1", Outbound: r.Outbound, RemoteTarget: original},
	}
	for _, item := range bound {
		if v := svc.Validate(item, nil); !v.Valid || v.Rule.RemoteTarget != original {
			t.Fatal("paired rule lost target", v)
		}
	}
	saved, err := svc.Save(bound)
	if err != nil || len(saved.Rules) != len(bound) {
		t.Fatal("shared exit lost rules", err)
	}
	if got := config.New().Routing().Rules; !slices.Equal(got, saved.Rules) {
		t.Fatal("settings lost the selected target", got)
	}
	backup, err := svc.ExportContent(saved.Rules, saved.MatchOrder)
	if err != nil {
		t.Fatal(err)
	}
	imported, err := svc.ImportContent(backup)
	if err != nil || len(imported.Rules) != len(bound) {
		t.Fatal("backup lost rules", err)
	}
	write(strings.Replace(valid, original, "1.1.1.1:8443", 1))
	for _, item := range imported.Rules {
		if item.RemoteTarget != original || svc.Validate(item, nil).Valid {
			t.Fatal("accepted same ID and IP with a different port", item)
		}
	}
	if _, err = svc.Save(imported.Rules); err == nil {
		t.Fatal("accepted stale imported rules")
	}
	for i := range imported.Rules {
		imported.Rules[i].Disabled = true
	}
	if _, err = svc.Save(imported.Rules); err != nil {
		t.Fatal("could not disable stale rules", err)
	}
	write(valid)
	if _, err := svc.Save([]routing.Rule{r}); err != nil {
		t.Fatal(err)
	}
	if saved := config.New().Routing().Rules; len(saved) != 1 || saved[0].Value != "1.1.1.1/32" || saved[0].Outbound != "remote_demo" {
		t.Fatal(saved)
	}
	// A public profile must never silently broaden an existing fixed rule,
	// even for an old /32 saved without a remote_target field.
	gateway := strings.Replace(valid, original, "public", 1)
	gateway = strings.Replace(gateway, `"allow_nodes"`, `"transport":"split","allow_nodes"`, 1)
	public := []routing.Rule{
		{MatchType: "process", Value: "demo.exe", Outbound: r.Outbound, RemoteTarget: "public"},
		{MatchType: "domain", Value: "*.example.org", Outbound: r.Outbound, RemoteTarget: "public"},
		{MatchType: "ip", Value: "1.1.1.33/24", Outbound: r.Outbound, RemoteTarget: "public"},
	}
	for _, invalid := range []string{strings.Replace(gateway, "8.8.8.8", "127.0.0.1", 1), strings.Replace(gateway, ":7443", ":443", 1)} {
		write(invalid)
		if svc.Validate(public[0], nil).Valid {
			t.Fatal("invalid public relay endpoint")
		}
	}
	write(gateway)
	if svc.Validate(r, nil).Valid || svc.Validate(bound[0], nil).Valid {
		t.Fatal("fixed rule widened after plan replacement")
	}
	link.Allowed = false
	if svc.Validate(public[0], nil).Valid {
		t.Fatal("public exit bypassed revocation")
	}
	link.Allowed = true
	if _, err = svc.Save(public); err != nil {
		t.Fatal(err)
	}
	if saved := config.New().Routing().Rules; len(saved) != 3 || saved[2].Value != "1.1.1.0/24" || saved[2].RemoteTarget != "public" {
		t.Fatal("public binding lost", saved)
	}
	write(valid)
	if _, err = svc.Save(public); err == nil {
		t.Fatal("accepted public rules on a fixed node")
	}
	write("{}")
	if _, err := svc.Save([]routing.Rule{r}); err == nil {
		t.Fatal("stale plan")
	}
	r.Disabled = true
	if _, err := svc.Save([]routing.Rule{r}); err != nil {
		t.Fatal("cannot disable unavailable exit", err)
	}
}

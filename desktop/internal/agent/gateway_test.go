package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func TestGatewayInspectWaitsForCommittedSnapshot(t *testing.T) {
	a := testAgent(t, nil)
	a.approvalInventory = func() ([]services.AdapterView, error) { return nil, nil }
	synctest.Test(t, func(t *testing.T) {
		wait := make(chan struct{})
		calls := 0
		route := a.router.routes["gateway.setup"]
		route.run = a.gatewayHandler(func(_ context.Context, _ string, _ engineclient.GatewayRequest) engineclient.GatewayReply {
			calls++
			<-wait
			return engineclient.GatewayReply{State: "ok", Revision: "empty"}
		})
		a.router.routes["gateway.setup"] = route
		replies := make(chan control.Response, 2)
		read := func() {
			replies <- ask(a, control.Desktop, reqFor(a, "gateway.setup", engineclient.GatewayRequest{Action: "inspect"}))
		}
		go read()
		synctest.Wait()
		go read()
		synctest.Wait()
		if calls != 1 || len(replies) != 0 {
			t.Fatal("a second read bypassed the active worker")
		}
		close(wait)
		for range 2 {
			var result gatewayInspection
			if out := <-replies; out.Error != nil || json.Unmarshal(out.Result, &result) != nil || result.Revision != "empty" {
				t.Fatal("missing committed snapshot", out.Error)
			}
		}
	})
}

func TestGatewaySetupUsesCurrentAdapterConsent(t *testing.T) {
	a := testAgent(t, nil)
	links := []services.AdapterView{
		{Name: "Ethernet", IfIndex: 3, Address: "10.0.0.2", Kind: "ethernet", Operational: true, Allowed: true},
		{Name: "Wi-Fi", IfIndex: 4, Address: "10.1.0.2", Kind: "wifi", Operational: true, Selected: true},
		{Name: "private", IfIndex: 5, Address: "10.2.0.2", Kind: "wifi", Operational: true},
		{Name: "offline", IfIndex: 6, Address: "10.3.0.2", Kind: "ethernet", Selected: true},
		{Name: "virtual", IfIndex: 7, Address: "10.4.0.2", Kind: "ethernet", IsVirtual: true, Operational: true, Selected: true},
		{Name: "IPv6", IfIndex: 8, Address: "::1", Kind: "wifi", Selected: true, Operational: true},
	}
	a.approvalInventory = func() ([]services.AdapterView, error) { return links, nil }
	plan := filepath.Join(filepath.Dir(a.Settings.ConfigPath()), "multipath", "plan.json")
	calls := 0
	route := a.router.routes["gateway.setup"]
	route.run = a.gatewayHandler(func(ctx context.Context, path string, q engineclient.GatewayRequest) engineclient.GatewayReply {
		calls++
		deadline, ok := ctx.Deadline()
		if path != plan || !ok || time.Until(deadline) > 20*time.Second {
			t.Fatal("unbounded request or unexpected plan")
		}
		if q.Action == "inspect" {
			return engineclient.GatewayReply{State: "ok", Revision: "empty"}
		}
		return engineclient.GatewayReply{State: "error", Error: "unreachable"}
	})
	a.router.routes["gateway.setup"] = route
	query := func(q engineclient.GatewayRequest) gatewayInspection {
		t.Helper()
		out := ask(a, control.Desktop, reqFor(a, "gateway.setup", q))
		var reply gatewayInspection
		if out.Error != nil || json.Unmarshal(out.Result, &reply) != nil || strings.Contains(string(out.Result), "plan_path") {
			t.Fatal("bad response", out.Error)
		}
		return reply
	}
	response := query(engineclient.GatewayRequest{Action: "inspect"})
	if response.Revision != "empty" || response.Servers == nil || len(response.Inventory) != 2 || response.Inventory[0].Name != "Ethernet" || response.Inventory[1].Name != "Wi-Fi" {
		t.Fatal("unexpected inventory", response.Inventory)
	}

	// No socket opens here. Only verify the request and admission boundary.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, &cert, &cert, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	verify := engineclient.GatewayRequest{Action: "verify",
		Profile:  &engineclient.GatewayProfile{Version: 1, Endpoint: "8.8.8.8:7443", Target: "1.1.1.1:443", Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))},
		Adapters: []engineclient.GatewayAdapter{{IfIndex: 3, Source: "10.0.0.2", Transport: "tcp"}}}
	if got := query(verify); got.Error != "unreachable" || calls != 2 {
		t.Fatal("authorized path rejected", got.Error)
	}
	links[0].Allowed = false
	if got := query(verify); got.Error != "adapters" || calls != 2 {
		t.Fatal("revoked adapter reached worker")
	}
	links[0].Allowed = true
	links[0].Address = "10.0.0.3"
	verify.Action, verify.Revision = "save", "empty"
	if got := query(verify); got.Error != "adapters" || calls != 2 {
		t.Fatal("stale address reached worker")
	}
	verify.Adapters[0].Source = "10.0.0.3"
	req := reqFor(a, "gateway.setup", verify)
	if reply := ask(a, control.Desktop, req); reply.Error != nil || calls != 3 {
		t.Fatal("submission failed", reply.Error)
	}
	if reply := ask(a, control.Desktop, req); reply.Error == nil || reply.Error.Code != "stale" || calls != 3 {
		t.Fatal("replayed submission", reply.Error)
	}
	verify.Profile.Version, verify.Profile.Target, verify.Adapters[0].Transport = 2, "public", "split"
	if got := query(verify); got.Error != "unreachable" || calls != 4 {
		t.Fatal("public gateway submission rejected", got.Error)
	}
	links[0].Allowed = false
	if got := query(verify); got.Error != "adapters" || calls != 4 {
		t.Fatal("public grant bypassed adapter permissions")
	}
}

func TestGatewayDeletionRespectsRulesAndServerScope(t *testing.T) {
	a := testAgent(t, nil)
	a.approvalInventory = func() ([]services.AdapterView, error) {
		t.Fatal("offline metadata operation required a network inventory")
		return nil, nil
	}
	const id = "gw_0123456789abcdefabcd"
	const other = "gw_abcdef0123456789abcd"
	state := a.Settings.Routing()
	state.Rules = []routing.Rule{{MatchType: "ip", Value: "1.1.1.1/32", Outbound: "remote_" + id, Disabled: true}}
	if err := a.Settings.CommitRouting(&state); err != nil {
		t.Fatal(err)
	}
	var called []string
	route := a.router.routes["gateway.setup"]
	route.run = a.gatewayHandler(func(_ context.Context, _ string, q engineclient.GatewayRequest) engineclient.GatewayReply {
		called = append(called, q.Action+"-"+q.ServerID)
		return engineclient.GatewayReply{State: "ok", Revision: strings.Repeat("c", 64)}
	})
	a.router.routes["gateway.setup"] = route
	send := func(q engineclient.GatewayRequest) string {
		t.Helper()
		out := ask(a, control.Desktop, reqFor(a, "gateway.setup", q))
		var result engineclient.GatewayReply
		if out.Error != nil || json.Unmarshal(out.Result, &result) != nil {
			t.Fatal("unexpected response", out.Error)
		}
		return result.Error
	}
	q := engineclient.GatewayRequest{Action: "delete", ServerID: id, Revision: strings.Repeat("a", 64)}
	if send(q) != "in_use" || len(called) != 0 {
		t.Fatal("deleted the exit of a disabled rule")
	}
	q.ServerID = other
	setDefault := func(id string) {
		t.Helper()
		if _, err := a.Settings.UpdateFields(config.Settings{DefaultOutbound: id}, []string{"default_outbound"}); err != nil {
			t.Fatal(err)
		}
	}
	setDefault("remote_" + other)
	if send(q) != "in_use" || len(called) != 0 {
		t.Fatal("deleted the global default exit")
	}
	setDefault("aggregation")
	if send(q) != "" || len(called) != 1 || called[0] != "delete-"+other {
		t.Fatal("unrelated server could not be removed", called)
	}
	q.Action, q.ServerID, q.Name = "rename", id, new(string)
	if send(q) != "" || len(called) != 2 || called[1] != "rename-"+id || a.Settings.Routing().Rules[0].Outbound != "remote_"+id {
		t.Fatal("rename changed the rule or targeted a different server")
	}
	setDefault("remote_" + id)
	q.Action, q.Name = "clear_fallbacks", nil
	req := reqFor(a, "gateway.setup", q)
	out := ask(a, control.Desktop, req)
	var reset engineclient.GatewayReply
	if out.Error != nil || json.Unmarshal(out.Result, &reset) != nil || reset.State != "ok" ||
		len(called) != 3 || called[2] != "clear_fallbacks-"+id ||
		a.Settings.Cached().DefaultOutbound != "remote_"+id || a.Settings.Routing().Rules[0].Outbound != "remote_"+id {
		t.Fatal("offline reset failed or changed a route", out.Error, called)
	}
	if replay := ask(a, control.Desktop, req); replay.Error == nil || replay.Error.Code != "stale" || len(called) != 3 {
		t.Fatal("replayed offline reset", replay.Error)
	}
}

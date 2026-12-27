package gatewaysetup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func TestManageMultipleServers(t *testing.T) {
	first, second := fixture(t), fixture(t)
	second.PlanPath = first.PlanPath
	second.Profile.Version, second.Profile.Target = 3, "dual"
	call := func(q request) reply { return run(t.Context(), q, localProbe) }
	inspect := func() reply { return call(request{Action: "inspect", PlanPath: first.PlanPath}) }
	device := call(first)
	if device.Device == "" {
		t.Fatal("missing single-server identity", device)
	}
	q := first
	q.Action, q.Revision = "save", "empty"
	q.Adapters = []adapter{{1, netip.MustParseAddr("10.1.0.2"), "tcp"}}
	old := call(q)
	original, err := os.ReadFile(q.PlanPath)
	if err != nil || old.State != "ok" || bytes.Contains(original, []byte("managed_by")) ||
		!bytes.Contains(original, []byte(`"id": "nic_1"`)) || old.Exit != "remote_"+first.Profile.id() {
		t.Fatal("lost the original single-server format", err, old)
	}
	secondDevice := call(second)
	if secondDevice.Device == "" || secondDevice.Device == device.Device {
		t.Fatal("the second peer did not get an independent identity")
	}
	name := "  香港  "
	add := second
	add.Action, add.Revision, add.Name = "save", old.Revision, &name
	add.Adapters = []adapter{{1, q.Adapters[0].Source, "auto"}}
	both := call(add)
	all := inspect()
	if both.State != "ok" || both.Exit == old.Exit || len(all.Servers) != 2 || all.Profile != nil ||
		all.Servers[0].Exit != old.Exit || all.Servers[1].Exit != both.Exit || all.Servers[1].Name != "香港" {
		t.Fatal("incorrect server list", both, all)
	}
	verify := func(exit, target, mode string) {
		t.Helper()
		raw, err := os.ReadFile(first.PlanPath)
		if err != nil {
			t.Fatal(err)
		}
		service := netip.AddrPort{}
		if !remoteclient.DynamicGrant(target) {
			service = netip.MustParseAddrPort(target)
		}
		e, err := remoteclient.LoadDesktopRoute(first.PlanPath, exit, service, sha256.Sum256(raw))
		if err != nil || e.DualStack != (target == "dual") || !slices.Equal(e.Transports, []string{mode}) {
			t.Fatal("route no longer resolves to the selected server", err)
		}
	}
	verify(old.Exit, first.Profile.Target, "tcp")
	verify(both.Exit, second.Profile.Target, "auto")
	add.Revision = both.Revision
	if call(second).Error != "duplicate" || call(add).Error != "duplicate" {
		t.Fatal("re-adding a server silently updated the existing entry")
	}
	add.ServerID = first.Profile.id()
	if call(add).Error != "conflict" {
		t.Fatal("profile replacement took over a previous exit")
	}
	add.ServerID, add.Adapters[0].Transport = second.Profile.id(), "quic"
	edited := call(add)
	if edited.Exit != both.Exit || edited.Revision == both.Revision {
		t.Fatal("editing lost the stable server ID", edited)
	}
	verify(old.Exit, first.Profile.Target, "tcp")
	verify(both.Exit, second.Profile.Target, "quic")
	rename := request{Action: "rename", ServerID: second.Profile.id(), Name: new(string), PlanPath: first.PlanPath, Revision: edited.Revision}
	renamed := run(t.Context(), rename, nil)
	if renamed.State != "ok" || inspect().Servers[1].Name != "" || call(rename).Error != "conflict" {
		t.Fatal("rename or version check failed", renamed)
	}
	del := request{Action: "delete", ServerID: second.Profile.id(), Revision: renamed.Revision, PlanPath: first.PlanPath}
	deleted := run(t.Context(), del, nil)
	after, err := os.ReadFile(first.PlanPath)
	if err != nil || deleted.Revision != old.Revision || !bytes.Equal(after, original) || inspect().Exit != old.Exit {
		t.Fatal("deleting a different server changed the original plan", deleted, err)
	}
	if call(second).Device != secondDevice.Device || call(del).Error != "conflict" {
		t.Fatal("stale deletion accepted or approved device lost")
	}
	del.ServerID, del.Revision = first.Profile.id(), deleted.Revision
	if call(del).Revision != "empty" || inspect().Revision != "empty" || call(first).Device != device.Device {
		t.Fatal("last deletion did not restore an empty plan and preserve the approved device")
	}
}

func TestGatewayManagedCapacity(t *testing.T) {
	q := fixture(t)
	q.Profile.Version, q.Profile.Target = 3, "dual"
	rev := "empty"
	for i := 0; i <= maxServers; i++ {
		q.Profile.Endpoint = fmt.Sprintf("8.8.8.8:%d", 7443+i)
		prepared := run(t.Context(), q, nil)
		if i == maxServers {
			if prepared.Error != "limit" {
				t.Fatal("expected explicit server limit", prepared)
			}
			break
		}
		if prepared.Device == "" {
			t.Fatal("prepare", i, prepared)
		}
		save := q
		save.Action, save.Revision = "save", rev
		for _, index := range []int{1, 2, 3, 5} {
			save.Adapters = append(save.Adapters, adapter{index, netip.MustParseAddr(fmt.Sprintf("10.0.%d.2", index)), "auto"})
		}
		saved := run(t.Context(), save, localProbe)
		if saved.State != "ok" {
			t.Fatal("save", i, saved)
		}
		rev = saved.Revision
	}
	got := run(t.Context(), request{Action: "inspect", PlanPath: q.PlanPath}, nil)
	raw, err := os.ReadFile(q.PlanPath)
	if err != nil || got.Revision != rev || len(got.Servers) != maxServers {
		t.Fatal("incomplete server list", err)
	}
	if _, err := remoteclient.LoadDesktopRoute(q.PlanPath, got.Servers[15].Exit, netip.AddrPort{}, sha256.Sum256(raw)); err != nil {
		t.Fatal("full managed plan rejected", err)
	}
}

func TestGatewayConcurrentManualEdit(t *testing.T) {
	q := fixture(t)
	if run(t.Context(), q, nil).Device == "" {
		t.Fatal("identity")
	}
	q.Action, q.Revision = "save", "empty"
	q.Adapters = []adapter{{1, netip.MustParseAddr("10.1.0.2"), "auto"}}
	first := run(t.Context(), q, localProbe)
	q.Revision, q.ServerID = first.Revision, q.Profile.id()
	before, err := os.ReadFile(q.PlanPath)
	if err != nil {
		t.Fatal(err)
	}
	custom := append(before, '\n')
	change := func(ctx context.Context, src carrier.Source, dst netip.AddrPort, pair *tls.Config, mode string, service netip.AddrPort) (remoteclient.ProbeResult, error) {
		if err := os.WriteFile(q.PlanPath, custom, 0600); err != nil {
			t.Error(err)
		}
		return localProbe(ctx, src, dst, pair, mode, service)
	}
	if run(t.Context(), q, change).Error != "conflict" {
		t.Fatal("manual changes during a probe were ignored")
	}
	for _, action := range []string{"delete", "rename", "clear_fallbacks"} {
		m := request{Action: action, ServerID: q.ServerID, PlanPath: q.PlanPath, Revision: revision(custom)}
		if action == "rename" {
			m.Name = new(string)
		}
		if got := run(t.Context(), m, nil); got.Error != "conflict" {
			t.Fatal("manual plan edited", action, got)
		}
	}
	if after, err := os.ReadFile(q.PlanPath); err != nil || !bytes.Equal(custom, after) {
		t.Fatal("custom plan overwritten", err)
	}
}

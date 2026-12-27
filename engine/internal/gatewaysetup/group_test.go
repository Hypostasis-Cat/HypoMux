package gatewaysetup

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/netip"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func TestClearFallbacksOffline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, expired := range []bool{false, true} {
			a, b := fixture(t), fixture(t)
			b.PlanPath = a.PlanPath
			b.Profile.Endpoint = "9.9.9.9:7443"
			// No probe is available. Both certificates may have expired
			// by the time the user needs to break the mutual reference.
			call := func(q request) reply { return run(t.Context(), q, nil) }
			for _, q := range []request{a, b} {
				q.Profile.Version, q.Profile.Target = 3, "dual"
				if r := call(q); r.Device == "" {
					t.Fatal("missing device", r.Error)
				}
			}
			left, right := a.Profile.id(), b.Profile.id()
			nics := []adapter{{2, netip.MustParseAddr("10.1.0.1"), "auto"}, {1, netip.MustParseAddr("10.2.0.1"), "quic"}}
			want := []server{
				{ID: left, Name: "First", Profile: *a.Profile, Adapters: nics, BondingMode: "speed", ServerSelection: "smart", FallbackIDs: []string{right}},
				{ID: right, Name: "Second", Profile: *b.Profile, Adapters: nics[:1], BondingMode: "latency", ServerSelection: "failover", FallbackIDs: []string{left}},
			}
			before := managed(want)
			if err := os.WriteFile(a.PlanPath, before, 0600); err != nil {
				t.Fatal(err)
			}
			if expired {
				time.Sleep(91 * 24 * time.Hour)
			}
			read := request{PlanPath: a.PlanPath, Action: "inspect"}
			info := call(read)
			if len(info.Servers) != 2 || (info.Servers[0].Error == "profile") != expired || (info.Servers[1].Error == "profile") != expired {
				t.Fatal("unexpected certificate status", info.Error, expired)
			}
			q := request{PlanPath: a.PlanPath, Action: "clear_fallbacks", Revision: revision(before), ServerID: left}
			del := q
			del.Action = "delete"
			for _, id := range []string{left, right} {
				del.ServerID = id
				if got := call(del); got.Error != "in_use" {
					t.Fatal("removed a referenced server", got)
				}
			}
			unknown := q
			unknown.ServerID = "gw_aaaaaaaaaaaaaaaaaaaa"
			if got := call(unknown); got.Error != "conflict" {
				t.Fatal("accepted unknown server", got)
			}
			var saved reply
			if expired {
				body, err := json.Marshal(q)
				var buf bytes.Buffer
				if err != nil || Run(t.Context(), bytes.NewReader(body), &buf) != 0 || json.Unmarshal(buf.Bytes(), &saved) != nil {
					t.Fatal("failed to dispatch offline reset")
				}
			} else {
				saved = call(q)
			}
			want[0].ServerSelection, want[0].FallbackIDs = "fixed", nil
			after, err := os.ReadFile(a.PlanPath)
			if err != nil || !bytes.Equal(after, managed(want)) || saved.State != "ok" || saved.Revision != revision(after) {
				t.Fatal("reset changed more than the selected list", err, saved)
			}
			if got := call(read); len(got.Servers) != 2 || (got.Servers[0].Error == "profile") != expired {
				t.Fatal("reset changed certificate validation", got.Error)
			}
			q.ServerID = right
			if got := call(q); got.Error != "conflict" {
				t.Fatal("accepted stale revision", got)
			}
			q.ServerID, q.Revision = left, saved.Revision
			if got := call(q); got.Error != "conflict" {
				t.Fatal("reset a server without candidates", got)
			}
			del.Revision = saved.Revision
			if got := call(del); got.State != "ok" || got.Revision != revision(managed(want[:1])) {
				t.Fatal("still unable to remove unreferenced peer", got)
			}
		}
	})
}

func TestClearFallbacksWorkerRejectsExtraFields(t *testing.T) {
	q := request{Action: "clear_fallbacks", PlanPath: fixture(t).PlanPath, ServerID: "gw_aaaaaaaaaaaaaaaaaaaa", Revision: strings.Repeat("a", 64)}
	raw, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	for _, rev := range []string{"", "empty", "abcd", strings.ToUpper(q.Revision)} {
		invalid := q
		invalid.Revision = rev
		if got := run(t.Context(), invalid, nil); got.Error != "invalid_request" {
			t.Errorf("accepted invalid revision %q", rev)
		}
	}
	for _, extra := range []string{
		`"profile":null`, `"adapters":[]`, `"name":""`, `"server_selection":"fixed"`,
		`"fallback_ids":[]`, `"bonding_mode":"auto"`, `"revision":"empty"`,
	} {
		var out bytes.Buffer
		body := strings.TrimSuffix(string(raw), "}") + "," + extra + "}"
		Run(t.Context(), strings.NewReader(body), &out)
		var r reply
		if json.Unmarshal(out.Bytes(), &r) != nil || r.Error != "invalid_request" {
			t.Errorf("accepted unexpected field %s", extra)
		}
	}
}

func TestSaveAndLoadGatewayGroup(t *testing.T) {
	a, b := fixture(t), fixture(t)
	b.PlanPath = a.PlanPath
	b.Profile.Endpoint = "9.9.9.9:7443"
	runOne := func(q request) reply { return run(t.Context(), q, localProbe) }
	revision := "empty"
	for i, q := range []*request{&a, &b} {
		q.Profile.Version, q.Profile.Target = 3, "dual"
		if reply := runOne(*q); reply.Device == "" {
			t.Fatal(reply)
		}
		q.Action, q.Revision = "save", revision
		q.Adapters = []adapter{{i + 1, netip.MustParseAddr([]string{"10.0.0.2", "10.0.1.2"}[i]), "auto"}}
		r := runOne(*q)
		if r.State != "ok" {
			t.Fatal(r)
		}
		revision = r.Revision
		q.ServerID = q.Profile.id()
	}
	a.Revision = revision
	a.ServerSelection = "smart"
	for _, ids := range [][]string{nil, {a.ServerID}, {b.ServerID, b.ServerID}, {"gw_aaaaaaaaaaaaaaaaaaaa"}} {
		a.FallbackIDs = ids
		if result := runOne(a); result.Error != "candidates" {
			t.Fatal("unauthorized group", result)
		}
	}
	a.FallbackIDs = []string{b.ServerID}
	a.BondingMode = "bad"
	if r := runOne(a); r.Error != "candidates" {
		t.Fatal("mode", r)
	}
	a.BondingMode = "latency"
	r := runOne(a)
	if r.State != "ok" {
		t.Fatal(r)
	}
	b.Revision = r.Revision
	b.ServerSelection, b.FallbackIDs = "failover", []string{a.ServerID}
	b.BondingMode = "failover"
	r = runOne(b)
	if r.State != "ok" {
		t.Fatal(r)
	}
	info := runOne(request{PlanPath: a.PlanPath, Action: "inspect"})
	if len(info.Servers) != 2 || info.Servers[0].ServerSelection != "smart" || info.Servers[1].FallbackIDs[0] != a.ServerID || info.Servers[0].BondingMode != "latency" {
		t.Fatal(info)
	}
	raw, err := os.ReadFile(a.PlanPath)
	if err != nil {
		t.Fatal(err)
	}
	e, err := remoteclient.LoadDesktopRoute(a.PlanPath, "remote_"+a.ServerID, netip.AddrPort{}, sha256.Sum256(raw))
	if err != nil {
		t.Fatal(err)
	}
	e.EnableMonitoring()
	for _, mask := range []string{"", "0", "00", "12", "ff", "01f"} {
		invalid := e
		if invalid.ApplyRouteApproval(mask) == nil {
			t.Fatalf("accepted invalid mask %q", mask)
		}
	}
	partial := e
	if err := partial.ApplyRouteApproval("01"); err != nil {
		t.Fatal(err)
	}
	partial.EnableMonitoring()
	if sample := partial.Samples(time.Now()); len(sample) != 1 || sample[0].ServerID != b.ServerID || sample[0].IfIndex != 2 {
		t.Fatal("offline primary retained", sample)
	}
	rows := e.Samples(time.Now())
	if len(rows) != 2 || rows[0].ServerID != a.ServerID || rows[1].ServerID != b.ServerID || rows[0].IfIndex != 1 || rows[1].IfIndex != 2 || e.Options.BondingMode != "latency" {
		t.Fatal("wrong membership", rows)
	}
	del := request{Action: "delete", PlanPath: a.PlanPath, Revision: r.Revision, ServerID: b.ServerID}
	if r := runOne(del); r.Error != "in_use" {
		t.Fatal("candidate removed", r)
	}
	a.ServerSelection, a.FallbackIDs, a.Revision = "fixed", nil, r.Revision
	r = runOne(a)
	if r.State != "ok" {
		t.Fatal("disable", r)
	}
	del.Revision = r.Revision
	if r := runOne(del); r.State != "ok" {
		t.Fatal("remove", r)
	}
	if _, err := remoteclient.LoadDesktopRoute(a.PlanPath, "remote_"+a.ServerID, netip.AddrPort{}, sha256.Sum256(raw)); err == nil {
		t.Fatal("stale approved digest")
	}
}

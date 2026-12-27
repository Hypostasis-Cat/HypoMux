package engineclient

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMultipathPrivateRouteDigest(t *testing.T) {
	const sum = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	q := MultipathRequest{Mode: "route", PlanSHA256: sum}
	if !q.ValidPlanDigest() {
		t.Fatal("rejected lowercase plan digest")
	}
	public, err := json.Marshal(struct{ MultipathRequest }{q})
	if err != nil || string(public) != `{"mode":"route","scheduler":""}` {
		t.Fatal("route digest visible outside the child pipe")
	}
	private, err := json.Marshal(multipathInput{MultipathRequest: q, Digest: q.PlanSHA256})
	var wire map[string]string
	if err != nil || json.Unmarshal(private, &wire) != nil || wire["plan_sha256"] != sum {
		t.Fatal("child did not receive reviewed plan digest")
	}
	q.Mode = "proxy"
	if q.ValidPlanDigest() {
		t.Fatal("manual tool accepted a TUN digest")
	}
	q.PlanSHA256 = ""
	if err := json.Unmarshal(private, &q); err != nil || q.PlanSHA256 != "" {
		t.Fatal("JSON caller could supply a private plan digest")
	}
	for _, invalid := range []string{"", sum[:63], strings.ToUpper(sum), sum[:63] + "g"} {
		q = MultipathRequest{Mode: "route", PlanSHA256: invalid}
		if r := runMultipath(t.Context(), "", q, nil); r.Error != "plan" {
			t.Fatal("attempted to start an unpinned worker")
		}
	}
}

func TestPrivateRouteSlots(t *testing.T) {
	q := MultipathRequest{Mode: "route", Target: "dual", PlanSHA256: strings.Repeat("a", 64), ApprovedSlots: "0f1"}
	if !q.ValidPlanDigest() {
		t.Fatal("valid approval rejected")
	}
	b, err := json.Marshal(q)
	if err != nil || strings.Contains(string(b), "0f1") {
		t.Fatal("unexpected public approval", err)
	}
	private, err := json.Marshal(multipathInput{MultipathRequest: q, Digest: q.PlanSHA256, Slots: q.ApprovedSlots})
	var received map[string]string
	if err != nil || json.Unmarshal(private, &received) != nil || received["approved_slots"] != q.ApprovedSlots {
		t.Fatal("child lost granted slots")
	}
	var public MultipathRequest
	if json.Unmarshal(private, &public) != nil || public.ApprovedSlots != "" {
		t.Fatal("public JSON supplied slot permissions")
	}
	for _, invalid := range []string{"0", "0000", "0F", "g", "fffff", " 1"} {
		q.ApprovedSlots = invalid
		if q.ValidPlanDigest() {
			t.Fatal("accepted malformed mask", invalid)
		}
	}
	q.ApprovedSlots, q.Target = "1", "public"
	if q.ValidPlanDigest() {
		t.Fatal("single-stack route accepted a mask")
	}
	q.Mode, q.PlanSHA256, q.Target = "proxy", "", "dual"
	if q.ValidPlanDigest() {
		t.Fatal("manual proxy accepted a mask")
	}
}

func TestMultipathReplyValidation(t *testing.T) {
	for _, c := range []struct {
		mode, raw string
		valid     bool
	}{
		{"proxy", `{"state":"listening","proxy":{"address":"127.0.0.1:21000","user":"sample","password":"test-sample-only"}}`, true},
		{"route", `{"state":"listening","proxy":{"address":"127.0.0.1:21000","user":"sample","password":"test-sample-only"}}`, true},
		{"route", `{"state":"listening","proxy":{"address":"127.0.0.1:21000","user":"sample","password":""}}`, false},
		{"proxy", `{"state":"listening","proxy":{"address":"0.0.0.0:21000","user":"sample","password":"test-sample-only"}}`, false},
		{"shared", `{"state":"listening","proxy":{"address":"127.0.0.1:21000","user":"sample","password":"test-sample-only"}}`, false},
		{"proxy", `{"state":"error","error":"plan","proxy":{"password":"test-sample-only"}}`, false},
		{"paired", `{"state":"error","error":"raw child error containing private data"}`, false},
		{"paired", `{"state":"completed","result":{"direction":"upload","mbps":1.2,"bytes":1048576,"paths":[{"bytes":1048628}]}}`, true},
		{"paired", `{"state":"completed","result":{"direction":"upload","mbps":1.2,"bytes":1048576,"paths":[{"bytes":1048576}]}}`, false},
	} {
		var r MultipathReply
		if err := json.Unmarshal([]byte(c.raw), &r); err != nil {
			t.Fatal(err)
		}
		if r.valid(MultipathRequest{Mode: c.mode, Scheduler: "eta"}) != c.valid {
			t.Fatal("unexpected child reply validation", c.mode, c.raw)
		}
	}
}

func TestMultipathCoreLoopback(t *testing.T) {
	path := os.Getenv("HYPOMUX_TEST_ENGINE_PATH")
	if path == "" {
		t.Skip("set HYPOMUX_TEST_ENGINE_PATH to a freshly built Core")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	unexpected := func(*MultipathProxy) { t.Fatal("unexpected listener") }
	// A missing plan must fail locally, without trying an arbitrary exit.
	q := MultipathRequest{Mode: "paired", Scheduler: "eta", ExitID: "remote_a", PlanPath: filepath.Join(t.TempDir(), "plan.json")}
	if r := runMultipath(ctx, path, q, unexpected); r.State != "error" || r.Error != "plan" {
		t.Fatalf("missing plan: %s/%s", r.State, r.Error)
	}
	q = MultipathRequest{Mode: "independent", Scheduler: "adaptive"}
	r := runMultipath(ctx, path, q, unexpected)
	if r.State != "completed" || r.Result == nil || r.Result.Adaptive == nil || len(r.Result.Paths) != 2 {
		t.Fatalf("loopback measurement: %s/%s", r.State, r.Error)
	}
	// Cancel while the worker is still sending. The result must not be
	// accepted, and the parent must reap the child before returning.
	short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	start := time.Now()
	if r = runMultipath(short, path, q, unexpected); r.State != "error" || short.Err() == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("cancellation: %s/%s after %v", r.State, r.Error, time.Since(start))
	}
}

func TestMultipathAdaptiveEvidence(t *testing.T) {
	var r MultipathReply
	if err := json.Unmarshal([]byte(`{"state":"completed","result":{"direction":"download","mbps":1.1,"bytes":1572864,
		"paths":[{"bytes":1200000},{"bytes":372976}],
		"adaptive":{"state":"shared","strategy":"primary","primary":1,"single_mbps":1.1,"joint_mbps":1.1,"rounds":2}}}`), &r); err != nil {
		t.Fatal(err)
	}
	q := MultipathRequest{Mode: "shared", Scheduler: "adaptive"}
	if !r.valid(q) {
		t.Fatal("consistent result rejected")
	}
	s := r.Result.Adaptive
	s.Rounds = 1
	if r.valid(q) {
		t.Fatal("single comparison accepted as shared")
	}
	s.Rounds, s.Primary = 2, 0
	if r.valid(q) {
		t.Fatal("primary strategy without a path")
	}
	s.State, s.Strategy, s.Primary = "limited", "multi", 1
	if r.valid(q) {
		t.Fatal("source-limited result selected a primary")
	}
	r.Result.Adaptive = nil
	if r.valid(q) {
		t.Fatal("missing evidence")
	}
}

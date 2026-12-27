package engineclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Local test certificate. The identity action must never dial its endpoint.
func gatewayProfile(t *testing.T) *GatewayProfile {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const name = "node.hypomux.invalid"
	template := x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	return &GatewayProfile{Version: 1, Endpoint: "8.8.8.8:7443", Target: "1.1.1.1:443",
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
}

func TestGatewayParseExactRequest(t *testing.T) {
	profile := gatewayProfile(t)
	request := GatewayRequest{Action: "save", Profile: profile, Revision: "empty",
		Adapters: []GatewayAdapter{{IfIndex: 3, Source: "10.0.0.2", Transport: "auto"}}}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, code := ParseGateway(data); code != "" {
		t.Fatal("rejected valid request", code)
	}
	for _, tc := range [][2]string{
		{`"action"`, `"action":"identity","action"`},
		{`"revision":"empty"`, `"revision":null`},
		{`"revision":"empty"`, `"revision":"guess"`},
		{`"profile"`, `"plan_path":"other.json","profile"`},
		{`"endpoint"`, `"Endpoint"`},
		{`"target"`, `"target":"1.1.1.1:443","target"`},
		{"8.8.8.8:7443", "127.0.0.1:7443"},
		{"1.1.1.1:443", "8.8.8.8:443"},
		{"1.1.1.1:443", "192.168.0.1:443"},
		{"1.1.1.1:443", "1.1.1.1:22"},
		{"BEGIN CERTIFICATE", "BEGIN PRIVATE KEY"},
		{"-----BEGIN CERTIFICATE", "secret\\n-----BEGIN CERTIFICATE"},
		{`"if_index"`, `"if_index":2,"if_index"`},
		{`"transport"`, `"Transport"`},
		{`"auto"`, `"http"`},
		{`"source_ipv4"`, `"id":"unexpected","source_ipv4"`},
		{`"10.0.0.2"`, `"127.0.0.1"`},
	} {
		if _, code := ParseGateway([]byte(strings.Replace(string(data), tc[0], tc[1], 1))); code == "" {
			t.Error("accepted change", tc)
		}
	}
	request.Adapters = append(request.Adapters, request.Adapters[0])
	data, _ = json.Marshal(request)
	if _, code := ParseGateway(data); code != "adapters" {
		t.Fatal("accepted duplicate source", code)
	}
	for _, invalid := range []string{`{"action":"inspect","plan_path":"test"}`, `{"action":"identity"}`, `{"action":"verify","adapters":[]}`, strings.Repeat(" ", gatewayLimit) + `{"action":"inspect"}`} {
		if _, code := ParseGateway([]byte(invalid)); code == "" {
			t.Fatal("accepted malformed request")
		}
	}
}

func TestGatewayReplyProjection(t *testing.T) {
	profile := gatewayProfile(t)
	const id = "remote_gw_0123456789abcdefabcd"
	hash := strings.Repeat("f", 64)
	adapters := []GatewayAdapter{{3, "10.0.0.2", "auto"}, {5, "10.0.0.4", "tcp"}}
	ok := GatewayPath{IfIndex: 3, Transport: "quic", RTTMS: 12, Kbps: 123}
	missing := GatewayPath{IfIndex: 5}
	tcp := GatewayPath{IfIndex: 5, Transport: "tcp", RTTMS: 15, Kbps: 156}
	encoded := base64.StdEncoding.EncodeToString([]byte(profile.Certificate))
	for i, tc := range []struct {
		action string
		reply  GatewayReply
		valid  bool
	}{
		{"inspect", GatewayReply{State: "ok", Revision: "empty"}, true},
		{"inspect", GatewayReply{State: "ok", Revision: hash, Profile: profile, Adapters: adapters, ExitID: id}, true},
		{"inspect", GatewayReply{State: "error", Error: "profile", Revision: hash}, true},
		{"inspect", GatewayReply{State: "ok", Device: encoded, Revision: hash}, false},
		{"identity", GatewayReply{State: "ok", Device: encoded}, true},
		{"identity", GatewayReply{State: "ok", Device: base64.StdEncoding.EncodeToString([]byte(profile.Certificate + "PRIVATE KEY"))}, false},
		{"identity", GatewayReply{State: "error", Error: "raw output"}, false},
		{"verify", GatewayReply{State: "ok", Paths: []GatewayPath{ok, missing}}, true},
		{"verify", GatewayReply{State: "ok", Paths: []GatewayPath{ok, ok}}, false},
		{"verify", GatewayReply{State: "ok", Paths: []GatewayPath{ok, {IfIndex: 5, Transport: "quic"}}}, false},
		{"verify", GatewayReply{State: "error", Error: "unreachable", Device: encoded}, false},
		{"save", GatewayReply{State: "error", Error: "unreachable", Paths: []GatewayPath{ok, missing}}, true},
		{"save", GatewayReply{State: "ok", Revision: hash, ExitID: id, Paths: []GatewayPath{ok, missing}}, false},
		{"save", GatewayReply{State: "ok", Revision: hash, ExitID: id, Paths: []GatewayPath{ok, tcp}}, true},
	} {
		q := GatewayRequest{Action: tc.action}
		if tc.action == "verify" || tc.action == "save" {
			q.Adapters = adapters
		}
		if tc.reply.valid(q) != tc.valid {
			t.Error("invalid response projection", i)
		}
	}
	var out gatewayOutput
	if _, err := out.Write(make([]byte, gatewayLimit+1)); err == nil || len(out.data) != 0 {
		t.Fatal("oversized child output retained")
	}
}

func TestGatewayServerMutations(t *testing.T) {
	const id = "gw_0123456789abcdefabcd"
	const other = "gw_abcdef0123456789abcd"
	rev := strings.Repeat("b", 64)
	name := "  东京  "
	q := GatewayRequest{Action: "rename", ServerID: id, Name: &name, Revision: rev}
	parse := func(r GatewayRequest) (GatewayRequest, string) {
		t.Helper()
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return ParseGateway(data)
	}
	if got, code := parse(q); code != "" || *got.Name != "东京" {
		t.Fatal("invalid rename", code)
	}
	name = ""
	if _, code := parse(q); code != "" {
		t.Fatal("could not reset display name", code)
	}
	for _, bad := range []string{"a\nb", strings.Repeat("网", 41), "x\u202ey"} {
		name = bad
		if _, code := parse(q); code == "" {
			t.Error("accepted invalid display name", bad)
		}
	}
	q.Name = nil
	if _, code := parse(q); code == "" {
		t.Fatal("rename without a name")
	}
	q.Action = "delete"
	if _, code := parse(q); code != "" {
		t.Fatal(code)
	}
	for _, bad := range []string{"", "remote_" + id, "../" + id, strings.ToUpper(id)} {
		q.ServerID = bad
		if _, code := parse(q); code == "" {
			t.Errorf("unexpected server selector %q", bad)
		}
	}
	q.ServerID = id
	q.Profile = gatewayProfile(t)
	if _, code := parse(q); code == "" {
		t.Fatal("delete smuggled a profile")
	}
	q.Action, q.Adapters, q.Name = "save", []GatewayAdapter{{3, "10.0.0.2", "auto"}}, new(string)
	if _, code := parse(q); code != "" {
		t.Fatal("edit rejected", code)
	}
	res := GatewayReply{State: "ok", Revision: rev, Servers: []GatewayServer{
		{ID: id, Name: "A", ExitID: "remote_" + id, Profile: *q.Profile, Adapters: q.Adapters},
		{ID: other, Name: "B", ExitID: "remote_" + other, Profile: *gatewayProfile(t), Adapters: q.Adapters, Error: "profile"},
	}}
	read := GatewayRequest{Action: "inspect"}
	if !res.valid(read) || res.valid(q) {
		t.Fatal("wrong operation received the server list")
	}
	res.Servers[1].ExitID = "remote_" + id
	if res.valid(read) {
		t.Fatal("mismatched exit ID accepted")
	}
	res.Servers[1] = res.Servers[0]
	if res.valid(read) {
		t.Fatal("duplicate server accepted")
	}
}

func TestGatewayPublicProfileAndSplitPaths(t *testing.T) {
	p := gatewayProfile(t)
	p.Version, p.Target = 2, "public"
	q := GatewayRequest{Action: "verify", Profile: p, Adapters: []GatewayAdapter{{3, "10.0.0.2", "split"}}}
	body, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	if _, code := ParseGateway(body); code != "" {
		t.Fatal("valid public profile rejected", code)
	}
	for _, pair := range [][2]string{
		{`"version":2`, `"version":1`}, {`"version":2`, `"version":3`},
		{`"public"`, `"1.1.1.1:443"`}, {`"public"`, `"PUBLIC"`},
		{"8.8.8.8:7443", "10.0.0.1:7443"}, {"8.8.8.8:7443", "8.8.8.8:443"},
	} {
		if _, code := ParseGateway([]byte(strings.Replace(string(body), pair[0], pair[1], 1))); code == "" {
			t.Fatal("accepted invalid gateway scope", pair)
		}
	}
	r := GatewayReply{State: "ok", Paths: []GatewayPath{{IfIndex: 3, Transport: "tcp", QUICReady: true}}}
	if !r.valid(q) {
		t.Fatal("split probe did not preserve TCP result and independent QUIC readiness")
	}
	r.Paths[0].Transport = "quic"
	if r.valid(q) {
		t.Fatal("QUIC substituted for a forced TCP path")
	}
	r.Paths[0].Transport = "tcp"
	q.Adapters[0].Transport = "tcp"
	if r.valid(q) {
		t.Fatal("reported UDP readiness on a TCP-only adapter")
	}
	q.Adapters[0].Transport = "split"
	q.Profile = gatewayProfile(t)
	legacy, _ := json.Marshal(q)
	if _, code := ParseGateway(legacy); code == "" {
		t.Fatal("legacy profile acquired split transport")
	}
}

func TestGatewayCoreOffline(t *testing.T) {
	path := os.Getenv("HYPOMUX_TEST_ENGINE_PATH")
	if path == "" {
		t.Skip("set HYPOMUX_TEST_ENGINE_PATH to a freshly built Core")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	plan := filepath.Join(t.TempDir(), "multipath", "plan.json")
	inspect := func() {
		t.Helper()
		if r := runGateway(ctx, path, plan, GatewayRequest{Action: "inspect"}); r.State != "ok" || r.Revision != "empty" {
			t.Fatal("inspect", r.State, r.Error)
		}
		if _, err := os.Stat(plan); !os.IsNotExist(err) {
			t.Fatal("unexpected plan write")
		}
	}
	inspect()
	q := GatewayRequest{Action: "identity", Profile: gatewayProfile(t)}
	r := runGateway(ctx, path, plan, q)
	if r.State != "ok" || r.Device == "" {
		t.Fatal("identity", r.State, r.Error)
	}
	if again := runGateway(ctx, path, plan, q); again.Device != r.Device {
		t.Fatal("device not reused")
	}
	entries, err := os.ReadDir(filepath.Dir(plan))
	if err != nil || len(entries) != 1 || !gatewayServerID.MatchString(entries[0].Name()) {
		t.Fatal("could not locate the temporary identity", err)
	}
	id := entries[0].Name()
	q.Profile.Version, q.Profile.Target = 2, "public"
	if public := runGateway(ctx, path, plan, q); public.State != "ok" || public.Device == "" || public.Device == r.Device {
		t.Fatal("public scope did not prepare a separate device identity", public.State, public.Error)
	}
	inspect()

	// A canonical plan emitted by the single-server wizard. The worker
	// must be able to inspect, rename and remove it without a network probe.
	legacy := fmt.Sprintf(`{"version":1,
		"nodes":[{"id":"%[1]s","endpoint":"8.8.8.8:7443","identity":"%[1]s","peer":"%[1]s/server.pem"}],
		"adapters":[{"id":"nic_1","if_index":1,"source_ipv4":"10.0.0.2","allow_nodes":["%[1]s"],"transport":"tcp"}],
		"remote_exits":[{"id":"remote_%[1]s","node_id":"%[1]s","adapter_ids":["nic_1"],"target":"1.1.1.1:443"}]}`, id)
	var raw bytes.Buffer
	if err := json.Indent(&raw, []byte(legacy), "", "  "); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plan, append(raw.Bytes(), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	read := GatewayRequest{Action: "inspect"}
	snapshot := runGateway(ctx, path, plan, read)
	if len(snapshot.Servers) != 1 || snapshot.Servers[0].ID != id || snapshot.ExitID != "remote_"+id {
		t.Fatal("legacy plan import", snapshot.State, snapshot.Error)
	}
	name := "香港"
	rename := GatewayRequest{Action: "rename", ServerID: id, Name: &name, Revision: snapshot.Revision}
	changed := runGateway(ctx, path, plan, rename)
	reloaded := runGateway(ctx, path, plan, read)
	if changed.State != "ok" || changed.Revision != reloaded.Revision || reloaded.ExitID != snapshot.ExitID ||
		len(reloaded.Servers) != 1 || reloaded.Servers[0].Name != name {
		t.Fatal("rename through Core", changed.State, changed.Error, reloaded.Error)
	}
	del := GatewayRequest{Action: "delete", ServerID: id, Revision: changed.Revision}
	if removed := runGateway(ctx, path, plan, del); removed.State != "ok" || removed.Revision != "empty" {
		t.Fatal("remove through Core", removed.State, removed.Error)
	}
	inspect()
}

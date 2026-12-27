package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/gatewaysetup"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// The two public addresses are only profile fields. The test listener, client
// and synthetic service below are all bound to loopback.
func setupGateway(t *testing.T) (string, string, string) {
	t.Helper()
	base := t.TempDir()
	server := filepath.Join(base, "gateway-data")
	args := []string{"setup", "-dir", server, "-endpoint", "9.9.9.9:7443", "-target", "8.8.8.8:443"}
	var data, again bytes.Buffer
	if err := run(t.Context(), args, &data); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), args, io.Discard); err == nil {
		t.Fatal("silently replaced server identity")
	}
	if err := run(t.Context(), []string{"profile", "-dir", server}, &again); err != nil || !bytes.Equal(data.Bytes(), again.Bytes()) {
		t.Fatal("profile cannot be re-exported", err)
	}
	var p map[string]any
	if err := json.Unmarshal(data.Bytes(), &p); err != nil || len(p) != 4 || p["version"] != float64(1) ||
		p["endpoint"] != "9.9.9.9:7443" || p["target"] != "8.8.8.8:443" ||
		bytes.Count(data.Bytes(), []byte("\n")) != 1 || bytes.Contains(data.Bytes(), []byte("PRIVATE KEY")) {
		t.Fatal("unexpected profile", err)
	}
	if err := identity.ValidatePeer([]byte(p["certificate"].(string)), true); err != nil {
		t.Fatal(err)
	}
	device, approval := importGateway(t, data.Bytes())
	return server, device, approval
}

// Feed both CLI profiles through the same JSON contract the desktop uses.
func importGateway(t *testing.T, profile []byte) (string, string) {
	t.Helper()
	plans := filepath.Join(t.TempDir(), "multipath")
	request, err := json.Marshal(map[string]any{
		"action": "identity", "plan_path": filepath.Join(plans, "plan.json"), "profile": json.RawMessage(profile),
	})
	if err != nil {
		t.Fatal(err)
	}
	var response bytes.Buffer
	var result struct{ State, Device string }
	if gatewaysetup.Run(t.Context(), bytes.NewReader(request), &response) != 0 ||
		json.Unmarshal(response.Bytes(), &result) != nil || result.State != "ok" || result.Device == "" {
		t.Fatal("desktop could not import the server profile", response.String())
	}
	devices, err := os.ReadDir(plans)
	if err != nil || len(devices) != 1 || !devices[0].IsDir() {
		t.Fatal("expected only the prepared device identity", err)
	}
	return filepath.Join(plans, devices[0].Name()), result.Device
}

func publicCertificate(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, identity.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestGatewayApproval(t *testing.T) {
	server, _, encoded := setupGateway(t)
	command := func(device string) error {
		return run(t.Context(), []string{"approve", "-dir", server, "-device", device}, io.Discard)
	}
	for _, bad := range []string{"", "malformed!", encoded + "\n", base64.StdEncoding.EncodeToString(publicCertificate(t, server))} {
		if err := command(bad); err == nil {
			t.Fatal("approved invalid public identity")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := run(ctx, []string{"gateway", "-dir", server, "-bind", "127.0.0.1"}, io.Discard); err == nil {
		t.Fatal("started without approval")
	}
	for range 2 {
		if err := command(encoded); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(t.TempDir(), "other")
	if _, err := identity.GenerateGateway(other, false); err != nil {
		t.Fatal(err)
	}
	if command(base64.StdEncoding.EncodeToString(publicCertificate(t, other))) == nil {
		t.Fatal("replaced the device without consent")
	}
	for _, flags := range [][]string{
		{"-budget", "-1"}, {"-sessions", "0"}, {"-sessions", "513"}, {"-kbps", "-1"},
		{"-idle", "0s"}, {"-idle", "25h"},
		{"-transport", "plain"}, {"-scheduler", "unknown"}, {"-bind", "::1"},
		{"-egress6-interface", "lo"},
	} {
		args := append([]string{"gateway", "-dir", server, "-bind", "127.0.0.1"}, flags...)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := run(ctx, args, io.Discard)
		cancel()
		if err == nil {
			t.Fatal("invalid options accepted", flags)
		}
	}
}

func TestGatewayDeploymentVersionPin(t *testing.T) {
	original := releaseVersion
	t.Cleanup(func() { releaseVersion = original })
	releaseVersion = "3.0.0-beta.8"
	var version bytes.Buffer
	if err := run(t.Context(), []string{"version"}, &version); err != nil || version.String() != releaseVersion+"\n" {
		t.Fatal("incorrect gateway release", version.String(), err)
	}
	dir := filepath.Join(t.TempDir(), "gateway-data")
	args := []string{"setup", "-dir", dir, "-endpoint", "9.9.9.9:7443", "-target", "dual"}
	for _, client := range []string{"3.0.0-beta.7", "3.0.0-rc.1", "3.0.0"} {
		err := run(t.Context(), append(args, "-client-version", client), io.Discard)
		if err == nil || !strings.Contains(err.Error(), client) || !strings.Contains(err.Error(), releaseVersion) {
			t.Fatalf("setup did not report both versions: %v", err)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("mismatched setup touched the gateway data directory")
		}
	}
	var initial, existing bytes.Buffer
	if err := run(t.Context(), append(args, "-client-version", releaseVersion), &initial); err != nil {
		t.Fatal(err)
	}
	// An application update must not invalidate or silently rewrite a pairing.
	releaseVersion = "3.0.0"
	if err := run(t.Context(), []string{"profile", "-dir", dir}, &existing); err != nil || !bytes.Equal(initial.Bytes(), existing.Bytes()) {
		t.Fatal("could not re-export an existing paired profile", err)
	}
}

func TestGatewayRejectsBadSetup(t *testing.T) {
	for _, pair := range [][2]string{
		{"9.9.9.9:7443", ""}, {"9.9.9.9:7443", "*"}, {"127.0.0.1:7443", "public"},
		{"9.9.9.9:443", "8.8.8.8:443"}, {"127.0.0.1:7443", "8.8.8.8:443"},
		{"9.9.9.9:7443", "10.1.1.1:443"}, {"9.9.9.9:7443", "9.9.9.9:80"},
		{"9.9.9.9:7443", "8.8.8.8:22"},
	} {
		dir := filepath.Join(t.TempDir(), "node")
		if run(t.Context(), []string{"setup", "-dir", dir, "-endpoint", pair[0], "-target", pair[1]}, io.Discard) == nil {
			t.Fatal("accepted", pair)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("created an identity for bad input")
		}
	}
}

func TestGatewayPublicSetup(t *testing.T) {
	testGatewayDynamicSetup(t, 2, "public")
}

func TestGatewayDualSetup(t *testing.T) {
	testGatewayDynamicSetup(t, 3, "dual")
}

func testGatewayDynamicSetup(t *testing.T, version int, grant string) {
	server := filepath.Join(t.TempDir(), "gateway")
	var initial, again bytes.Buffer
	args := []string{"setup", "-dir", server, "-endpoint", "9.9.9.9:7443"}
	if version == 3 {
		args = append(args, "-target", grant)
	}
	if err := run(t.Context(), args, &initial); err != nil {
		t.Fatal(err)
	}
	var p gatewayProfile
	if err := json.Unmarshal(initial.Bytes(), &p); err != nil || p.Version != version || p.Target != grant ||
		p.Endpoint.String() != "9.9.9.9:7443" || identity.ValidatePeer([]byte(p.Certificate), true) != nil {
		t.Fatal("invalid dynamic profile", err)
	}
	if err := run(t.Context(), []string{"profile", "-dir", server}, &again); err != nil || !bytes.Equal(initial.Bytes(), again.Bytes()) {
		t.Fatal("dynamic profile changed during re-export", err)
	}
	_, approval := importGateway(t, initial.Bytes())
	if err := run(t.Context(), []string{"approve", "-dir", server, "-device", approval}, io.Discard); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(server)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	opts := gatewayOptions{bind: "127.0.0.1", transport: "auto", scheduler: "adaptive", sessions: 127, idle: 20 * time.Minute}
	cfg, err := opts.config(root, p.gatewaySettings)
	if err != nil || !cfg.Dynamic || cfg.DualStack != (version == 3) || cfg.Egress6Interface != "" || cfg.Service.IsValid() || cfg.Target.IsValid() || cfg.Lifetime != 0 ||
		cfg.Options.IdleTimeout != opts.idle || cfg.MaxSessions != opts.sessions || !cfg.Options.Budget.Take(5<<30) || cfg.Options.Budget.Exhausted() {
		t.Fatal("unexpected public configuration", err)
	}
	const missing = "HypoMux-test-missing-egress-interface"
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err = run(ctx, []string{"gateway", "-dir", server, "-bind", "127.0.0.1", "-egress6-interface", missing}, io.Discard)
	want := "requires a dual-stack gateway"
	if version == 3 {
		want = missing
	}
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatal("unexpected IPv6 egress validation", err)
	}
	// Never interpret missing, empty or malformed on-disk grants as an
	// instruction to create an unrestricted pairing.
	for _, raw := range []string{
		`{"endpoint":"9.9.9.9:7443"}`,
		`{"endpoint":"9.9.9.9:7443","target":null}`,
		`{"endpoint":"9.9.9.9:7443","target":""}`,
		`{"endpoint":"9.9.9.9:7443","target":"0.0.0.0:0"}`,
		`{"endpoint":"9.9.9.9:7443","target":"8.8.8.8:443","target":"public"}`,
		`{"endpoint":"9.9.9.9:7443","Target":"public"}`,
		`{"endpoint":"9.9.9.9:7443","target":"public","origin":"8.8.8.8:443"}`,
	} {
		if err := os.WriteFile(filepath.Join(server, settingsFile), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run(t.Context(), []string{"profile", "-dir", server}, io.Discard); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

func TestGatewayLoopback(t *testing.T) {
	server, device, encoded := setupGateway(t)
	if err := run(t.Context(), []string{"approve", "-dir", server, "-device", encoded}, io.Discard); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(server)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	opts := gatewayOptions{bind: "127.0.0.1", transport: "auto", scheduler: "adaptive", budget: 1, sessions: 64, idle: 5 * time.Minute}
	cfg, err := opts.config(root, gatewaySettings{
		Endpoint: netip.MustParseAddrPort("9.9.9.9:7443"), Target: "8.8.8.8:443",
	})
	if err != nil || cfg.Listen.String() != "127.0.0.1:7443" || cfg.Target != cfg.Service || cfg.Options.ReadLimit != nil {
		t.Fatal("invalid config", err)
	}
	peer, err := identity.Load(device, filepath.Join(server, identity.Certificate), false)
	if err != nil {
		t.Fatal(err)
	}
	synthetic, err := mpbench.ListenTarget(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	defer synthetic.Close()
	cfg.Listen, cfg.PublicIP = netip.MustParseAddrPort("127.0.0.1:0"), netip.Addr{}
	cfg.Target, cfg.Service = synthetic.Addr(), mpbench.Service
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go synthetic.Serve(ctx)
	logs, done := make(sink, 10), make(chan error, 1)
	go func() { done <- opts.serve(ctx, cfg, logs) }()
	var ev struct {
		Listen netip.AddrPort `json:"listen"`
	}
	select {
	case data := <-logs:
		if err := json.Unmarshal(data, &ev); err != nil || !ev.Listen.Addr().IsLoopback() || ev.Listen.Port() == 0 {
			t.Fatal("unexpected gateway address", err)
		}
	case err := <-done:
		t.Fatal("gateway failed", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	source := carrier.Source{IP: ev.Listen.Addr()}
	for _, transport := range []string{"tcp", "quic", "auto"} {
		result, err := remoteclient.Probe(ctx, source, ev.Listen, peer, transport, cfg.Service)
		if err != nil || transport != "auto" && result.Transport != transport {
			t.Fatal(transport, result, err)
		}
	}
	if synthetic.Count() != 0 {
		t.Fatal("a probe opened the target")
	}
	exit := remoteclient.Exit{Identity: peer, Node: ev.Listen, Service: cfg.Service, Sources: []carrier.Source{source}}
	if _, err := mpbench.Run(ctx, exit, mpbench.Request{Up: 1024, Down: 1024}, nil); err == nil {
		t.Fatal("exceeded configured byte budget")
	}
	select {
	case err := <-done:
		if !errors.Is(err, flow.ErrQuota) {
			t.Fatal("expected budget failure", err)
		}
	case <-ctx.Done():
		t.Fatal("gateway failed to stop on exhausted budget")
	}
	close(logs)
	for line := range logs {
		if bytes.Contains(line, []byte(`"event":"budget_exhausted"`)) {
			return
		}
	}
	t.Fatal("no budget exhaustion log")
}

package mpdesktop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func TestRejectRequests(t *testing.T) {
	for _, s := range []string{
		`{}`, `null`, `{"mode":"independent","scheduler":"bad"}`,
		`{"mode":"independent","mode":"shared","scheduler":"adaptive"}`,
		`{"Mode":"independent","scheduler":"eta"}`,
		`{"mode":"independent","scheduler":"eta"}{}`,
		`{"mode":"independent","scheduler":"eta","target":""}`,
		`{"mode":"shared","scheduler":"eta","plan_path":"secret"}`,
		`{"mode":"paired","scheduler":"balanced","exit_id":"local","plan_path":"secret"}`,
		`{"mode":"proxy","scheduler":"adaptive","target":"secret"}`,
		`{"mode":"proxy","scheduler":"adaptive","password":"secret"}`,
		strings.Repeat("x", 16<<10),
	} {
		var out bytes.Buffer
		if Run(t.Context(), nil, strings.NewReader(s+"\n"), &out) == 0 || out.String() != `{"state":"error","error":"invalid_request"}`+"\n" {
			t.Fatalf("unexpected response %q", out.String())
		}
	}
}

func TestProxyRequiresPrivatePipes(t *testing.T) {
	input, send, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer send.Close()
	defer input.Close()
	if _, err := io.WriteString(send, `{"mode":"proxy","scheduler":"eta","plan_path":"secret","exit_id":"remote_a","target":"1.1.1.1:443"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if Run(t.Context(), nil, input, &out) == 0 || out.String() != `{"state":"error","error":"unavailable"}`+"\n" {
		t.Fatal("non-pipe output must fail before opening a plan")
	}
	if _, err := input.Stat(); err == nil {
		t.Fatal("command left the stdin watcher open")
	}
}

func TestRejectIncompleteDesktopMeasurement(t *testing.T) {
	flowStats := &flow.Stats{Paths: []flow.PathStats{{Delivered: 1024 + 52}}}
	valid := mpbench.Measurement{Bytes: 1024, Measured: 1024, Seconds: 0.125, Mbps: 0.065536, MaxGapMS: 125}
	if _, err := summarize("upload", &valid, flowStats); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*mpbench.Measurement){
		func(m *mpbench.Measurement) { m.Measured-- },
		func(m *mpbench.Measurement) { m.MaxGapMS = -1 },
		func(m *mpbench.Measurement) { m.MaxGapMS = 126 },
	} {
		m := valid
		change(&m)
		if _, err := summarize("upload", &m, flowStats); err == nil {
			t.Fatal("accepted inconsistent remote measurement", m)
		}
	}
}

type session struct {
	in   *os.File
	out  *bufio.Reader
	done chan int
}

func launch(t *testing.T, req map[string]string) *session {
	t.Helper()
	input, send, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	output, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	s := &session{in: send, out: bufio.NewReader(output), done: make(chan int, 1)}
	t.Cleanup(func() { cancel(); send.Close(); output.Close() })
	go func() {
		code := Run(ctx, nil, input, write)
		write.Close()
		s.done <- code
	}()
	if err := json.NewEncoder(send).Encode(req); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *session) read(t *testing.T) response {
	t.Helper()
	b, err := s.out.ReadBytes('\n')
	var r response
	if err != nil || json.Unmarshal(b, &r) != nil || bytes.Contains(b, []byte("secret")) {
		t.Fatal("invalid or unsanitized output", err)
	}
	return r
}

func (s *session) wait(t *testing.T, success bool) {
	t.Helper()
	select {
	case code := <-s.done:
		if (code == 0) != success {
			t.Fatal("exit", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("command failed to exit")
	}
	if _, err := s.out.ReadByte(); err != io.EOF {
		t.Fatal("extra output")
	}
}

func TestLocalScenarios(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"independent", "shared"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			s := launch(t, map[string]string{"mode": mode, "scheduler": "adaptive"})
			reply := s.read(t)
			r := reply.Result
			if reply.State != "completed" || r == nil || r.Direction != "download" || r.Bytes != 1536<<10 || r.Mbps <= 0 || r.Adaptive == nil || len(r.Paths) != 2 || r.Paths[0].Bytes+r.Paths[1].Bytes != r.Bytes+112 {
				t.Fatalf("bad result: %+v %+v", reply, r)
			}
			t.Logf("%.3f Mbps, paths %+v, decision %+v", r.Mbps, r.Paths, *r.Adaptive)
			a := r.Adaptive
			if r.Paths[0].Bytes == 0 || r.Paths[1].Bytes == 0 || a.SingleMbps <= 0 || a.JointMbps <= 0 || a.Rounds < 1 {
				t.Fatal("missing two-path calibration")
			}
			switch a.State {
			case "independent":
				if mode != "independent" || a.Rounds < 2 || a.Strategy != "multi" || a.Primary != 0 || a.JointMbps <= a.SingleMbps {
					t.Fatal("independent capacity left idle")
				}
			case "shared":
				if mode != "shared" || a.Rounds < 2 || a.Strategy != "primary" || a.Primary < 1 || a.Primary > len(r.Paths) ||
					r.Paths[a.Primary-1].Bytes <= r.Bytes/2 {
					t.Fatal("shared link did not move traffic to the preferred path")
				}
			case "limited", "unknown":
				// The shared source is paced below either path's capacity. Delayed
				// ACKs can leave a window below the cap or the two rounds at odds.
				// TestAdaptiveDesktopSharedWindow covers both outcomes on a fixed clock.
				if mode != "shared" || a.Strategy != "multi" || a.Primary != 0 || (a.State == "unknown" && a.Rounds < 2) {
					t.Fatal("unexpected fallback after calibration")
				}
			default:
				t.Fatalf("unexpected adaptive state %q", a.State)
			}
			s.wait(t, true)
		})
	}
}

func TestStopDuringMeasurement(t *testing.T) {
	s := launch(t, map[string]string{"mode": "independent", "scheduler": "balanced"})
	s.in.Close()
	if r := s.read(t); r.State != "error" || r.Result != nil {
		t.Fatal("success after EOF")
	}
	s.wait(t, false)
}

func TestMissingPlan(t *testing.T) {
	s := launch(t, map[string]string{"mode": "paired", "scheduler": "eta", "plan_path": filepath.Join(t.TempDir(), "secret.json"), "exit_id": "remote_a"})
	if r := s.read(t); r.State != "error" || r.Error != "plan" {
		t.Fatal(r)
	}
	s.wait(t, false)
}

func pair(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, role := range []string{"device", "node"} {
		if _, err := identity.Generate(filepath.Join(dir, role), role == "node"); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func writePlan(t *testing.T, dir string, endpoint netip.AddrPort, source remoteclient.Adapter) string {
	t.Helper()
	source.ID, source.Nodes = "first", []string{"server"}
	p := remoteclient.Plan{Version: 1,
		Nodes:    []remoteclient.Node{{ID: "server", Endpoint: endpoint, Identity: "device", Peer: "node/identity.pem"}},
		Adapters: []remoteclient.Adapter{source},
		Exits:    []remoteclient.Binding{{ID: "remote_a", Node: "server", Adapters: []string{"first"}}},
	}
	return savePlan(t, dir, p)
}

func savePlan(t *testing.T, dir string, p remoteclient.Plan) string {
	t.Helper()
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "secret.json")
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func benchNode(t *testing.T, budget uint64) (string, netip.AddrPort, *mpbench.Target) {
	t.Helper()
	dir := pair(t)
	node, err := identity.Load(filepath.Join(dir, "node"), filepath.Join(dir, "device", identity.Certificate), true)
	if err != nil {
		t.Fatal(err)
	}
	target, err := mpbench.ListenTarget(budget)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(target.Close)
	server, err := relay.Listen(relay.Config{Listen: mpbench.Loopback(), Identity: node, Service: mpbench.Service, Target: target.Addr()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 2)
	go func() { done <- server.Serve(ctx) }()
	go func() { done <- target.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	})
	return dir, server.Addr(), target
}

func TestPairedLoopback(t *testing.T) {
	t.Parallel()
	dir, endpoint, target := benchNode(t, 1<<20)
	path := writePlan(t, dir, endpoint, remoteclient.Adapter{Source: mpbench.Loopback().Addr()})
	s := launch(t, map[string]string{"mode": "paired", "plan_path": path, "exit_id": "remote_a", "scheduler": "eta"})
	reply := s.read(t)
	r := reply.Result
	if reply.State != "completed" || r == nil || r.Direction != "upload" || r.Bytes != 1<<20 || r.Mbps <= 0 || r.Adaptive != nil || len(r.Paths) != 1 || r.Paths[0].Bytes != r.Bytes+52 {
		t.Fatalf("bad upload: %+v %+v", reply, r)
	}
	s.wait(t, true)
	if target.Count() != 1 || target.Reserved() != 1<<20 {
		t.Fatal("wrong transfer size or extra target dial")
	}
}

func TestProxyReadinessAndRevocation(t *testing.T) {
	// Public literals exercise the policy only. This fixture has no usable
	// adapter and does not send a CONNECT or make any remote socket.
	dir := pair(t)
	path := writePlan(t, dir, netip.MustParseAddrPort("8.8.8.8:7443"), remoteclient.Adapter{Index: 1 << 30, Source: netip.MustParseAddr("192.0.2.20")})
	req := map[string]string{"mode": "proxy", "plan_path": path, "exit_id": "remote_a", "scheduler": "adaptive", "target": "127.0.0.1:443"}
	rejected := launch(t, req)
	if r := rejected.read(t); r.State != "error" || r.Error != "target" {
		t.Fatal("unsafe target accepted")
	}
	rejected.wait(t, false)
	req["target"] = "1.1.1.1:443"
	verifyLiveListener(t, launch(t, req))
}

func verifyLiveListener(t *testing.T, s *session) {
	t.Helper()
	reply := s.read(t)
	p := reply.Proxy
	if reply.State != "listening" || p == nil || p.User == "" || len(p.Password) < 16 || !strings.HasPrefix(p.Address, "127.0.0.1:") {
		t.Fatal("proxy did not return private loopback credentials", reply.Error)
	}
	c, err := net.DialTimeout("tcp4", p.Address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = c.Write([]byte{5, 1, 2}); err != nil {
		t.Fatal(err)
	}
	var b [2]byte
	if _, err = io.ReadFull(c, b[:]); err != nil || b != [2]byte{5, 2} {
		t.Fatal("SOCKS authentication required", err)
	}
	auth := append([]byte{1, byte(len(p.User))}, p.User...)
	auth = append(auth, byte(len(p.Password)))
	if _, err = c.Write(append(auth, p.Password...)); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(c, b[:]); err != nil || b != [2]byte{1, 0} {
		t.Fatal("generated credentials did not authenticate", err)
	}
	// Withhold CONNECT. EOF must revoke even an authenticated live client.
	s.in.Close()
	s.wait(t, true)
	if _, err = c.Read(b[:]); err == nil {
		t.Fatal("client still open")
	}
	if reopened, err := net.DialTimeout("tcp4", p.Address, 100*time.Millisecond); err == nil {
		reopened.Close()
		t.Fatal("proxy still listening")
	}
}

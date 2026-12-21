package services_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agent"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/ui"
	"golang.org/x/net/proxy"
)

// Real Agent and child Core, without exposing a second desktop control pipe,
// touching system proxy settings or requiring a WebView process.
func TestAgentReattachPreservesTCPAndUDPThroughRealCore(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	a, err := agent.New(agent.Host{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	}()
	links := []services.AdapterView{{
		ID: "local", Name: "local", Address: "127.0.0.1", Selected: true, Operational: true, Weight: 1,
	}}
	services.ConfigureLoopbackProxyForTest(t, a.Engine, &links)
	cfg := a.Settings.Cached()
	if cfg.SystemProxyTakeover {
		t.Fatal("loopback test must not take over the system proxy")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	attach := func() agentclient.Application {
		t.Helper()
		client := agentclient.Client{Dial: func(call context.Context) (net.Conn, error) {
			conn, server := net.Pipe()
			go func() {
				defer server.Close()
				var req control.Request
				if control.ReadMessage(server, &req) == nil {
					resp := a.Handle(call, control.Peer{Role: control.Desktop}, req)
					_ = control.WriteMessage(server, resp)
				}
			}()
			return conn, nil
		}}
		app, _, err := agentclient.Connect(ctx, client)
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	first := attach()
	req, _ := control.NewRequest("network.start", "proxy")
	op, err := first.Run(ctx, req, true)
	if err != nil {
		t.Fatal(err)
	}
	var start observe.EngineSnapshot
	if err := json.Unmarshal(op.Result, &start); err != nil || start.StartedAt.IsZero() || start.Phase != "running" {
		t.Fatalf("start: %v, %+v", err, start)
	}
	endpoint := net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.SOCKSPort))
	tcp := openTestTCPStream(t, ctx, endpoint)
	udp := openTestUDPAssociation(t, endpoint)
	var last observe.View
	for i := range 12 {
		// Transfer while no UI is watching. Never redial a data connection.
		tcp(byte(i))
		udp(byte(i))
		app := attach()
		if app.AgentID != first.AgentID {
			t.Fatal("reattach switched Agent")
		}
		bridge := ui.New(app, nil)
		raw, err := bridge.Invoke("state.view", "[]")
		if err != nil {
			t.Fatal(err)
		}
		var view observe.View
		if err := json.Unmarshal([]byte(raw), &view); err != nil || view.AgentID != app.AgentID ||
			view.Snapshot.Stale || view.Snapshot.Phase != "running" || !view.Snapshot.StartedAt.Equal(start.StartedAt) ||
			view.Sequence < last.Sequence || view.Snapshot.SessionBytes < last.Snapshot.SessionBytes {
			t.Fatalf("lost session on reattach %d: %+v, %v", i, view, err)
		}
		last = view
	}
	// Let the Agent sample the real byte counters instead of assuming the
	// foreground client forces a new sample on every connection.
	for last.Snapshot.SessionBytes == 0 || len(last.History) < 2 {
		r, _ := control.NewRequest("state.wait", last.Sequence)
		raw, err := first.Invoke(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		last = observe.View{}
		if err := json.Unmarshal(raw, &last); err != nil || !last.Snapshot.StartedAt.Equal(start.StartedAt) || last.Snapshot.Stale {
			t.Fatal("lost stream history", err, last)
		}
	}
	tcp(12)
	udp(12)
	result, err := attach().Get(ctx, req.ID, false)
	if err != nil || result.State != "succeeded" || !result.Started.Equal(op.Started) {
		t.Fatal("lost original operation", result, err)
	}
	stop, _ := control.NewRequest("network.stop")
	if _, err := attach().Run(ctx, stop, true); err != nil || a.State().Snapshot.Phase != "stopped" {
		t.Fatal("stop", err, a.State().Snapshot.Phase)
	}
}

func openTestTCPStream(t *testing.T, ctx context.Context, endpoint string) func(byte) {
	t.Helper()
	dst, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	d, err := proxy.SOCKS5("tcp", endpoint, nil, &net.Dialer{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	client, err := d.(proxy.ContextDialer).DialContext(ctx, "tcp", dst.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	_ = dst.SetDeadline(time.Now().Add(3 * time.Second))
	server, err := dst.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return func(seq byte) {
		t.Helper()
		limit := time.Now().Add(3 * time.Second)
		_ = client.SetDeadline(limit)
		_ = server.SetDeadline(limit)
		data := bytes.Repeat([]byte{seq}, 32<<10)
		if _, err := server.Write(data); err != nil {
			t.Fatal(err)
		}
		read := make([]byte, len(data))
		if _, err := io.ReadFull(client, read); err != nil || !bytes.Equal(read, data) {
			t.Fatal("lost original TCP stream", seq, err)
		}
	}
}

func openTestUDPAssociation(t *testing.T, endpoint string) func(byte) {
	t.Helper()
	controlConn, err := net.DialTimeout("tcp4", endpoint, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = controlConn.Close() })
	_ = controlConn.SetDeadline(time.Now().Add(3 * time.Second))
	exchange := func(request []byte, size int) []byte {
		t.Helper()
		if _, err := controlConn.Write(request); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, size)
		if _, err := io.ReadFull(controlConn, reply); err != nil || reply[0] != 5 || reply[1] != 0 {
			t.Fatal("SOCKS UDP association", reply, err)
		}
		return reply
	}
	exchange([]byte{5, 1, 0}, 2)
	reply := exchange([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}, 10)
	_ = controlConn.SetDeadline(time.Time{})
	relay := &net.UDPAddr{IP: net.IP(reply[4:8]), Port: int(binary.BigEndian.Uint16(reply[8:]))}
	if reply[3] != 1 || !relay.IP.IsLoopback() {
		t.Fatal("unexpected relay", relay)
	}
	listen := func() *net.UDPConn {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	client, server := listen(), listen()
	header := binary.BigEndian.AppendUint16([]byte{0, 0, 0, 1, 127, 0, 0, 1}, uint16(server.LocalAddr().(*net.UDPAddr).Port))
	var source netip.AddrPort
	return func(seq byte) {
		t.Helper()
		limit := time.Now().Add(3 * time.Second)
		_ = client.SetDeadline(limit)
		_ = server.SetDeadline(limit)
		payload := []byte(fmt.Sprintf("datagram-%d", seq))
		packet := append(header, payload...)
		if _, err := client.WriteToUDP(packet, relay); err != nil {
			t.Fatal(err)
		}
		var buf [128]byte
		n, peer, err := server.ReadFromUDPAddrPort(buf[:])
		if err != nil || !bytes.Equal(buf[:n], payload) || (source.IsValid() && peer != source) {
			t.Fatal("lost original UDP flow", seq, source, peer, err)
		}
		source = peer
		if _, err := server.WriteToUDPAddrPort(payload, peer); err != nil {
			t.Fatal(err)
		}
		n, _, err = client.ReadFromUDPAddrPort(buf[:])
		if err != nil || !bytes.Equal(buf[:n], packet) {
			t.Fatal("lost original UDP reply", seq, err)
		}
	}
}

package remoteclient_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// This runs the real bundled router without TUN or a system proxy. Both
// documentation IPs terminate at the test listeners, never at the OS dialer.
func TestBundledSingBoxPairedExits(t *testing.T) {
	a := newFixture(t, 2, flow.Options{})
	b := newFixtureFor(t, 1, flow.Options{}, netip.MustParseAddrPort("192.0.2.2:7443"))
	echo := func(c *net.TCPConn) { _, _ = io.Copy(c, c); _ = c.CloseWrite() }
	a.start(echo)
	b.start(echo)
	port := listen(t)
	addr := port.Addr().String()
	auth := remoteclient.NewCredentials()
	type obj = map[string]any
	outbound := func(f *fixture, tag string) obj {
		return obj{"type": "socks", "tag": tag, "version": "5", "network": "tcp", "server": "127.0.0.1",
			"server_port": f.app.Addr().(*net.TCPAddr).Port, "username": f.auth.User, "password": f.auth.Password}
	}
	config, err := json.Marshal(obj{
		"log": obj{"disabled": true},
		"inbounds": []obj{{"type": "socks", "tag": "lab", "listen": "127.0.0.1", "listen_port": port.Addr().(*net.TCPAddr).Port,
			"users": []obj{{"username": auth.User, "password": auth.Password}}}},
		"outbounds": []obj{outbound(a, "remote_a"), outbound(b, "remote_b")},
		"route": obj{"rules": []obj{
			{"ip_cidr": "192.0.2.1/32", "action": "route", "outbound": "remote_a"},
			{"ip_cidr": "192.0.2.2/32", "action": "route", "outbound": "remote_b"},
			{"action": "reject"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	binary, err := filepath.Abs(filepath.Join("..", "..", "..", "bin", "sing-box.exe"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	port.Close()
	cmd := exec.CommandContext(ctx, binary, "run", "-c", "stdin")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stdin = bytes.NewReader(config)
	cmd.Dir = t.TempDir()
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	dialer, err := proxy.SOCKS5("tcp", addr, &proxy.Auth{User: auth.User, Password: auth.Password}, &net.Dialer{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		probe, e := net.DialTimeout("tcp4", addr, 100*time.Millisecond)
		if e == nil {
			probe.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("bundled sing-box did not start")
		}
		time.Sleep(25 * time.Millisecond)
	}
	dial := func(f *fixture) (net.Conn, error) {
		return dialer.(proxy.ContextDialer).DialContext(ctx, "tcp", f.exit.Service.String())
	}
	exchange := func(c net.Conn) {
		c.SetDeadline(time.Now().Add(4 * time.Second))
		payload := make([]byte, 256<<10)
		rand.Read(payload)
		if _, err := c.Write(payload); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(payload, got) {
			t.Fatalf("authenticated route failed: %v", err)
		}
	}
	first, err := dial(a)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	exchange(first)
	second, err := dial(b)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	exchange(second)
	if a.accepts.Load() != 1 || b.accepts.Load() != 1 {
		t.Fatal("wrong node")
	}
	// Prevent new connections to B. Even if the SOCKS implementation returns
	// early success, no data may arrive at A, and A's existing flow must work.
	b.app.Close()
	c, err := dial(b)
	if err == nil {
		c.SetDeadline(time.Now().Add(1500 * time.Millisecond))
		_, _ = c.Write([]byte{1})
		data, readErr := io.ReadAll(c)
		c.Close()
		if len(data) != 0 {
			t.Fatal("unavailable exit leaked data")
		}
		if e, ok := readErr.(net.Error); ok && e.Timeout() {
			t.Fatal("unavailable exit hung")
		}
	}
	exchange(first)
	a.app.SetDeadline(time.Now().Add(200 * time.Millisecond))
	if c, err := a.app.AcceptTCP(); err == nil {
		c.Close()
		t.Fatal("B fell back to A")
	}
	first.Close()
	second.Close()
	for _, f := range []*fixture{a, b} {
		r := wait(t, f.client)
		if r.err != nil || f.accepts.Load() != 1 {
			t.Fatal(r.err, f.accepts.Load())
		}
		for _, p := range r.stats.Paths {
			if p.Delivered == 0 || p.Received == 0 {
				t.Fatal("unused authorized path", p)
			}
		}
	}
}

package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// Run the bundled router against a genuine authenticated SOCKS5 outbound.
// All endpoints, including the mapped origin, remain on loopback. No TUN.
func TestBundledSingBoxGatewayUDP(t *testing.T) {
	t.Run("public", func(t *testing.T) { testBundledUDP(t, udpOne) })
	t.Run("dual", func(t *testing.T) { testBundledUDP(t, udpSix) })
}

func testBundledUDP(t *testing.T, dst netip.AddrPort) {
	dual := dst.Addr().Is6()
	cidr := netip.PrefixFrom(dst.Addr(), dst.Addr().BitLen()).String()
	f := udpFixtureFor(t, []string{"split"}, flow.Options{Budget: flow.NewMeter()}, dual, nil)
	ingress, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(udpLoop))
	if err != nil {
		t.Fatal(err)
	}
	address := ingress.Addr().String()
	port := ingress.Addr().(*net.TCPAddr).Port
	ingress.Close()
	auth := remoteclient.NewCredentials()
	type obj = map[string]any
	config, err := json.Marshal(obj{
		"log": obj{"disabled": true},
		"inbounds": []obj{{"type": "socks", "listen": "127.0.0.1", "listen_port": port,
			"users": []obj{{"username": auth.User, "password": auth.Password}}}},
		"outbounds": []obj{{"type": "socks", "tag": "remote_gw", "version": "5", "server": "127.0.0.1",
			"server_port": f.proxy.Addr().(*net.TCPAddr).Port, "username": f.auth.User, "password": f.auth.Password}},
		"route": obj{"rules": []obj{
			{"ip_cidr": cidr, "action": "route", "outbound": "remote_gw", "udp_connect": true},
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
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "run", "-c", "stdin")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Dir = t.TempDir()
	cmd.Stdin = bytes.NewReader(config)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	until := time.Now().Add(4 * time.Second)
	for {
		probe, err := net.DialTimeout("tcp4", address, 100*time.Millisecond)
		if err == nil {
			probe.Close()
			break
		}
		if time.Now().After(until) {
			t.Fatal("router did not start")
		}
		time.Sleep(25 * time.Millisecond)
	}
	_, sock := associate(t, address, auth, netip.AddrPort{})
	if sock == nil {
		t.Fatal("router denied UDP")
	}
	udpExchange(t, sock, dst, bytes.Repeat([]byte{0, 1, 2}, 420))
	if f.exits.Load()+f.exits6.Load() != 1 || f.budget.Used() != 2520 {
		t.Fatal("unexpected traffic", f.exits.Load(), f.budget.Used())
	}
}

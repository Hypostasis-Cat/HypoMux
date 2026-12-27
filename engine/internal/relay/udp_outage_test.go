//go:build multipathintegration

package relay

import (
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
)

// Drop every packet on the only interface, including all subsequent JOIN
// attempts. Both endpoints must release the mapping after the grace period.
func TestUDPBondOutageExpires(t *testing.T) {
	var blocked atomic.Bool
	f := udpFixtureFor(t, []string{"split"}, flow.Options{Budget: flow.NewMeter()}, true, func(pc net.PacketConn) net.PacketConn {
		return &udpBlackhole{pc, &blocked}
	})
	c, sock := associate(t, f.proxy.Addr().String(), f.auth, netip.AddrPort{})
	if sock == nil {
		t.Fatal("single UDP path rejected")
	}
	udpExchange(t, sock, udpOne, []byte("initial"))
	blocked.Store(true)
	waitUDPPath(t, f, 0, "offline")
	at := time.Now()
	c.SetDeadline(at.Add(10 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF || time.Since(at) < 7500*time.Millisecond {
		t.Fatalf("SOCKS lifetime after outage=%s, err=%v", time.Since(at), err)
	}
	select {
	case stats := <-f.results:
		if stats.Received != 7 || stats.Sent != 7 || f.exits.Load() != 1 {
			t.Fatal("unexpected UDP replay", stats)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gateway did not release the UDP mapping")
	}
	f.node.mu.Lock()
	defer f.node.mu.Unlock()
	if f.node.udpSessions != 0 || len(f.node.bonds) != 0 {
		t.Fatal("leaked UDP session after outage")
	}
}

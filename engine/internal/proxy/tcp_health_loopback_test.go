package proxy

import (
	"context"
	"net"
	"os"
	"testing"
	"time"
)

// Keep an actual IPv6 stream alive while only new IPv6 connections on
// one logical link fail. All successful sockets stay on loopback.
func TestTCPAdmissionDualStackStreamSurvivesIPv6Pause(t *testing.T) {
	requireIPv6Loopback(t, "tcp6")
	ipv4, close4 := startEchoServer(t)
	defer close4()
	ipv6, close6 := startEchoServerIPv6(t)
	defer close6()

	a := Adapter{Name: "a", SourceIP: "127.0.0.1", SourceIPv6: "::1"}
	b := Adapter{Name: "b", SourceIP: "127.0.0.2", SourceIPv6: "2001:db8::2"}
	srv, err := New(Config{Adapters: []Adapter{a, b}, Strategy: StrategyRoundRobin})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	srv.health.now = func() time.Time { return now }
	timeoutA := false
	failures := 0
	srv.dialTCP = func(ctx context.Context, d *net.Dialer, _ string) (net.Conn, error) {
		source := d.LocalAddr.(*net.TCPAddr).IP
		if source.To4() != nil {
			return d.DialContext(ctx, "tcp4", ipv4)
		}
		if source.Equal(net.IPv6loopback) {
			if timeoutA {
				failures++
				return nil, os.ErrDeadlineExceeded
			}
		} else {
			// Only one IPv6 loopback address exists. The second link and the
			// destination prefixes below are synthetic scheduler identities.
			d.LocalAddr = &net.TCPAddr{IP: net.IPv6loopback}
		}
		return d.DialContext(ctx, "tcp6", ipv6)
	}
	dial := func(target string) (net.Conn, string) {
		t.Helper()
		c, via, err := srv.dialUpstream(t.Context(), target, srv.scheduler, true, false)
		if err != nil {
			t.Fatal(err)
		}
		if err = c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			c.Close()
			t.Fatal(err)
		}
		return c, via.Name
	}
	check := func(target string) string {
		t.Helper()
		c, name := dial(target)
		defer c.Close()
		assertEcho(t, c, []byte("new connection"))
		return name
	}
	stream, first := dial(ipv6)
	defer stream.Close()
	if first != a.Name {
		t.Fatalf("first link=%s", first)
	}
	assertEcho(t, stream, []byte("before"))
	timeoutA = true
	peers := []string{"[2001:db8:1::1]:443", "[2001:db8:2::1]:443", "[2001:db8:3::1]:443"}
	for i := 0; failures < 3 && i < 12; i++ {
		now = now.Add(time.Second)
		if via := check(peers[i%len(peers)]); via != b.Name {
			t.Fatalf("IPv6 fallback via %s", via)
		}
		assertEcho(t, stream, []byte("in flight"))
	}
	status := srv.health.familySnapshot(a, "tcp6").TCP
	if failures != 3 || status == nil || status.Phase != "paused" || status.RetryAt == nil {
		t.Fatalf("failures=%d status=%+v", failures, status)
	}
	for range 4 {
		if via := check(ipv6); via != b.Name {
			t.Fatalf("paused IPv6 via %s", via)
		}
	}
	if failures != 3 {
		t.Fatalf("paused path received %d extra attempts", failures-3)
	}
	viaA := 0
	for range 16 {
		if check(ipv4) == a.Name {
			viaA++
		}
		assertEcho(t, stream, []byte("during"))
	}
	if viaA != 8 || srv.health.familyAvailable(a, "tcp6") {
		t.Fatalf("IPv4 on A=%d/16 or IPv4 reset IPv6 protection", viaA)
	}
	now = *status.RetryAt
	timeoutA = false
	if check(ipv6) != a.Name && check(ipv6) != a.Name {
		t.Fatal("no recovery opportunity on link A")
	}
	if after := srv.health.familySnapshot(a, "tcp6").TCP; after != nil {
		t.Fatalf("successful trial did not restore admission: %+v", after)
	}
	assertEcho(t, stream, []byte("after"))
}

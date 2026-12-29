package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"syscall"
	"testing"
	"time"
)

// Only exercise synchronous flow setup. No sockets or receive loops are needed.
type udpSetupConn struct {
	net.Conn
	n   int
	err error
}

func (c udpSetupConn) Write([]byte) (int, error) { return c.n, c.err }

func udpSetupResult(n int, err error) net.Conn {
	conn, peer := net.Pipe()
	peer.Close()
	return udpSetupConn{Conn: conn, n: n, err: err}
}

func threeLinkUDP(t *testing.T) *udpAssociation {
	t.Helper()
	s := threeLinkPool(t, time.Second)
	s.ctx = t.Context()
	t.Cleanup(func() {
		s.udpPerformance.mu.Lock()
		defer s.udpPerformance.mu.Unlock()
		for _, link := range s.udpPerformance.links {
			if link.load != 0 || len(link.leases) != 0 {
				t.Errorf("leaked UDP reservations: %d/%d", link.load, len(link.leases))
			}
		}
	})
	return &udpAssociation{server: s, scheduler: s.schedulerForChannel(ChannelAggregation), channel: ChannelAggregation}
}

func TestThreeLinkUDPFirstDatagram(t *testing.T) {
	payload := []byte("first")
	failed := errors.New("simulated UDP failure")
	for _, tc := range []struct {
		name     string
		dialErr  bool
		written  int
		writeErr error
		wantErr  error
	}{
		{name: "dial-failure", dialErr: true},
		{name: "nothing-written", writeErr: failed},
		{name: "partial-with-error", written: 1, writeErr: failed, wantErr: failed},
		{name: "full-with-error", written: len(payload), writeErr: failed, wantErr: failed},
		{name: "short-write", written: 1, wantErr: io.ErrShortWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := threeLinkUDP(t)
			var calls []string
			a.server.dialUDP = func(_ context.Context, d *net.Dialer, _ string) (net.Conn, error) {
				calls = append(calls, d.LocalAddr.(*net.UDPAddr).IP.String())
				if len(calls) == 1 {
					if tc.dialErr {
						return nil, failed
					}
					return udpSetupResult(tc.written, tc.writeErr), nil
				}
				return udpSetupResult(len(payload), nil), nil
			}
			flow, err := a.createFlow(netip.MustParseAddrPort("127.0.0.1:4321"), netip.MustParseAddrPort("192.0.2.4:443"), payload, nil)
			if flow != nil {
				flow.close()
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) || flow != nil || len(calls) != 1 {
					t.Fatalf("uncertain datagram retried or error lost: calls=%v err=%v", calls, err)
				}
			} else if err != nil || flow == nil || len(calls) != 2 || calls[0] == calls[1] {
				t.Fatalf("missing UDP failover: calls=%v err=%v", calls, err)
			}
		})
	}
}

func TestThreeLinkUDPRetryRotation(t *testing.T) {
	a := threeLinkUDP(t)
	payload := []byte("first")
	var calls []string
	a.server.dialUDP = func(_ context.Context, d *net.Dialer, _ string) (net.Conn, error) {
		ip := d.LocalAddr.(*net.UDPAddr).IP.String()
		calls = append(calls, ip)
		if ip != "127.0.0.2" {
			return nil, syscall.ECONNREFUSED
		}
		return udpSetupResult(len(payload), nil), nil
	}
	successes := 0
	for range 6 {
		before := len(calls)
		flow, err := a.createFlow(netip.MustParseAddrPort("127.0.0.1:4321"), netip.MustParseAddrPort("192.0.2.4:443"), payload, nil)
		if flow != nil {
			flow.close()
		}
		if len(calls)-before > 2 {
			t.Fatal("exceeded UDP setup attempt limit")
		}
		if err == nil && flow != nil && flow.adapter.Name == "b" {
			successes++
		} else if !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatalf("unexpected UDP setup result: calls=%v err=%v", calls, err)
		}
	}
	if successes < 2 {
		t.Fatalf("healthy middle adapter skipped repeatedly: %v", calls)
	}
}

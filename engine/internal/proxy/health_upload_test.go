package proxy

import (
	"context"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// Real TCP writes through the shared HTTP/tunnel relay, with deterministic
// sampling windows and injected comparative dial outcomes.
func TestUploadRelayComparativeTimeouts(t *testing.T) {
	for _, limited := range []bool{false, true} {
		name := "unlimited"
		if limited {
			name = "paced"
		}
		t.Run(name, func(t *testing.T) {
			a := Adapter{Name: "a", SourceIP: "127.0.0.1"}
			s, err := New(Config{
				Adapters: []Adapter{a, {Name: "b", SourceIP: "127.0.0.2"}},
				Local:    LocalPolicy{Links: map[string]LinkRule{"b": {Role: "backup"}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			s.dialTCP = func(_ context.Context, d *net.Dialer, _ string) (net.Conn, error) {
				if d.LocalAddr.(*net.TCPAddr).IP.String() == a.SourceIP {
					return nil, os.ErrDeadlineExceeded
				}
				c, peer := net.Pipe()
				_ = peer.Close()
				return c, nil
			}
			p, h := s.performance, s.scheduler.health
			now := time.Now()
			p.now = func() time.Time { return now }
			h.now = p.now
			client, app := tcpConnectionPair(t)
			defer app.Close()
			defer client.Close()
			conn, peer := tcpConnectionPair(t)
			defer conn.Close()
			defer peer.Close()
			deadline := time.Now().Add(5 * time.Second)
			_ = conn.SetDeadline(deadline)
			_ = peer.SetDeadline(deadline)
			_, lease := p.acquire([]Adapter{a}, false, a)
			lease.attach()
			upstream := &leasedConn{Conn: conn, lease: lease}
			session := s.registry.Begin("tcp", ChannelAggregation, client)
			defer s.registry.Finish(session)
			if limited {
				session.limit = &appPacer{up: bytePacer{rate: 4 << 20}}
			}
			s.registry.Attach(session, upstream, peer.LocalAddr().String(), a)
			payload := make([]byte, 64<<10)
			s.relayTransfers(client, upstream, session, func(w io.Writer) error {
				for range 3 {
					if n, err := w.Write(payload); err != nil || n != len(payload) {
						t.Errorf("upload write %d: %v", n, err)
						return err
					}
					now = now.Add(time.Second)
					p.sample()
				}
				timeout := func(target string) {
					now = now.Add(500 * time.Millisecond)
					c, via, err := s.dialUpstream(context.Background(), target, s.scheduler, true, false)
					if err != nil {
						t.Errorf("fallback failed: %v", err)
						return
					}
					_ = c.Close()
					if via.Name != "b" {
						t.Errorf("fallback used %s", via.Name)
					}
				}
				timeout("192.0.2.1:443")
				timeout("198.51.100.1:443")
				timeout("203.0.113.1:443")
				if n := len(testTCPPath(h, a).rounds); n != 3 {
					t.Errorf("attempts=%d", n)
				}
				cooled := func() bool { return testTCPPath(h, a).until.After(now) }
				t.Logf("after 3 upload windows and 3 comparative timeouts: cooldown=%v", cooled())
				if cooled() != limited {
					t.Error("unexpected cooldown at the third timeout")
				}
				if !limited {
					timeout("192.0.2.1:443")
					if !cooled() {
						t.Error("upload masked a fourth timeout")
					}
				}
				return nil
			}, func(io.Writer) error {
				n, err := io.Copy(io.Discard, peer)
				if err != nil || n != 3*int64(len(payload)) {
					t.Errorf("upstream got %d bytes: %v", n, err)
				}
				return err
			})
			if p.activity(a) != tcpIdle {
				t.Error("stream close retained upload credit")
			}
			if total := s.registry.Snapshot(false).Total; total.BytesUp != 3*uint64(len(payload)) || total.BytesDown != 0 || lease.link.samples != 0 || p.busy(a) {
				t.Fatalf("upload affected accounting or downstream learning: %+v", total)
			}
		})
	}
}

func TestUploadProgressIsPerLiveStream(t *testing.T) {
	p := newPerformanceTable()
	now := time.Now()
	p.now = func() time.Time { return now }
	a := Adapter{Name: "a", SourceIP: "127.0.0.1"}
	acquire := func(counter *atomic.Uint64) *performanceLease {
		_, l := p.acquire([]Adapter{a}, false, a)
		l.attach()
		l.trackUpload(counter)
		return l
	}
	var first, second atomic.Uint64
	l1, l2 := acquire(&first), acquire(&second)
	defer l1.finish()
	defer l2.finish()
	tick := func(counter *atomic.Uint64, amount uint64, want tcpActivity) {
		t.Helper()
		counter.Add(amount)
		now = now.Add(time.Second)
		p.sample()
		if got := p.activity(a); got != want {
			t.Fatalf("activity=%v, want %v", got, want)
		}
	}
	tick(&first, 4<<20, tcpIdle)
	tick(&second, 4<<20, tcpIdle)
	tick(&first, 4<<20, tcpIdle)
	tick(&first, 1024, tcpIdle)
	tick(&first, 64<<10, tcpIdle)
	tick(&first, 64<<10, tcpIdle)
	tick(&first, 64<<10, tcpUploading)
	other := a
	other.SourceIP = "127.0.0.3"
	if p.activity(other) != tcpIdle {
		t.Fatal("rebound link inherited upload credit")
	}
	l1.link.bytes.Add(64 << 10)
	tick(&first, 64<<10, tcpReceiving)
	tick(&first, 64<<10, tcpUploading)
	now = now.Add(3 * time.Second)
	if p.activity(a) != tcpIdle {
		t.Fatal("stale upload still counted")
	}
	tick(&first, 4<<20, tcpIdle)
	tick(&first, 4<<20, tcpIdle)
	tick(&first, 4<<20, tcpIdle)
	tick(&first, 4<<20, tcpUploading)
	tick(&first, 0, tcpIdle)
}

func TestUploadTimeoutGraceBounded(t *testing.T) {
	now := time.Now()
	a := Adapter{Name: "a", SourceIP: "127.0.0.1"}
	h := newHealthTable([]Adapter{a})
	h.now = func() time.Time { return now }
	fail := func(key string) { now = now.Add(tcpRoundGap); compareTestTimeout(h, a, key, now, tcpUploading) }
	fail("x")
	now = now.Add(3 * time.Second)
	fail("x")
	fail("y")
	if testTCPPath(h, a).level != 1 {
		t.Fatal("slow series gained grace")
	}
	h.recordFamily(a, "tcp4", true)
	fail("x")
	fail("y")
	fail("x")
	if testTCPPath(h, a).level != 0 {
		t.Fatal("success didn't renew burst window")
	}
	fail("y")
	if testTCPPath(h, a).level != 1 {
		t.Fatal("fourth upload failure ignored")
	}
	now = now.Add(adapterFailureBackoff[0])
	fail("x")
	if testTCPPath(h, a).level != 2 {
		t.Fatal("half-open failure didn't escalate")
	}
}

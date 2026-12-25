package proxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/diagnostic"
)

// Write succeeds on the wire but reports an error to the caller. Replaying
// this datagram on either another candidate or the original NIC is unsafe.
type uncertainUDPWrite struct{ net.Conn }

func (c uncertainUDPWrite) Write(b []byte) (int, error) {
	n, _ := c.Conn.Write(b)
	return n, errors.New("uncertain write")
}

func TestUDPRecoveryUsesVerifiedPeer(t *testing.T) {
	for _, tc := range []string{"unknown", "partial", "conflicting-refs", "refs-only", "prefer-target", "latency-first",
		"quota", "stale", "replied", "dial-error", "second-verified", "write-error"} {
		t.Run(tc, func(t *testing.T) {
			_, links, clock := latencyFixture()
			a, b := links[0], links[1]
			c := Adapter{Name: "c", SourceIP: "127.0.0.3", Weight: 1}
			cfg := Config{Adapters: []Adapter{a, c, b}, Strategy: StrategyElastic, Local: LocalPolicy{GameMode: true}}
			if tc == "latency-first" {
				cfg.Strategy, cfg.Local.GameMode = StrategyLatency, false
			}
			if tc == "quota" {
				cfg.Local.Links = map[string]LinkRule{"b": {Role: "always", Daily: 1}}
			}
			srv, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			srv.ctx = t.Context()
			s := srv.scheduler
			p := s.latency
			p.now = func() time.Time { return *clock }
			sink := listenUDPClient(t)
			defer sink.Close()
			dst := sink.LocalAddr().(*net.UDPAddr).AddrPort()
			host := dst.Addr().String()
			assoc := &udpAssociation{server: srv, scheduler: s, channel: ChannelAggregation,
				relay: listenUDPClient(t), flows: make(map[netip.AddrPort]*udpFlow),
				flowLimit: 1, idleTimeout: time.Minute, sweepInterval: time.Second}
			defer func() { assoc.close(); srv.wg.Wait() }()
			var original *udpFlow
			dial := srv.dialUDP
			dials := 0
			srv.dialUDP = func(ctx context.Context, d *net.Dialer, target string) (net.Conn, error) {
				dials++
				if d.LocalAddr.(*net.UDPAddr).IP.String() == b.SourceIP {
					switch tc {
					case "quota":
						srv.registry.adapters[b.Name].bytesDown.Store(1 << 20)
					case "stale":
						*clock = clock.Add(latencyFreshness + time.Second)
					case "replied":
						original.lastReply.Store(time.Now().UnixNano())
					case "dial-error", "second-verified":
						return nil, errors.New("simulated dial failure")
					case "write-error":
						conn, err := dial(ctx, d, target)
						return uncertainUDPWrite{conn}, err
					}
				}
				return dial(ctx, d, target)
			}
			send := func(payload string, want Adapter) {
				t.Helper()
				assoc.forward(netip.MustParseAddrPort("127.0.0.1:4444"), socksUDPPacket{addr: dst, payload: []byte(payload)})
				_ = sink.SetReadDeadline(time.Now().Add(time.Second))
				var buf [32]byte
				n, src, err := sink.ReadFromUDP(buf[:])
				if err != nil || src.IP.String() != want.SourceIP || string(buf[:n]) != payload {
					t.Fatalf("got %q from %v (%v), want %q on %s", buf[:n], src, err, payload, want.Name)
				}
			}
			current := func() *udpFlow {
				assoc.mu.Lock()
				defer assoc.mu.Unlock()
				return assoc.flows[dst]
			}
			samples(p, a, host, 10, 3)
			send("first", a)
			original = current()
			original.lastReply.Store(time.Now().Add(-4 * time.Second).UnixNano())
			if tc != "refs-only" {
				samples(p, a, host, -1, 3)
				samples(p, b, host, 14, 3)
			}
			switch tc {
			case "partial":
				samples(p, c, host, 4, 2)
			case "second-verified":
				samples(p, c, host, 37, 3)
			case "conflicting-refs", "prefer-target", "refs-only":
				for _, ref := range latencyReferences {
					samples(p, b, ref, 70, 3)
					if tc != "refs-only" {
						samples(p, c, ref, 3, 3)
					}
					if tc != "conflicting-refs" {
						samples(p, a, ref, 20, 3)
						samples(p, a, ref, -1, 3)
					}
				}
			}
			wire, retained, attempts := b, b, 2
			switch tc {
			case "quota", "stale", "replied", "dial-error":
				wire, retained = a, a
			case "write-error":
				retained = a
			case "second-verified":
				wire, retained, attempts = c, c, 3
			}
			send("next", wire)
			live := current()
			if live == nil || live.adapter.Name != retained.Name || (live == original) != (retained.Name == a.Name) || dials != attempts {
				t.Fatalf("wrong retained binding or extra attempt, want %s after %d dials, got %d dials", retained.Name, attempts, dials)
			}
			if (live.lease != nil) != (tc == "latency-first") {
				t.Fatal("recovery changed UDP scheduling/accounting mode")
			}
			_ = sink.SetReadDeadline(time.Now().Add(15 * time.Millisecond))
			if _, _, err := sink.ReadFromUDP(make([]byte, 32)); err == nil {
				t.Fatal("datagram replayed")
			}
		})
	}
}

func TestGameTargetAdmissionUnderPressure(t *testing.T) {
	for _, tc := range []string{"idle", "all-active", "once", "rapid-burst", "expired", "global"} {
		t.Run(tc, func(t *testing.T) {
			srv, links := gameFixture(t, LocalPolicy{GameMode: tc != "global"})
			s := srv.scheduler
			if tc == "global" {
				s.setStrategy(StrategyLatency)
			}
			p := s.latency
			now := time.Now()
			p.now = func() time.Time { return now }
			oldest := netip.MustParseAddr("192.0.2.1")
			for i, ip := 0, oldest; i < latencyTargetLimit; i, ip = i+1, ip.Next() {
				p.watchAddr(ip)
				now = now.Add(time.Millisecond)
			}
			samples(p, links[0], oldest.String(), 8, 3)
			p.pick(links[:1], oldest.String())
			dst := netip.MustParseAddrPort("192.0.2.99:27015")
			assoc := &udpAssociation{server: srv, scheduler: s, flows: make(map[netip.AddrPort]*udpFlow)}
			f := &udpFlow{association: assoc, addr: dst, connection: &udpHotPathConn{}, session: &connection{}}
			f.lastReply.Store(time.Now().UnixNano())
			assoc.flows[dst] = f
			send := func() { assoc.forward(netip.AddrPort{}, socksUDPPacket{addr: dst, payload: []byte("x")}) }
			now = now.Add(3 * time.Second)
			if tc == "all-active" {
				for ip := range p.targets {
					p.watchAddr(ip)
				}
			}
			send()
			if _, ok := p.targets[dst.Addr()]; ok {
				t.Fatal("single datagram evicted a target")
			}
			if tc != "once" {
				step := time.Second
				switch tc {
				case "rapid-burst":
					step = 100 * time.Millisecond
				case "expired":
					step = 3 * time.Second
				}
				now = now.Add(step)
				send()
			}
			_, admitted := p.targets[dst.Addr()]
			_, kept := p.targets[oldest]
			if admitted != (tc == "idle") || admitted == kept || len(p.targets) != latencyTargetLimit {
				t.Fatalf("unexpected target set %v", p.targets)
			}
			if admitted {
				if _, ok := p.choices[oldest.String()]; ok {
					t.Fatal("eviction kept the old selection")
				}
				if _, ok := p.values[latencyKey{performanceKey(links[0]), oldest.String()}]; ok {
					t.Fatal("eviction kept old probe evidence")
				}
			}
		})
	}
}

func TestGameEvictionDuringProbe(t *testing.T) {
	srv, _ := gameFixture(t, LocalPolicy{GameMode: true})
	s, p := srv.scheduler, srv.scheduler.game
	now := time.Now()
	p.now = func() time.Time { return now }
	victim := netip.MustParseAddr("2001:db8::1")
	for i, ip := 0, victim; i < latencyTargetLimit; i, ip = i+1, ip.Next() {
		p.watchAddr(ip)
		now = now.Add(time.Millisecond)
	}
	cfg := s.snapshot()
	for i := range cfg.Adapters {
		cfg.Adapters[i].SourceIPv6 = []string{"2001:db8::a", "2001:db8::b"}[i]
	}
	s.update(cfg)
	next := netip.MustParseAddrPort("[2001:db8::99]:27015")
	now = now.Add(2 * time.Second)
	s.watchUDP(next)
	now = now.Add(time.Second)
	var once sync.Once
	p.probe = func(_ context.Context, cfg diagnostic.Config) diagnostic.Result {
		if cfg.TargetIP == victim.String() {
			once.Do(func() { s.watchUDP(next) })
		}
		return diagnostic.Result{Sent: 1, Received: 1, AvgLatencyMS: 5}
	}
	p.round(t.Context(), s)
	if _, ok := p.targets[next.Addr()]; !ok {
		t.Fatal("missing newly admitted IPv6 game")
	}
	for k := range p.values {
		if k.target == victim.String() {
			t.Fatal("late result resurrected evicted target")
		}
	}
}

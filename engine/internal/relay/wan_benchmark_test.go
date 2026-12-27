//go:build wanbenchmark

// Build with go test -c -tags wanbenchmark ./internal/relay. Run only
// -test.run '^TestWANBenchmark$' with -wan.mode explicitly selected.
// Filter stdout for JSON objects to exclude the Go test runner's footer.
package relay

import (
	"context"
	"encoding/json"
	"flag"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

var (
	wanMode      = flag.String("wan.mode", "", "init-node, init-device, server or client")
	wanLong      = flag.Bool("wan.long", false, "opt into extended single-flow tests (both peers), up to 448 MiB/sample, 6150 MiB server quota, 24m lifetime")
	wanFault     = flag.String("wan.fault", "", "client: temporarily interrupt wired or wifi QUIC in the dual-only test process")
	wanBonding   = flag.String("wan.bonding", "auto", "client: auto, speed, latency, redundant, failover")
	wanQUICOnly  = flag.Bool("wan.quic-only", false, "server: bind only UDP for QUIC, no TCP listener")
	wanTCPOnly   = flag.Bool("wan.tcp-only", false, "server: bind only TCP for TLS, no UDP listener")
	wanDownCap   = flag.Int("wan.down-cap", 0, "single-transport server: encrypted payload Mbps sent to each allowed client IPv4 (0 or 30)")
	wanUnpaced   = flag.Bool("wan.unpaced-upload", false, "extended client UDP upload: send a 48, 64 or 96 MiB burst without application pacing")
	wanIdentity  = flag.String("wan.identity", "", "local identity directory")
	wanPeer      = flag.String("wan.peer", "", "peer public certificate path")
	wanNode      = flag.String("wan.node", "", "paired node IPv4:port")
	wanListen    = flag.String("wan.listen", "", "server bind IPv4:port")
	wanAllow     = flag.String("wan.allow", "", "comma-separated exact client IPv4 addresses")
	wanBudget    = flag.Int("wan.budget", 80, "server logical byte budget in MiB including request headers (1-500, up to 6150 with -wan.long)")
	wanTimeout   = flag.Duration("wan.timeout", 8*time.Minute, "total lifetime, maximum 14m or 24m with -wan.long")
	wanWired     = flag.String("wan.wired", "", "wired index,IPv4")
	wanWiFi      = flag.String("wan.wifi", "", "WiFi index,IPv4")
	wanGroups    = flag.String("wan.groups", "wired,wifi,both", "ordered groups, no repeats")
	wanProtocol  = flag.String("wan.protocol", "both", "tcp, udp or both")
	wanTCPMode   = flag.String("wan.tcp-carrier", carrier.Auto, "application TCP carrier: auto, split (TLS/TCP), or quic")
	wanDirection = flag.String("wan.direction", "down", "down, up or both")
	wanRounds    = flag.Int("wan.rounds", 1, "one or two rounds")
	wanMiB       = flag.Int("wan.mib", 3, "MiB per group, direction and protocol (1-6, 8, 12, 16, 24 or extended sizes up to 448 with -wan.long)")
	wanKiB       = flag.Int("wan.kib", 0, "512 for a half-MiB test per group, direction and protocol; 0 uses -wan.mib")
	wanRates     = flag.String("wan.udp", "12,12,12", "fixed Mbps or wired,wifi,both rates (8+ MiB requires uniform 12 or 24 Mbps, -wan.long supports uniform rates up to 128 Mbps)")
)

func wanSource(text string) (carrier.Source, bool) {
	index, ip, ok := strings.Cut(text, ",")
	idx, e1 := strconv.Atoi(index)
	addr, e2 := netip.ParseAddr(ip)
	return carrier.Source{Index: idx, IP: addr}, ok && e1 == nil && e2 == nil && idx > 0 && addr.Is4() && addr.IsGlobalUnicast()
}

func wanSizeCode(mib, kib int) int {
	if kib == wanHalfMiBCode {
		return kib
	}
	if kib != 0 || !wanAllowedMiB(mib) {
		return 0
	}
	return mib
}

func wanOfferedRates(text string, large bool) ([3]int, bool) {
	var offered [3]int
	rates := strings.Split(text, ",")
	if len(rates) == 1 {
		rates = []string{text, text, text}
	}
	if len(rates) != 3 {
		return offered, false
	}
	for i, val := range rates {
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 || n > wanMaxMbps {
			return offered, false
		}
		offered[i] = n
	}
	if large && (offered[0] != 12 && offered[0] != 24 || offered[0] != offered[1] || offered[0] != offered[2]) {
		return offered, false
	}
	return offered, true
}

func TestWANBenchmark(t *testing.T) {
	if *wanMode == "" {
		t.Skip("opt in with -wan.mode")
	}
	output := json.NewEncoder(os.Stdout)
	fail := func(code string) {
		output.Encode(map[string]string{"error": code})
		t.FailNow()
	}
	if *wanTCPOnly && (*wanQUICOnly || *wanMode != "server") {
		fail("tcp_only")
	}
	if !wanCapValid(*wanMode, *wanQUICOnly || *wanTCPOnly, *wanDownCap) {
		fail("down_cap")
	}
	if *wanUnpaced && (*wanMode != "client" || !*wanLong || *wanDirection != "up" || *wanProtocol != "udp" ||
		*wanFault != "" || *wanDownCap != 0 || *wanKiB != 0 || !wanBurstSize(*wanMiB)) {
		fail("unpaced_upload")
	}
	if *wanMode == "init-node" || *wanMode == "init-device" {
		if _, err := identity.Generate(*wanIdentity, *wanMode == "init-node"); err != nil {
			fail("identity_generation")
		}
		output.Encode(map[string]string{"event": "created"})
		return
	}
	if *wanMode != "server" && *wanMode != "client" {
		fail("mode")
	}
	node, err := netip.ParseAddrPort(*wanNode)
	if err != nil || !policy.PublicNode(node.Addr()) || node.Addr() == wanLabel.Addr() || node.Port() < 1024 {
		fail("node")
	}
	maxTime, maxBudget := wanMaxTimeout, wanMaxBudget
	if *wanLong {
		maxTime, maxBudget = wanLongTimeout, wanLongBudget
	}
	if *wanTimeout < time.Second || *wanTimeout > maxTime {
		fail("timeout")
	}
	ctx, cancel := context.WithTimeout(t.Context(), *wanTimeout)
	defer cancel()
	paired, err := identity.Load(*wanIdentity, *wanPeer, *wanMode == "server")
	if err != nil {
		fail("pairing")
	}
	if *wanMode == "server" {
		bind, err := netip.ParseAddrPort(*wanListen)
		if err != nil || !bind.Addr().Is4() || bind.Port() != node.Port() {
			fail("listen")
		}
		var allow []netip.Addr
		for _, raw := range strings.Split(*wanAllow, ",") {
			a, err := netip.ParseAddr(raw)
			if err != nil || !policy.PublicNode(a) || len(allow) >= 4 {
				fail("allowlist")
			}
			allow = append(allow, a)
		}
		if *wanBudget < 1 || *wanBudget > maxBudget || *wanFault != "" {
			fail("budget")
		}
		budget := flow.NewBudget(uint64(*wanBudget) << 20)
		transport := carrier.Auto
		if *wanQUICOnly {
			transport = carrier.QUIC
		} else if *wanTCPOnly {
			transport = carrier.TCP
		}
		server, err := listenWANProfileCap(bind, node.Addr(), paired, allow, budget, transport, *wanLong, *wanDownCap)
		if err != nil {
			fail("server_setup")
		}
		ready := map[string]any{"event": "ready"}
		if *wanTCPOnly {
			ready["tcp_only"] = true
		}
		if *wanDownCap != 0 {
			ready["down_cap_mbps"] = *wanDownCap
		}
		output.Encode(ready)
		if server.Serve(ctx) != nil {
			fail("server_stopped")
		}
		output.Encode(map[string]any{"event": "finished", "used_bytes": budget.Used()})
		return
	}
	wired, okA := wanSource(*wanWired)
	wifi, okB := wanSource(*wanWiFi)
	if !okA || !okB || carrier.Validate([]carrier.Source{wired, wifi}, node) != nil {
		fail("interfaces")
	}
	sizeCode := wanSizeCode(*wanMiB, *wanKiB)
	if *wanLong && *wanKiB == 0 && wanLongSize(*wanMiB) {
		sizeCode = *wanMiB
	}
	if *wanRounds < 1 || *wanRounds > 2 || sizeCode == 0 {
		fail("transfer_size")
	}
	protocols := []string{"tcp", "udp"}
	if *wanTCPMode != remoteclient.Split && *wanTCPMode != carrier.QUIC && *wanTCPMode != carrier.Auto {
		fail("tcp_carrier")
	}
	directions := []string{"down", "up"}
	if *wanDirection != "both" {
		if !slices.Contains(directions, *wanDirection) {
			fail("direction")
		}
		directions = []string{*wanDirection}
	}
	if *wanProtocol != "both" {
		if !slices.Contains(protocols, *wanProtocol) {
			fail("protocol")
		}
		protocols = []string{*wanProtocol}
	}
	labels := []string{"wired", "wifi", "both"}
	groups := strings.Split(*wanGroups, ",")
	for i, g := range groups {
		if !slices.Contains(labels, g) || slices.Contains(groups[:i], g) {
			fail("groups")
		}
	}
	offered, validRates := wanOfferedRates(*wanRates, !*wanLong && *wanProtocol != "tcp" && sizeCode >= 8 && sizeCode != wanHalfMiBCode)
	if *wanUnpaced {
		offered, validRates = [3]int{wanBurstCode, wanBurstCode, wanBurstCode}, true
	} else if *wanLong && *wanProtocol != "tcp" {
		validRates = validRates && wanLongRate(offered[0]) && offered[0] == offered[1] && offered[0] == offered[2]
	}
	if !validRates {
		fail("rates")
	}
	if !remoteclient.ValidBondingMode(*wanBonding) {
		fail("bonding")
	}
	if *wanFault != "" && (!*wanLong || *wanGroups != "both" || (*wanFault != "wired" && *wanFault != "wifi") || *wanProtocol != "udp" && *wanTCPMode != carrier.QUIC) {
		fail("fault")
	}
	if *wanLong {
		n := int64(sizeCode) * 1024
		if sizeCode == wanHalfMiBCode {
			n = wanHalfMiBCode
		}
		if n*wanBlock*int64(*wanRounds*len(groups)*len(protocols)*len(directions)) > 6144<<20 {
			fail("payload_budget")
		}
		if !*wanUnpaced && *wanProtocol != "tcp" && time.Duration(n)*wanBlock*8*time.Microsecond/time.Duration(offered[0]) > wanLongLifetime-10*time.Second {
			fail("duration")
		}
	}
	for round := 1; round <= *wanRounds; round++ {
		for _, direction := range directions {
			for _, protocol := range protocols {
				for _, group := range groups {
					if ctx.Err() != nil {
						fail("timeout")
					}
					exit := remoteclient.Exit{Node: node, Identity: paired, Public: true, DualStack: true, Options: flow.Options{Selection: flow.Adaptive}}
					exit.Options.BondingMode = *wanBonding
					if group != "wifi" {
						exit.Sources = append(exit.Sources, wired)
					}
					if group != "wired" {
						exit.Sources = append(exit.Sources, wifi)
					}
					mode := remoteclient.Split
					if protocol == "tcp" {
						mode = *wanTCPMode
					}
					for range exit.Sources {
						exit.Transports = append(exit.Transports, mode)
					}
					r := wanTransferProfile(ctx, exit, round, group, protocol, sizeCode, offered[slices.Index(labels, group)], direction, *wanLong, *wanFault)
					if protocol == "tcp" {
						r.TCPCarrier = mode
					}
					if output.Encode(r) != nil {
						fail("output")
					}
					if r.Error != "" {
						t.Fail()
					}
				}
			}
		}
		slices.Reverse(groups)
	}
}

func TestWANHalfMiB(t *testing.T) {
	for _, c := range []struct{ mib, kib, want int }{
		{3, 0, 3}, {1, 0, 1}, {6, 0, 6}, {3, 512, 512}, {512, 0, 0}, {1, -1, 0}, {3, 511, 0}, {3, 513, 0},
	} {
		if got := wanSizeCode(c.mib, c.kib); got != c.want {
			t.Fatalf("size flags %+v yielded %d", c, got)
		}
	}
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const size = 512 << 10
	// Allow only four half-MiB payloads and a small amount of signalling.
	budget := flow.NewBudget(4*size + 512)
	s, err := newWANServer(udpLoop, udpNode, node, []netip.Addr{udpLoop.Addr()}, budget)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	exit := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true,
		Sources:    []carrier.Source{{IP: udpLoop.Addr()}, {IP: udpLoop.Addr()}},
		Transports: []string{remoteclient.Split, remoteclient.Split}}
	for _, dir := range []string{"down", "up"} {
		for _, proto := range []string{"tcp", "udp"} {
			before := budget.Used()
			r := wanTransfer(ctx, exit, 1, "both", proto, wanSizeCode(3, 512), 8, dir)
			used := budget.Used() - before
			t.Logf("used=%d %+v", used, r)
			if r.Error != "" || r.Requested != size || r.Bytes != size || r.Paths["wired"]+r.Paths["wifi"] != size ||
				proto == "udp" && (r.Unique != 512 || r.Loss != 0) {
				t.Fail()
			}
			unit, limit := uint64(len(wanRequest{})), uint64(3)
			if dir == "up" {
				unit, limit = uint64(len(wanReceipt{})), 5
			}
			if proto == "tcp" {
				limit = 1
			}
			if used < size+unit || used > size+limit*unit || (used-size)%unit != 0 {
				t.Errorf("%s/%s budget %d", dir, proto, used)
			}
		}
	}
}

func TestWANLoopback(t *testing.T) {
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	budget := flow.NewBudget(8 << 20)
	s, err := newWANServer(udpLoop, udpNode, node, []netip.Addr{udpLoop.Addr()}, budget)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for _, protocol := range []string{"tcp", "udp"} {
		for _, group := range []string{"wired", "wifi", "both"} {
			e := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true}
			for _, label := range []string{"wired", "wifi"} {
				if label == group || group == "both" {
					e.Sources = append(e.Sources, carrier.Source{IP: udpLoop.Addr()})
					e.Transports = append(e.Transports, remoteclient.Split)
				}
			}
			r := wanDownload(ctx, e, 1, group, protocol, 1, 12)
			t.Logf("%+v", r)
			if r.Error != "" || len(r.Paths) != len(e.Sources) || r.Bytes < r.Requested*95/100 || r.Mbps <= 0 {
				t.Fail()
			}
		}
	}
	if budget.Used() != 6*((1<<20)+uint64(len(wanRequest{}))) {
		t.Error("unexpected logical budget", budget.Used())
	}
}

// Check the same application TCP path on servers with no TCP listener.
func TestWANQUICOnlyTCP(t *testing.T) {
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	s, err := listenWANServer(udpLoop, udpNode, node, []netip.Addr{udpLoop.Addr()}, flow.NewBudget(2<<20), carrier.QUIC)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	if s.tcp != nil {
		t.Fatal("unexpected TCP listener")
	}
	exit := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true,
		Sources:    []carrier.Source{{IP: udpLoop.Addr()}, {IP: udpLoop.Addr()}},
		Transports: []string{carrier.QUIC, carrier.QUIC}}
	r := wanDownload(ctx, exit, 1, "both", "tcp", 1, 12)
	if r.Error != "" || len(r.Paths) != 2 || r.Bytes != 1<<20 {
		t.Fatalf("TCP over QUIC: %+v", r)
	}
}

func TestWANRestrictions(t *testing.T) {
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	budget := flow.NewBudget(4096)
	if _, err := newWANServer(udpLoop, udpNode, node, nil, budget); err == nil {
		t.Fatal("missing source filter accepted")
	}
	s, err := newWANServer(udpLoop, udpNode, node, []netip.Addr{netip.MustParseAddr("127.0.0.2")}, budget)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for _, mode := range []string{carrier.TCP, carrier.QUIC} {
		if _, err := remoteclient.Probe(ctx, carrier.Source{IP: udpLoop.Addr()}, s.Addr(), client, mode, remoteclient.DualProbe()); err == nil {
			t.Error("handshake from unlisted source", mode)
		}
	}
	if _, err := s.dialTCP(ctx, "tcp4", udpTwo.String()); err == nil {
		t.Error("unknown TCP label accepted")
	}
	if _, err := s.listenUDP6(); err == nil {
		t.Error("unexpected IPv6 socket")
	}
	pc, err := s.listenUDP()
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	req := wanRequest{'H', 'M', 'W', '3', 0, 1, 0, 10}
	if _, err := pc.WriteTo(req[:], net.UDPAddrFromAddrPort(udpTwo)); err == nil {
		t.Error("unknown UDP label accepted")
	}
	req[5] = wanMaxMiB + 1
	if _, err := pc.WriteTo(req[:], net.UDPAddrFromAddrPort(wanLabel)); err == nil {
		t.Error("oversized UDP request accepted")
	}
	if budget.Used() != 0 {
		t.Fatal("denied requests consumed payload")
	}
}

func TestWANUploads(t *testing.T) {
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	budget := flow.NewBudget(20 << 20)
	s, err := newWANServer(udpLoop, udpNode, node, []netip.Addr{udpLoop.Addr()}, budget)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for _, mode := range []string{carrier.Auto, remoteclient.Split, carrier.QUIC, "udp"} {
		for _, group := range []string{"wired", "wifi", "both"} {
			protocol, transport := "tcp", mode
			if mode == "udp" {
				protocol, transport = "udp", remoteclient.Split
			}
			exit := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true, Options: flow.Options{Selection: flow.Adaptive}}
			for _, k := range []string{"wired", "wifi"} {
				if k == group || group == "both" {
					exit.Sources = append(exit.Sources, carrier.Source{IP: udpLoop.Addr()})
					exit.Transports = append(exit.Transports, transport)
				}
			}
			r := wanTransfer(ctx, exit, 1, group, protocol, 1, 12, "up")
			t.Logf("%s %+v", mode, r)
			if r.Error != "" || len(r.Paths) != len(exit.Sources) || r.Bytes < r.Requested*95/100 || r.Mbps <= 0 {
				t.Fail()
			}
			for k, v := range r.Carriers {
				if v != "tls" && v != "quic" || mode == remoteclient.Split && v != "tls" || (mode == "udp" || mode == carrier.QUIC) && v != "quic" || r.Paths[k] == 0 {
					t.Fail()
				}
			}
		}
	}
	if budget.Used() < 11<<20 || budget.Used() > (12<<20)+24*uint64(len(wanReceipt{})) {
		t.Error("unexpected received byte budget", budget.Used())
	}
}

func TestWANQuota(t *testing.T) {
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	budget := flow.NewBudget(32 << 10)
	s, err := newWANServer(udpLoop, udpNode, node, []netip.Addr{udpLoop.Addr()}, budget)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	exit := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true, Sources: []carrier.Source{{IP: udpLoop.Addr()}}, Transports: []string{remoteclient.Split}}
	r := wanDownload(ctx, exit, 1, "wired", "tcp", 1, 0)
	if r.Error == "" || r.Bytes > 32<<10 || budget.Used() == 0 || budget.Used() > 32<<10 {
		t.Fatal("quota did not stop transfer", r, budget.Used())
	}
}

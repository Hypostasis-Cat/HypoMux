package services

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/stun/v3"
)

func TestNATDeadlinePreservesFirstBindingAndCountsAttempt(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	primary := conn.LocalAddr().(*net.UDPAddr)
	done := make(chan error, 1)
	go func() {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, 2048)
		n, client, err := conn.ReadFromUDP(buf)
		if err != nil {
			done <- err
			return
		}
		req := stun.Message{Raw: buf[:n]}
		if err := req.Decode(); err != nil {
			done <- err
			return
		}
		reply := stun.MustBuild(stun.NewTransactionIDSetter(req.TransactionID), stun.BindingSuccess,
			&stun.XORMappedAddress{IP: net.IPv4(192, 0, 2, 3), Port: 4567},
			&stun.OtherAddress{IP: net.IPv4(127, 0, 0, 2), Port: 3479})
		_, err = conn.WriteToUDP(reply.Raw, client)
		done <- err
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 450*time.Millisecond)
	defer cancel()
	result := detectAdapterNAT(ctx, AdapterView{Address: "127.0.0.1"}, []NATServer{{Address: primary.String()}})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if result.State != "inconclusive" || result.PublicEndpoint == "" || len(result.Attempts) != 1 || result.Attempts[0].Code != "timeout" {
		t.Fatal("deadline lost partial binding result", result)
	}
}

func TestNATAlternateRequiresIndependentIPv4Endpoint(t *testing.T) {
	a := func(ip string, port int) *net.UDPAddr { return &net.UDPAddr{IP: net.ParseIP(ip), Port: port} }
	primary := a("192.0.2.1", 3478)
	for _, target := range []*net.UDPAddr{nil, a("192.0.2.2", 0), a("192.0.2.2", 3478), a("192.0.2.1", 3479), a("127.0.0.1", 3479), a("10.0.0.1", 3479), a("198.18.0.8", 3479), a("::1", 3479)} {
		if validNATAlternate(primary, target) {
			t.Errorf("invalid alternate %v", target)
		}
	}
	if !validNATAlternate(primary, a("192.0.2.2", 3479)) {
		t.Fatal("valid alternate refused")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (&natSTUNSession{}).roundTrip(ctx, primary, 0); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled probe should not need a socket")
	}
}

func TestClassifyNAT(t *testing.T) {
	tests := []struct {
		mapping   string
		filtering string
		want      string
	}{
		{natMappingDirect, natEndpointIndependent, "direct"},
		{natEndpointIndependent, natEndpointIndependent, "full_cone"},
		{natEndpointIndependent, natAddressDependent, "restricted_cone"},
		{natEndpointIndependent, natAddressPortDependent, "port_restricted_cone"},
		{natAddressPortDependent, natEndpointIndependent, "symmetric"},
		{natAddressDependent, natAddressDependent, "unknown"},
		{natBehaviorInconclusive, natEndpointIndependent, "inconclusive"},
	}
	for _, test := range tests {
		if got := classifyNAT(test.mapping, test.filtering); got != test.want {
			t.Fatalf("classifyNAT(%q, %q) = %q, want %q", test.mapping, test.filtering, got, test.want)
		}
	}
}

func TestHostFirewallMakesRestrictiveFilteringInconclusive(t *testing.T) {
	result := NATDetectionResult{
		State: "completed", NATType: "port_restricted_cone",
		MappingBehavior: natEndpointIndependent, FilteringBehavior: natAddressPortDependent,
	}
	limited := applyHostFirewallReliability(&result, NATFirewallState{Supported: true, Enabled: true})
	if !limited || !result.HostFirewallLimited || result.NATType != "inconclusive" || result.FilteringBehavior != natBehaviorInconclusive {
		t.Fatalf("expected host-firewall-limited result, got %+v", result)
	}
}

func TestAllowedFirewallKeepsFilteringResult(t *testing.T) {
	result := NATDetectionResult{FilteringBehavior: natAddressPortDependent}
	if applyHostFirewallReliability(&result, NATFirewallState{Supported: true, Enabled: true, Allowed: true}) {
		t.Fatalf("allowed firewall must not invalidate filtering: %+v", result)
	}
}

func TestDiagnosticsNATRunPersistsResult(t *testing.T) {
	service := newTestDiagnostics(t, &fakeDiagnosticProbe{})
	service.detectNAT = func(_ context.Context, adapter AdapterView, _ []NATServer) NATDetectionResult {
		return NATDetectionResult{
			State: "completed", AdapterID: adapter.ID, Name: adapter.Name, Address: adapter.Address,
			NATType: "full_cone", MappingBehavior: natEndpointIndependent,
			FilteringBehavior: natEndpointIndependent, PublicEndpoint: "198.51.100.8:42000",
			Server: "stun.example:3478", Detail: "test fixture",
		}
	}
	result, err := service.RunNAT("ethernet", natServerAutoID)
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "completed" || result.NATType != "full_cone" || result.PublicEndpoint == "" {
		t.Fatalf("unexpected NAT result: %+v", result)
	}
	if latest := service.NATLatest(); latest.NATType != result.NATType || latest.AdapterID != "ethernet" {
		t.Fatalf("NAT result was not persisted: %+v", latest)
	}
}

func TestDiagnosticsNATRejectsRunWhileAggregationIsActive(t *testing.T) {
	service := newTestDiagnostics(t, &fakeDiagnosticProbe{})
	detectorCalled := false
	service.detectNAT = func(_ context.Context, _ AdapterView, _ []NATServer) NATDetectionResult {
		detectorCalled = true
		return NATDetectionResult{State: "completed"}
	}
	service.natAcquireIdle = func(context.Context) (func(), error) {
		return nil, errors.New("请先停止聚合再进行 NAT 类型检测")
	}

	if _, err := service.RunNAT("ethernet", natServerAutoID); err == nil || !strings.Contains(err.Error(), "停止聚合") {
		t.Fatalf("expected aggregation guard rejection, got %v", err)
	}
	if detectorCalled {
		t.Fatal("NAT detector must not run while aggregation is active")
	}
	if service.natCancel != nil {
		t.Fatal("a rejected NAT run must not reserve the running state")
	}
}

func TestDiagnosticsNATCanBeCancelled(t *testing.T) {
	service := newTestDiagnostics(t, &fakeDiagnosticProbe{})
	started := make(chan struct{})
	service.detectNAT = func(ctx context.Context, _ AdapterView, _ []NATServer) NATDetectionResult {
		close(started)
		<-ctx.Done()
		return NATDetectionResult{State: "cancelled"}
	}
	done := make(chan NATDetectionResult, 1)
	go func() {
		result, _ := service.RunNAT("ethernet", natServerAutoID)
		done <- result
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("NAT detection did not start")
	}
	service.CancelNAT()
	select {
	case result := <-done:
		if result.State != "cancelled" {
			t.Fatalf("expected cancelled NAT detection, got %+v", result)
		}
	case <-time.After(time.Second):
		t.Fatal("NAT detection did not stop")
	}
}

func TestNATCancellationCoversPreparationAndLateResults(t *testing.T) {
	for _, stage := range []string{"lifecycle", "scan", "detector"} {
		t.Run(stage, func(t *testing.T) {
			s := newTestDiagnostics(t, &fakeDiagnosticProbe{})
			ready := make(chan struct{})
			resume := make(chan struct{})
			released, detected := false, false
			s.natAcquireIdle = func(ctx context.Context) (func(), error) {
				if stage == "lifecycle" {
					close(ready)
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return func() { released = true }, nil
			}
			list := s.listAdapters
			s.listAdapters = func() ([]AdapterView, error) {
				if stage == "scan" {
					close(ready)
					<-resume
				}
				return list()
			}
			s.detectNAT = func(context.Context, AdapterView, []NATServer) NATDetectionResult {
				detected = true
				if stage == "detector" {
					close(ready)
					<-resume
				}
				return NATDetectionResult{State: "completed", NATType: "full_cone"}
			}
			done := make(chan NATDetectionResult, 1)
			go func() {
				r, err := s.RunNAT("ethernet", natServerAutoID)
				if err != nil {
					t.Error(err)
				}
				done <- r
			}()
			select {
			case <-ready:
			case <-time.After(2 * time.Second):
				s.CancelNAT()
				close(resume)
				t.Fatal("NAT did not reach cancellation point")
			}
			if current := s.NATLatest(); current.State != "running" || current.AdapterID != "ethernet" {
				t.Errorf("missing reservation: %+v", current)
			}
			if _, err := s.RunNAT("other", natServerAutoID); err == nil {
				t.Error("second request entered an existing NAT transaction")
			}
			s.CancelNAT()
			close(resume)
			select {
			case r := <-done:
				if r.State != "cancelled" || r.NATType != "" || r.CompletedAt.IsZero() || s.NATLatest().State != "cancelled" {
					t.Fatalf("late result was published: %+v", r)
				}
				if released != (stage != "lifecycle") || detected != (stage == "detector") || s.natCancel != nil {
					t.Fatalf("released=%v detected=%v reserved=%v", released, detected, s.natCancel != nil)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("NAT cancellation was not observed")
			}
		})
	}
}

func TestDiagnosticsNATRejectsConcurrentRun(t *testing.T) {
	service := newTestDiagnostics(t, &fakeDiagnosticProbe{})
	started := make(chan struct{})
	release := make(chan struct{})
	service.detectNAT = func(_ context.Context, _ AdapterView, _ []NATServer) NATDetectionResult {
		close(started)
		<-release
		return NATDetectionResult{State: "completed", NATType: "full_cone"}
	}
	done := make(chan struct{})
	go func() {
		_, _ = service.RunNAT("ethernet", natServerAutoID)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first NAT detection did not start")
	}
	if _, err := service.RunNAT("ethernet", natServerAutoID); err == nil || !strings.Contains(err.Error(), "已在运行") {
		t.Fatalf("expected concurrent run rejection, got %v", err)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("first NAT detection did not finish")
	}
}
